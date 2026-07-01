package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const launchAgentLabel = "com.x-extract.server"

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Control the x-extract server",
	Long:  "Control the local x-extract-server process or macOS LaunchAgent.",
}

var serverStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show server and service status",
	RunE: func(cmd *cobra.Command, args []string) error {
		return printServerStatus()
	},
}

var serverHealthCmd = &cobra.Command{
	Use:   "health",
	Short: "Check /health and /ready endpoints",
	RunE: func(cmd *cobra.Command, args []string) error {
		return printServerHealth()
	},
}

var serverStartCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the server",
	RunE: func(cmd *cobra.Command, args []string) error {
		if isServerRunning() {
			fmt.Printf("Server already running: %s\n", serverURL)
			return nil
		}

		if isMacOSLaunchAgentAvailable() {
			if err := startLaunchAgent(); err != nil {
				return err
			}
			fmt.Println("Started via launchd.")
		} else {
			if err := startServerBackground(); err != nil {
				return err
			}
			fmt.Println("Started directly in background.")
		}

		if err := waitForServerReady(); err != nil {
			return err
		}
		fmt.Printf("Server ready: %s\n", serverURL)
		return nil
	},
}

var serverRestartCmd = &cobra.Command{
	Use:   "restart",
	Short: "Restart the server",
	RunE: func(cmd *cobra.Command, args []string) error {
		if isMacOSLaunchAgentAvailable() {
			if err := restartLaunchAgent(); err != nil {
				return err
			}
			fmt.Println("Restarted via launchd.")
		} else {
			_ = killServerProcesses()
			if err := startServerBackground(); err != nil {
				return err
			}
			fmt.Println("Restarted directly in background.")
		}

		if err := waitForServerReady(); err != nil {
			return err
		}
		fmt.Printf("Server ready: %s\n", serverURL)
		return nil
	},
}

var serverStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the server",
	RunE: func(cmd *cobra.Command, args []string) error {
		if isMacOSLaunchAgentLoaded() {
			if err := stopLaunchAgent(); err != nil {
				return err
			}
			fmt.Println("Stopped launchd service. Use `server start` to load it again.")
			return nil
		}

		if err := killServerProcesses(); err != nil {
			return err
		}
		fmt.Println("Stopped direct server process if one was running.")
		return nil
	},
}

var serverLogsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Show launchd log file paths",
	RunE: func(cmd *cobra.Command, args []string) error {
		home, _ := os.UserHomeDir()
		fmt.Println("Launchd logs:")
		fmt.Printf("  stdout: %s\n", filepath.Join(home, "Library/Logs/x-extract/launchd-stdout.log"))
		fmt.Printf("  stderr: %s\n", filepath.Join(home, "Library/Logs/x-extract/launchd-stderr.log"))
		fmt.Println()
		fmt.Println("Application logs are under the configured download logs_dir/base_dir logs directory.")
		return nil
	},
}

func init() {
	serverCmd.AddCommand(serverStatusCmd)
	serverCmd.AddCommand(serverHealthCmd)
	serverCmd.AddCommand(serverStartCmd)
	serverCmd.AddCommand(serverStopCmd)
	serverCmd.AddCommand(serverRestartCmd)
	serverCmd.AddCommand(serverLogsCmd)
}

func printServerStatus() error {
	fmt.Printf("Server URL: %s\n", serverURL)
	if err := printServerHealth(); err != nil {
		fmt.Printf("HTTP: unavailable (%v)\n", err)
	}

	if runtime.GOOS != "darwin" {
		return nil
	}

	fmt.Println()
	fmt.Println("LaunchAgent:")
	output, err := launchctlOutput("print", launchAgentTarget())
	if err != nil {
		if _, statErr := os.Stat(launchAgentPlistPath()); statErr == nil {
			fmt.Printf("  loaded: no\n")
			fmt.Printf("  plist:  %s\n", launchAgentPlistPath())
			return nil
		}
		fmt.Printf("  not installed (%s)\n", launchAgentLabel)
		return nil
	}

	for _, line := range launchctlSummaryLines(output) {
		fmt.Printf("  %s\n", line)
	}
	return nil
}

func printServerHealth() error {
	health, err := getEndpoint(serverURL + "/health")
	if err != nil {
		return err
	}
	ready, err := getEndpoint(serverURL + "/ready")
	if err != nil {
		return err
	}
	fmt.Printf("Health: %s\n", health)
	fmt.Printf("Ready:  %s\n", ready)
	return nil
}

func getEndpoint(endpoint string) (string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(endpoint)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	text := strings.TrimSpace(string(body))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%s returned %s: %s", endpoint, resp.Status, text)
	}
	return text, nil
}

func isMacOSLaunchAgentAvailable() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if isMacOSLaunchAgentLoaded() {
		return true
	}
	_, err := os.Stat(launchAgentPlistPath())
	return err == nil
}

func isMacOSLaunchAgentLoaded() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := launchctlOutput("print", launchAgentTarget())
	return err == nil
}

func startLaunchAgent() error {
	if isMacOSLaunchAgentLoaded() {
		return restartLaunchAgent()
	}
	return runLaunchctl("bootstrap", launchAgentDomain(), launchAgentPlistPath())
}

func stopLaunchAgent() error {
	return runLaunchctl("bootout", launchAgentTarget())
}

func restartLaunchAgent() error {
	if isMacOSLaunchAgentLoaded() {
		return runLaunchctl("kickstart", "-k", launchAgentTarget())
	}
	return startLaunchAgent()
}

func launchAgentTarget() string {
	return launchAgentDomain() + "/" + launchAgentLabel
}

func launchAgentDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func launchAgentPlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library/LaunchAgents", launchAgentLabel+".plist")
}

func launchctlOutput(args ...string) (string, error) {
	cmd := exec.Command("launchctl", args...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		return string(data), fmt.Errorf("launchctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(data)))
	}
	return string(data), nil
}

func runLaunchctl(args ...string) error {
	_, err := launchctlOutput(args...)
	return err
}

func launchctlSummaryLines(output string) []string {
	var lines []string
	seenKeys := make(map[string]bool)
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		key := launchctlSummaryKey(trimmed)
		if key != "" && !seenKeys[key] {
			seenKeys[key] = true
			lines = append(lines, trimmed)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "loaded: yes")
	}
	return lines
}

func launchctlSummaryKey(line string) string {
	for _, key := range []string{"path", "state", "pid", "last exit code", "runs"} {
		if strings.HasPrefix(line, key+" =") {
			return key
		}
	}
	return ""
}

func killServerProcesses() error {
	if runtime.GOOS == "windows" {
		return fmt.Errorf("direct stop is not supported on Windows")
	}
	cmd := exec.Command("pkill", "-f", "x-extract-server")
	data, err := cmd.CombinedOutput()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return nil
		}
		return fmt.Errorf("pkill x-extract-server: %w: %s", err, strings.TrimSpace(string(data)))
	}
	return nil
}
