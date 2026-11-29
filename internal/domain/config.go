package domain

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Config represents the application configuration
type Config struct {
	Server       ServerConfig       `mapstructure:"server"`
	Download     DownloadConfig     `mapstructure:"download"`
	Queue        QueueConfig        `mapstructure:"queue"`
	Telegram     TelegramConfig     `mapstructure:"telegram"`
	Twitter      TwitterConfig      `mapstructure:"twitter"`
	GalleryDL    GalleryDLConfig    `mapstructure:"gallerydl"`
	Eagle        EagleConfig        `mapstructure:"eagle"`
	Remote       RemoteConfig       `mapstructure:"remote"`
	Relay        RelayConfig        `mapstructure:"relay"`
	Notification NotificationConfig `mapstructure:"notification"`
	Logging      LoggingConfig      `mapstructure:"logging"`
}

// ServerConfig contains server-related configuration
type ServerConfig struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
}

// RelayConfig connects the server to a hosted queue (docs/RELAY.md): it
// claims tasks there, downloads them locally and reports the results.
type RelayConfig struct {
	Enabled      bool          `mapstructure:"enabled"`
	URL          string        `mapstructure:"url"`
	WorkerToken  string        `mapstructure:"worker_token"`
	WorkerName   string        `mapstructure:"worker_name"` // empty: the host name
	PollInterval time.Duration `mapstructure:"poll_interval"`
	Lease        time.Duration `mapstructure:"lease"`
	MaxInFlight  int           `mapstructure:"max_in_flight"`
}

// RemoteConfig contains settings for safely controlling a home server remotely.
type RemoteConfig struct {
	Enabled                bool          `mapstructure:"enabled"`
	AuthToken              string        `mapstructure:"auth_token"`
	PublicBaseURL          string        `mapstructure:"public_base_url"`
	AllowedOrigins         []string      `mapstructure:"allowed_origins"`
	MaxPreviewSize         int64         `mapstructure:"max_preview_size"`
	SendProvider           string        `mapstructure:"send_provider"`
	TelegramBotEnabled     bool          `mapstructure:"telegram_bot_enabled"`
	TelegramBotToken       string        `mapstructure:"telegram_bot_token"`
	TelegramChatID         string        `mapstructure:"telegram_chat_id"`
	TelegramAllowedChatIDs []int64       `mapstructure:"telegram_allowed_chat_ids"`
	TelegramPollTimeout    time.Duration `mapstructure:"telegram_poll_timeout"`
	SendMaxFileSize        int64         `mapstructure:"send_max_file_size"`
}

// DownloadConfig contains download-related configuration
type DownloadConfig struct {
	BaseDir     string        `mapstructure:"base_dir"`
	LogsDirPath string        `mapstructure:"logs_dir"`
	MaxRetries  int           `mapstructure:"max_retries"`
	RetryDelay  time.Duration `mapstructure:"retry_delay"`
	// Deprecated: ConcurrentLimit is no longer used for global concurrency control.
	// Downloads now use per-platform semaphores (limit=1 per platform), allowing
	// different platforms to download in parallel while serializing same-platform downloads.
	// This field is kept for backward compatibility with existing config files.
	ConcurrentLimit       int    `mapstructure:"concurrent_limit"`
	AutoStartWorkers      bool   `mapstructure:"auto_start_workers"`
	SkipCompletedDirDedup bool   `mapstructure:"skip_completed_dir_dedup"`
	BinDir                string `mapstructure:"bin_dir"`                 // Directory for managed binaries (default: ~/.config/x-extract-go/bin/)
	AutoInstall           bool   `mapstructure:"auto_install"`            // Auto-download tools if not found (default: true)
	PreferManagedBinaries bool   `mapstructure:"prefer_managed_binaries"` // Skip system PATH, always use managed binaries (default: false)
	YTDLPVersion          string `mapstructure:"ytdlp_version"`           // Pin yt-dlp version: "latest" or "2026.02.21"
	TDLVersion            string `mapstructure:"tdl_version"`             // Pin tdl version: "latest" or "v0.20.1"
	GalleryDLVersion      string `mapstructure:"gallerydl_version"`       // Pin gallery-dl version: "latest" or "v1.31.6"
}

// CompletedDir returns the completed downloads directory (base_dir/completed)
func (c *DownloadConfig) CompletedDir() string {
	return filepath.Join(c.BaseDir, "completed")
}

// IncomingDir returns the incoming downloads directory (base_dir/incoming)
func (c *DownloadConfig) IncomingDir() string {
	return filepath.Join(c.BaseDir, "incoming")
}

// CookiesDir returns the cookies directory (base_dir/cookies)
func (c *DownloadConfig) CookiesDir() string {
	return filepath.Join(c.BaseDir, "cookies")
}

