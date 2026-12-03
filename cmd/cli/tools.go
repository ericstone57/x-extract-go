package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/binmanager"
)

var toolsCmd = &cobra.Command{
	Use:   "tools",
	Short: "Manage the download tools (yt-dlp, tdl, gallery-dl, ffmpeg)",
	Long: `x-extract runs its own copies of yt-dlp, tdl, gallery-dl (with its own
Python) and ffmpeg/ffprobe, kept in its tools folder (download.bin_dir,
default ~/.config/x-extract-go/bin). Copies installed elsewhere on the
system are never used. These commands run locally; the server picks up
new versions with its next download.`,
}

var toolsStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the installed tools and their versions",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		config, err := app.LoadConfig()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		dir := config.Download.BinDirectory()
		fmt.Printf("Tools folder: %s\n\n", dir)
		missing := false
		for _, t := range configuredTools(config) {
			if binmanager.IsOverride(t.name, t.configPath) {
				fmt.Printf("%-11s %s (set in config)\n", t.name, t.configPath)
				continue
			}
			st := binmanager.Check(dir, t.name)
			if !st.Installed {
				missing = true
				fmt.Printf("%-11s ✗ not installed\n", t.name)
				continue
			}
			version := st.Version
			if version == "" {
				version = "unknown version"
			}
			if st.Detail != "" {
				version += " (" + st.Detail + ")"
			}
			if !st.InstalledAt.IsZero() {
				version += ", installed " + st.InstalledAt.Local().Format("2006-01-02")
			}
			pin := ""
			if t.version != "" && t.version != "latest" {
				pin = "  [pinned " + t.version + "]"
			}
			fmt.Printf("%-11s ✓ %s%s\n", t.name, version, pin)
		}
		if missing {
			fmt.Println("\nInstall missing tools with: make tools")
		}
		return nil
	},
}

var toolsInstallCmd = &cobra.Command{
	SilenceUsage: true,
	Use:          "install [tool...]",
	Short:        "Install missing tools (all, or the ones named)",
	Long: `Install the tools that are missing, or whose installed version differs
from a version pinned in the config. Installed tools are left alone; use
"tools update" to upgrade them.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runTools(args, false)
	},
}

var toolsUpdateCmd = &cobra.Command{
	SilenceUsage: true,
	Use:          "update [tool...]",
	Short:        "Upgrade tools to the configured version (default: latest)",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runTools(args, true)
	},
}

type configuredTool struct {
	name       string
	configPath string // the config's program setting, "" for ffmpeg
	version    string
}

func configuredTools(config *domain.Config) []configuredTool {
	return []configuredTool{
		{binmanager.YTDLP, config.Twitter.YTDLPBinary, config.Download.YTDLPVersion},
		{binmanager.TDL, config.Telegram.TDLBinary, config.Download.TDLVersion},
		{binmanager.GalleryDL, config.GalleryDL.GalleryDLBinary, config.Download.GalleryDLVersion},
		{binmanager.FFmpeg, "", "latest"},
	}
}

// runTools installs (update=false) or upgrades (update=true) the named
// tools, or all of them.
func runTools(names []string, update bool) error {
	config, err := app.LoadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	dir := config.Download.BinDirectory()
	selected := configuredTools(config)
	if len(names) > 0 {
		byName := map[string]configuredTool{}
		for _, t := range selected {
			byName[t.name] = t
		}
		selected = nil
		for _, name := range names {
			t, ok := byName[name]
			if !ok {
				return fmt.Errorf("unknown tool %q (known: %s)", name, strings.Join(binmanager.Names, ", "))
			}
			selected = append(selected, t)
		}
	}

	fmt.Printf("Tools folder: %s\n", dir)
	failed := 0
	for _, t := range selected {
		if binmanager.IsOverride(t.name, t.configPath) {
			fmt.Printf("%-11s skipped: the config runs %s\n", t.name, t.configPath)
			continue
		}
		var before, after binmanager.Status
		if update {
			before, after, err = binmanager.Update(t.name, t.version, dir)
		} else {
			before = binmanager.Check(dir, t.name)
			var installed bool
			after, installed, err = binmanager.Ensure(t.name, t.version, dir)
			if err == nil && !installed {
				fmt.Printf("%-11s ✓ already installed (%s)\n", t.name, versionOrUnknown(after.Version))
				continue
			}
		}
		switch {
		case err != nil:
			failed++
			fmt.Fprintf(os.Stderr, "%-11s ✗ %v\n", t.name, err)
		case before.Installed && before.Version == after.Version && before.InstalledAt.Equal(after.InstalledAt):
			fmt.Printf("%-11s ✓ up to date (%s)\n", t.name, versionOrUnknown(after.Version))
		case before.Installed:
			fmt.Printf("%-11s ✓ %s → %s\n", t.name, versionOrUnknown(before.Version), after.Version)
		default:
			fmt.Printf("%-11s ✓ installed %s\n", t.name, after.Version)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d tool(s) failed", failed)
	}
	return nil
}

func versionOrUnknown(version string) string {
	if version == "" {
		return "unknown version"
	}
	return version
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

		if config.Download.AutoInstall && !binmanager.IsOverride(binmanager.TDL, config.Telegram.TDLBinary) {
			if _, _, err := binmanager.Ensure(binmanager.TDL, config.Download.TDLVersion, config.Download.BinDirectory()); err != nil {
				return fmt.Errorf("install tdl: %w", err)
			}
		}
		tdlPath, err := binmanager.Resolve(binmanager.TDL, config.Telegram.TDLBinary, config.Download.BinDirectory())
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
