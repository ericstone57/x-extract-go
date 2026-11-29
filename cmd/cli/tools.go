package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/infrastructure/binmanager"
)

var toolsCmd = &cobra.Command{
	Use:   "tools",
	Short: "Manage external tools (yt-dlp, tdl, gallery-dl)",
	Long:  "Check status, install, or update external download tools.",
}

var toolsStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show status of external tools",
	Run: func(cmd *cobra.Command, args []string) {
		config, err := app.LoadConfig()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
			os.Exit(1)
		}

		binDir := config.Download.BinDirectory()
		tools := []struct {
			name       string
			configPath string
			version    string
		}{
			{"yt-dlp", config.Twitter.YTDLPBinary, config.Download.YTDLPVersion},
			{"tdl", config.Telegram.TDLBinary, config.Download.TDLVersion},
			{"gallery-dl", config.GalleryDL.GalleryDLBinary, config.Download.GalleryDLVersion},
		}

		fmt.Printf("Managed binary dir: %s\n", binDir)
		fmt.Printf("Auto-install: %v\n\n", config.Download.AutoInstall)

		for _, t := range tools {
			resolved, err := binmanager.ResolveBinary(t.name, t.configPath, binDir, false)
			if err != nil {
				fmt.Printf("%-8s  ✗ not found (%s)\n", t.name, err)
			} else {
				fmt.Printf("%-8s  ✓ %s\n", t.name, resolved)
			}
			fmt.Printf("         version pin: %s\n", t.version)
		}
	},
}

var toolsInstallCmd = &cobra.Command{
	Use:   "install [tool]",
	Short: "Install or reinstall an external tool",
	Long:  "Install a specific tool (yt-dlp, tdl, gallery-dl) or all tools if no argument given.",
	Run: func(cmd *cobra.Command, args []string) {
		config, err := app.LoadConfig()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
			os.Exit(1)
		}

		binDir := config.Download.BinDirectory()
		tools := []struct {
			name    string
			version string
		}{
			{"yt-dlp", config.Download.YTDLPVersion},
			{"tdl", config.Download.TDLVersion},
			{"gallery-dl", config.Download.GalleryDLVersion},
		}

		// Filter to specific tool if argument given
		if len(args) > 0 {
			toolName := args[0]
			found := false
			for _, t := range tools {
				if t.name == toolName {
					tools = []struct {
						name    string
						version string
					}{t}
					found = true
					break
				}
			}
			if !found {
				fmt.Fprintf(os.Stderr, "Unknown tool: %s (available: yt-dlp, tdl, gallery-dl)\n", toolName)
				os.Exit(1)
			}
		}

		for _, t := range tools {
			spec, ok := binmanager.KnownTools[t.name]
			if !ok {
				fmt.Fprintf(os.Stderr, "Unknown tool spec: %s\n", t.name)
				continue
			}
			fmt.Printf("Installing %s (version: %s)...\n", t.name, t.version)
			path, err := binmanager.DownloadTool(spec, t.version, binDir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "  ✗ Failed: %v\n", err)
				continue
			}
			fmt.Printf("  ✓ Installed to %s\n", path)
		}
	},
}

var toolsUpdateCmd = &cobra.Command{
	Use:   "update [tool]",
	Short: "Update an external tool to the latest version",
	Long:  "Update a specific tool (yt-dlp, tdl, gallery-dl) or all tools if no argument given.",
	Run:   toolsInstallCmd.Run, // Same logic — always downloads the specified/latest version
}

var (
	tdlLoginType       string
	tdlLoginBackup     bool
	tdlLoginStopServer bool
	tdlLoginDesktop    string
	tdlLoginPasscode   string
	tdlLoginProxy      string
)