// LogsDir returns the logs directory (base_dir/logs)
func (c *DownloadConfig) LogsDir() string {
	if c.LogsDirPath != "" {
		return c.LogsDirPath
	}
	return filepath.Join(c.BaseDir, "logs")
}

// ConfigDir returns the config directory (base_dir/config)
func (c *DownloadConfig) ConfigDir() string {
	return filepath.Join(c.BaseDir, "config")
}

// BinDirectory returns the directory for managed tool binaries.
// If BinDir is explicitly set, uses that. Otherwise uses ~/.config/x-extract-go/bin/.
func (c *DownloadConfig) BinDirectory() string {
	if c.BinDir != "" {
		return c.BinDir
	}
	return filepath.Join(DefaultConfigDir(), "bin")
}

// QueueConfig contains queue-related configuration
type QueueConfig struct {
	DatabasePath    string        `mapstructure:"database_path"`
	CheckInterval   time.Duration `mapstructure:"check_interval"`
	AutoExitOnEmpty bool          `mapstructure:"auto_exit_on_empty"`
	EmptyWaitTime   time.Duration `mapstructure:"empty_wait_time"`
}

// TelegramConfig contains Telegram-specific configuration
type TelegramConfig struct {
	Profile     string `mapstructure:"profile"`
	StorageType string `mapstructure:"storage_type"`
	StoragePath string `mapstructure:"storage_path"`
	UseGroup    bool   `mapstructure:"use_group"`
	RewriteExt  bool   `mapstructure:"rewrite_ext"`
	ExtraParams string `mapstructure:"extra_params"`
	TDLBinary   string `mapstructure:"tdl_binary"`
	Takeout     bool   `mapstructure:"takeout"` // Use takeout mode for Telegram
}

// TwitterConfig contains Twitter/X-specific configuration
type TwitterConfig struct {
	CookieFile  string `mapstructure:"cookie_file"`
	YTDLPBinary string `mapstructure:"ytdlp_binary"`
}

// GalleryDLConfig contains gallery-dl specific configuration
type GalleryDLConfig struct {
	GalleryDLBinary   string        `mapstructure:"gallerydl_binary"`
	WriteMetadata     bool          `mapstructure:"write_metadata"`
	CookieFile        string        `mapstructure:"cookie_file"`
	ExtraParams       string        `mapstructure:"extra_params"`
	Retries           int           `mapstructure:"retries"`
	Sleep             string        `mapstructure:"sleep"`
	SleepRequest      string        `mapstructure:"sleep_request"`
	Sleep429          string        `mapstructure:"sleep_429"`
	MaxRuntime        time.Duration `mapstructure:"max_runtime"`
	MaxRateLimitWaits int           `mapstructure:"max_rate_limit_waits"`
}

// NotificationConfig contains notification-related configuration
type NotificationConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Sound   bool   `mapstructure:"sound"`
	Method  string `mapstructure:"method"` // osascript, notify-send, etc.
}

// EagleConfig contains Eagle App integration configuration
type EagleConfig struct {
	APIEndpoint    string `mapstructure:"api_endpoint"`    // Eagle API URL (default: http://localhost:41595); Web API v2 lives under /api/v2
	APIToken       string `mapstructure:"api_token"`       // Eagle API token; only needed when Eagle is on another machine (localhost is trusted)
	FolderID       string `mapstructure:"folder_id"`       // Target folder ID in Eagle (optional)
	BatchSize      int    `mapstructure:"batch_size"`      // Items per item/add batch (default: 50)
	MaxRetries     int    `mapstructure:"max_retries"`     // Max retries per batch on failure (default: 3)
	AutoImport     bool   `mapstructure:"auto_import"`     // Import each completed download into Eagle when Eagle is available
	MoveOnSuccess  bool   `mapstructure:"move_on_success"` // Move files to imported/ after successful import (default: true)
	ImportedSubdir string `mapstructure:"imported_subdir"` // Subdirectory name for imported files (default: "imported")
}

// LoggingConfig contains logging-related configuration
type LoggingConfig struct {
	Level      string `mapstructure:"level"`       // debug, info, warn, error
	Format     string `mapstructure:"format"`      // json, console
	OutputPath string `mapstructure:"output_path"` // stdout, stderr, or file path
}

// DefaultImportedSubdir is where completed files move after an Eagle import,
// relative to the completed directory.
const DefaultImportedSubdir = "imported"

// IsDocker detects if running inside a Docker container
func IsDocker() bool {
	// Check for .dockerenv file
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if runtime.GOOS != "linux" {
		return false
	}
	// Check for Docker in cgroup
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		if strings.Contains(string(data), "docker") ||
			strings.Contains(string(data), "kubepods") ||
			strings.Contains(string(data), "containerd") {
			return true
		}
	}
	return false
}

