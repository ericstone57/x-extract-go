package domain

import "time"

// Config represents the application configuration
type Config struct {
	Server       ServerConfig       `mapstructure:"server"`
	Download     DownloadConfig     `mapstructure:"download"`
	Queue        QueueConfig        `mapstructure:"queue"`
	Telegram     TelegramConfig     `mapstructure:"telegram"`
	Twitter      TwitterConfig      `mapstructure:"twitter"`
	Notification NotificationConfig `mapstructure:"notification"`
	Logging      LoggingConfig      `mapstructure:"logging"`
}

// ServerConfig contains server-related configuration
type ServerConfig struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
}

// DownloadConfig contains download-related configuration
type DownloadConfig struct {
	BaseDir      string        `mapstructure:"base_dir"`
	CompletedDir string        `mapstructure:"completed_dir"`
	IncomingDir  string        `mapstructure:"incoming_dir"`
	CookiesDir   string        `mapstructure:"cookies_dir"`
	LogsDir      string        `mapstructure:"logs_dir"`
	ConfigDir    string        `mapstructure:"config_dir"`
	MaxRetries   int           `mapstructure:"max_retries"`
	RetryDelay   time.Duration `mapstructure:"retry_delay"`
	// Deprecated: ConcurrentLimit is no longer used for global concurrency control.
	// Downloads now use per-platform semaphores (limit=1 per platform), allowing
	// different platforms to download in parallel while serializing same-platform downloads.
	// This field is kept for backward compatibility with existing config files.
	ConcurrentLimit  int  `mapstructure:"concurrent_limit"`
	AutoStartWorkers bool `mapstructure:"auto_start_workers"`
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
}

// TwitterConfig contains Twitter/X-specific configuration
type TwitterConfig struct {
	CookieFile    string `mapstructure:"cookie_file"`
	YTDLPBinary   string `mapstructure:"ytdlp_binary"`
	WriteMetadata bool   `mapstructure:"write_metadata"`
}

// NotificationConfig contains notification-related configuration
type NotificationConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Sound   bool   `mapstructure:"sound"`
	Method  string `mapstructure:"method"` // osascript, notify-send, etc.
}

// LoggingConfig contains logging-related configuration
type LoggingConfig struct {
	Level      string `mapstructure:"level"`       // debug, info, warn, error
	Format     string `mapstructure:"format"`      // json, console
	OutputPath string `mapstructure:"output_path"` // stdout, stderr, or file path
}

// DefaultConfig returns a configuration with default values
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Host: "localhost",
			Port: 8080,
		},
		Download: DownloadConfig{
			BaseDir:          "$HOME/Downloads/x-download",
			CompletedDir:     "$HOME/Downloads/x-download/completed",
			IncomingDir:      "$HOME/Downloads/x-download/incoming",
			CookiesDir:       "$HOME/Downloads/x-download/cookies",
			LogsDir:          "$HOME/Downloads/x-download/logs",
			ConfigDir:        "$HOME/Downloads/x-download/config",
			MaxRetries:       3,
			RetryDelay:       30 * time.Second,
			ConcurrentLimit:  3,
			AutoStartWorkers: true,
		},
		Queue: QueueConfig{
			DatabasePath:    "$HOME/Downloads/x-download/config/queue.db",
			CheckInterval:   10 * time.Second,
			AutoExitOnEmpty: true,
			EmptyWaitTime:   30 * time.Second,
		},
		Telegram: TelegramConfig{
			Profile:     "default",
			StorageType: "bolt",
			StoragePath: "$HOME/Downloads/x-download/cookies/telegram/default",
			UseGroup:    true,
			RewriteExt:  true,
			ExtraParams: "",
			TDLBinary:   "tdl",
		},
		Twitter: TwitterConfig{
			CookieFile:    "$HOME/Downloads/x-download/cookies/x.com/default.cookie",
			YTDLPBinary:   "yt-dlp",
			WriteMetadata: true,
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