var toolsTDLLoginCmd = &cobra.Command{
	Use:     "tdl-login",
	Aliases: []string{"telegram-login", "login-telegram"},
	Short:   "Login tdl using the configured Telegram session storage",
	Long:    "Login tdl using telegram.profile, telegram.storage_type, and telegram.storage_path from the active config.",
	RunE: func(cmd *cobra.Command, args []string) error {
		config, err := app.LoadConfig()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}

		if config.Telegram.StorageType == "memory" {
			return fmt.Errorf("telegram.storage_type=memory cannot persist a login session")
		}

		tdlPath, err := binmanager.ResolveOrInstall(
			"tdl",
			config.Telegram.TDLBinary,
			config.Download.BinDirectory(),
			config.Download.TDLVersion,
			config.Download.AutoInstall,
			config.Download.PreferManagedBinaries,
		)
		if err != nil {
			return fmt.Errorf("resolve tdl binary: %w", err)
		}

		storagePath := config.Telegram.StoragePath
		if storagePath == "" {
			storagePath = filepath.Join(config.Download.CookiesDir(), "telegram")
		}
		if err := os.MkdirAll(storagePath, 0755); err != nil {
			return fmt.Errorf("create Telegram storage directory: %w", err)
		}

		if tdlLoginBackup {
			if err := backupTDLSession(storagePath, config.Telegram.Profile); err != nil {
				return err
			}
		}

		shouldRestartServer := false
		if tdlLoginStopServer {
			launchAgentLoaded := isMacOSLaunchAgentLoaded()
			serverRunning := isServerRunning()
			if launchAgentLoaded || serverRunning {
				shouldRestartServer = true
				fmt.Println("Stopping x-extract-server before tdl login...")
				if launchAgentLoaded {
					if err := stopLaunchAgent(); err != nil {
						return fmt.Errorf("stop launchd service: %w", err)
					}
				} else if err := killServerProcesses(); err != nil {
					return fmt.Errorf("stop server process: %w", err)
				}
			}
		}
		if shouldRestartServer {
			defer func() {
				fmt.Println("Starting x-extract-server after tdl login...")
				if isMacOSLaunchAgentAvailable() {
					if err := startLaunchAgent(); err != nil {
						fmt.Fprintf(os.Stderr, "Warning: failed to start launchd service: %v\n", err)
						return
					}
				} else if err := startServerBackground(); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: failed to start server: %v\n", err)
					return
				}
				if err := waitForServerReady(); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: server did not become ready: %v\n", err)
					return
				}
				fmt.Printf("Server ready: %s\n", serverURL)
			}()
		}

		tdlArgs := []string{
			"-n", config.Telegram.Profile,
			"--storage", fmt.Sprintf("type=%s,path=%s", config.Telegram.StorageType, storagePath),
		}
		if tdlLoginProxy != "" {
			tdlArgs = append(tdlArgs, "--proxy", tdlLoginProxy)
		}
		tdlArgs = append(tdlArgs, "login", "-T", tdlLoginType)
		if tdlLoginDesktop != "" {
			tdlArgs = append(tdlArgs, "--desktop", tdlLoginDesktop)
		}
		if tdlLoginPasscode != "" {
			tdlArgs = append(tdlArgs, "--passcode", tdlLoginPasscode)
		}

		fmt.Printf("tdl:     %s\n", tdlPath)
		fmt.Printf("profile: %s\n", config.Telegram.Profile)
		fmt.Printf("storage: type=%s,path=%s\n\n", config.Telegram.StorageType, storagePath)

		loginCmd := exec.Command(tdlPath, tdlArgs...)
		loginCmd.Stdin = os.Stdin
		loginCmd.Stdout = os.Stdout
		loginCmd.Stderr = os.Stderr
		if err := loginCmd.Run(); err != nil {
			return fmt.Errorf("tdl login failed: %w", err)
		}

		fmt.Println("tdl login completed.")
		return nil
	},
}

func backupTDLSession(storagePath, profile string) error {
	sessionPath := filepath.Join(storagePath, profile)
	if _, err := os.Stat(sessionPath); err != nil {
		if os.IsNotExist(err) {
			fmt.Printf("No existing tdl session found at %s\n", sessionPath)
			return nil
		}
		return fmt.Errorf("check existing tdl session: %w", err)
	}

	backupPath := fmt.Sprintf("%s.backup.%s", sessionPath, time.Now().Format("20060102-150405"))
	if err := os.Rename(sessionPath, backupPath); err != nil {
		return fmt.Errorf("backup tdl session: %w", err)
	}
	fmt.Printf("Backed up existing tdl session: %s\n", backupPath)
	return nil
}

func init() {
	toolsCmd.AddCommand(toolsStatusCmd)
	toolsCmd.AddCommand(toolsInstallCmd)
	toolsCmd.AddCommand(toolsUpdateCmd)
	toolsCmd.AddCommand(toolsTDLLoginCmd)
	toolsTDLLoginCmd.Flags().StringVarP(&tdlLoginType, "type", "t", "qr", "tdl login mode: qr, code, or desktop")
	toolsTDLLoginCmd.Flags().BoolVar(&tdlLoginBackup, "backup", false, "Back up the existing configured tdl session before login")
	toolsTDLLoginCmd.Flags().BoolVar(&tdlLoginStopServer, "stop-server", true, "Stop x-extract-server during login and restart it afterward")
	toolsTDLLoginCmd.Flags().StringVar(&tdlLoginDesktop, "desktop", "", "Telegram Desktop data path for desktop login mode")
	toolsTDLLoginCmd.Flags().StringVar(&tdlLoginPasscode, "passcode", "", "Telegram Desktop passcode for desktop login mode")
	toolsTDLLoginCmd.Flags().StringVar(&tdlLoginProxy, "proxy", "", "Proxy passed to tdl, e.g. socks5://127.0.0.1:7890")
}