// DefaultConfigDir returns the default configuration directory path
// Follows XDG Base Directory Specification:
// - Uses $XDG_CONFIG_HOME/x-extract-go if XDG_CONFIG_HOME is set
// - Otherwise uses $HOME/.config/x-extract-go
// - In Docker, uses /app/config
func DefaultConfigDir() string {
	if IsDocker() {
		return "/app/config"
	}

	xdgConfig := os.Getenv("XDG_CONFIG_HOME")
	if xdgConfig != "" {
		return filepath.Join(xdgConfig, "x-extract-go")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		home = "~"
	}
	return filepath.Join(home, ".config", "x-extract-go")
}

// DefaultConfigPath returns the default configuration file path
func DefaultConfigPath() string {
	return filepath.Join(DefaultConfigDir(), "config.yaml")
}

// DefaultQueueDBPath returns the default queue database path
func DefaultQueueDBPath() string {
	return filepath.Join(DefaultConfigDir(), "queue.db")
}

// DefaultBaseDir returns the default data directory (base_dir)
// - Local: $HOME/Downloads/x-download
// - Docker: /downloads
func DefaultBaseDir() string {
	if IsDocker() {
		return "/downloads"
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "$HOME/Downloads/x-download"
	}
	return filepath.Join(home, "Downloads", "x-download")
}

// DefaultConfig returns a configuration with default values
func DefaultConfig() *Config {
	baseDir := DefaultBaseDir()

	return &Config{
		Server: ServerConfig{
			Host: "localhost",
			Port: 9091,
		},
		Remote: RemoteConfig{
			Enabled:                false,
			AuthToken:              "",
			PublicBaseURL:          "",
			AllowedOrigins:         []string{},
			MaxPreviewSize:         200 * 1024 * 1024,
			SendProvider:           "none",
			TelegramAllowedChatIDs: []int64{},
			TelegramPollTimeout:    25 * time.Second,
			SendMaxFileSize:        50 * 1024 * 1024,
		},
		Relay: RelayConfig{
			PollInterval: 30 * time.Second,
			Lease:        5 * time.Minute,
			MaxInFlight:  4,
		},
		Download: DownloadConfig{
			BaseDir:               baseDir,
			MaxRetries:            3,
			RetryDelay:            30 * time.Second,
			ConcurrentLimit:       3,
			AutoStartWorkers:      true,
			BinDir:                "",       // Empty = use default ~/.config/x-extract-go/bin/
			AutoInstall:           true,     // Auto-download tools if not found
			PreferManagedBinaries: false,    // Use system PATH binaries if available
			YTDLPVersion:          "latest", // Pin: "latest" or specific version like "2026.02.21"
			TDLVersion:            "latest", // Pin: "latest" or specific version like "v0.20.1"
			GalleryDLVersion:      "latest", // Pin: "latest" or specific version like "v1.31.6"
		},
		Queue: QueueConfig{
			DatabasePath:    "", // Empty means use DefaultQueueDBPath()
			CheckInterval:   10 * time.Second,
			AutoExitOnEmpty: true,
			EmptyWaitTime:   30 * time.Second,
		},
		Telegram: TelegramConfig{
			Profile:     "default",
			StorageType: "bolt",
			StoragePath: filepath.Join(baseDir, "cookies", "telegram"),
			UseGroup:    true,
			RewriteExt:  true,
			ExtraParams: "",
			TDLBinary:   "tdl",
			Takeout:     false,
		},
		Twitter: TwitterConfig{
			CookieFile:  filepath.Join(baseDir, "cookies", "x.com", "default.cookie"),
			YTDLPBinary: "yt-dlp",
		},
		GalleryDL: GalleryDLConfig{
			GalleryDLBinary:   "gallery-dl",
			WriteMetadata:     true,
			CookieFile:        "",
			ExtraParams:       "",
			Retries:           2,
			Sleep:             "2.0-5.0",
			SleepRequest:      "0.5-1.5",
			Sleep429:          "60",
			MaxRuntime:        90 * time.Minute,
			MaxRateLimitWaits: 1,
		},
		Eagle: EagleConfig{
			APIEndpoint:    "http://localhost:41595",
			FolderID:       "",
			BatchSize:      50,
			MaxRetries:     3,
			AutoImport:     false,
			MoveOnSuccess:  true,
			ImportedSubdir: DefaultImportedSubdir,
		},
		Notification: NotificationConfig{
			Enabled: true,
			Sound:   true,
			Method:  "osascript",
		},
		Logging: LoggingConfig{
			Level:      "info",
			Format:     "console",
			OutputPath: "stdout",
		},
	}
}
