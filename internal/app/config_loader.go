package app

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/spf13/viper"
	"github.com/yourusername/x-extract-go/internal/domain"
)

// EnvPrefix starts the environment variables that override config keys:
// XEXTRACT_SERVER_PORT=8080 sets server.port, XEXTRACT_REMOTE_AUTH_TOKEN
// sets remote.auth_token. Use them for containers and hosted workers, where
// editing a file is awkward and secrets belong in the environment.
const EnvPrefix = "XEXTRACT"

// LoadConfig loads the configuration. Later sources override earlier ones:
//  1. defaults (domain.DefaultConfig, the only place defaults live)
//  2. the system config (~/.config/x-extract-go/config.yaml, or
//     /app/config/config.yaml in Docker), created with comments if missing
//  3. $base_dir/config/config.yaml, if it exists
//  4. XEXTRACT_* environment variables
func LoadConfig() (*domain.Config, error) {
	if err := os.MkdirAll(domain.DefaultConfigDir(), 0755); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %w", err)
	}
	configPath := domain.DefaultConfigPath()
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		if err := createDefaultConfigFile(configPath); err != nil {
			return nil, fmt.Errorf("failed to create default config: %w", err)
		}
	}
	return loadConfigFile(configPath)
}

func loadConfigFile(path string) (*domain.Config, error) {
	v := viper.New()
	registerKeys(v, "", reflect.ValueOf(*domain.DefaultConfig()))
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}
	config, err := decodeConfig(v)
	if err != nil {
		return nil, err
	}
	// The override file sits under base_dir, which the system config sets.
	override := filepath.Join(config.Download.ConfigDir(), "config.yaml")
	if _, err := os.Stat(override); err == nil && override != path {
		v.SetConfigFile(override)
		if err := v.MergeInConfig(); err != nil {
			return nil, fmt.Errorf("failed to read %s: %w", override, err)
		}
		if config, err = decodeConfig(v); err != nil {
			return nil, err
		}
	}

	if config.Queue.DatabasePath == "" {
		config.Queue.DatabasePath = domain.DefaultQueueDBPath()
	}
	if err := createBaseDirStructure(config); err != nil {
		return nil, err
	}
	if err := validateConfig(config); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	return config, nil
}

func decodeConfig(v *viper.Viper) (*domain.Config, error) {
	config := domain.DefaultConfig()
	if err := v.Unmarshal(config); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}
	config = expandPaths(config)
	// Paths left empty (as in the generated template) follow base_dir.
	if config.Download.BaseDir == "" {
		config.Download.BaseDir = domain.DefaultBaseDir()
	}
	if config.Telegram.StoragePath == "" {
		config.Telegram.StoragePath = filepath.Join(config.Download.CookiesDir(), "telegram")
	}
	if config.Twitter.CookieFile == "" {
		config.Twitter.CookieFile = filepath.Join(config.Download.CookiesDir(), "x.com", "default.cookie")
	}
	return config, nil
}

// registerKeys tells viper every config key, with its default, so that
// AutomaticEnv can override keys the config file does not mention.
func registerKeys(v *viper.Viper, prefix string, value reflect.Value) {
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		name := field.Tag.Get("mapstructure")
		if name == "" || name == "-" || !field.IsExported() {
			continue
		}
		key := prefix + name
		if f := value.Field(i); f.Kind() == reflect.Struct && f.Type() != reflect.TypeOf(time.Time{}) {
			registerKeys(v, key+".", f)
		} else {
			v.SetDefault(key, f.Interface())
		}
	}
}

// createDefaultConfigFile creates the default config.yaml with helpful comments
func createDefaultConfigFile(path string) error {
	content := `# X-Extract Configuration
# This file was auto-generated with default values.
# Edit as needed to customize your installation.
#
# Any key can also be set with an environment variable named XEXTRACT_ plus
# the key path in capitals, dots as underscores; the variable wins:
#   XEXTRACT_SERVER_PORT=8080   XEXTRACT_REMOTE_AUTH_TOKEN=...

# Server settings
server:
  # Host address to bind the HTTP server
  host: localhost
  # Port for the HTTP server and web dashboard
  port: 9091

# Remote-control settings
remote:
  # Require token authentication for API/file control endpoints.
  # This can stay false if Telegram is the only remote interface.
  enabled: false

  # Bearer token accepted in Authorization, X-Remote-Token, cookie, or token query param.
  # Required whenever server.host is not localhost/127.0.0.1/::1.
  auth_token: ""

  # Optional public base URL used by clients when displaying shareable links
  public_base_url: ""

  # CORS origins for browser access through a reverse proxy. Empty = same-origin/local defaults.
  allowed_origins: []

  # Maximum bytes allowed for inline preview responses
  max_preview_size: 209715200

  # File delivery provider: none or telegram
  send_provider: none

  # Telegram Bot API remote-control settings. The server uses outbound polling;
  # no inbound port, VPN, tunnel, or public dashboard is required.
  telegram_bot_enabled: false
  telegram_bot_token: ""
  telegram_chat_id: ""
  telegram_allowed_chat_ids: []
  telegram_poll_timeout: 25s
  send_max_file_size: 52428800

# Relay to a hosted queue (docs/RELAY.md). When enabled, the server claims
# links added to the hosted queue, downloads them here, and reports results.
# It only makes outbound requests.
relay:
  enabled: false
  url: ""            # e.g. https://x-extract-queue.<you>.workers.dev
  worker_token: ""   # or set XEXTRACT_RELAY_WORKER_TOKEN
  worker_name: ""    # empty: this machine's host name
  poll_interval: 30s # how often to ask for work when idle
  lease: 5m          # how long a claim lasts without renewal
  max_in_flight: 4   # tasks claimed but not yet finished

# Download settings
download:
  # Base directory for all downloads and data
  # Subdirectories are auto-created: completed/, incoming/, cookies/, logs/, config/
  # Local default: $HOME/Downloads/x-download
  # Docker default: /downloads
  base_dir: ""

  # Maximum retry attempts for failed downloads
  max_retries: 3

  # Delay between retry attempts
  retry_delay: 30s

  # Note: concurrent_limit is deprecated. Downloads use per-platform semaphores.
  concurrent_limit: 3

  # Automatically start download workers when server starts
  auto_start_workers: true

  # Skip fallback scanning of completed/ when adding a URL.
  # Useful when completed/ contains many files and DB-based de-dup is enough.
  skip_completed_dir_dedup: false

  # Auto-install external tools (yt-dlp, tdl, gallery-dl) if not found in PATH
  # Set to false to require manual installation
  auto_install: true

  # Prefer managed binaries over system PATH
  # When true, always use binaries from ~/.config/x-extract-go/bin/ even if tools exist in PATH
  # This forces auto-download when auto_install is enabled
  prefer_managed_binaries: false

  # Version pinning for external tools
  # Use "latest" to always fetch the newest release, or pin a specific version
  ytdlp_version: "latest"     # e.g. "2026.02.21"
  tdl_version: "latest"       # e.g. "v0.20.1"
  gallerydl_version: "latest" # e.g. "v1.31.6"

  # Override managed binary directory (default: ~/.config/x-extract-go/bin/)
  # bin_dir: ""

# Queue settings
queue:
  # Path to SQLite database (empty = use default: ~/.config/x-extract-go/queue.db)
  database_path: ""

  # Interval to check for new downloads
  check_interval: 10s

  # Automatically exit when queue is empty for the specified time
  # Set to false to keep the server running for dashboard access
  auto_exit_on_empty: true

  # Time to wait before auto-exit when queue is empty
  empty_wait_time: 30s

# Telegram settings
telegram:
  # Profile name for Telegram session
  profile: default

  # Storage type: bolt or memory
  storage_type: bolt

  # Path to Telegram session storage (empty = use default based on base_dir)
  storage_path: ""

  # Use group for downloads
  use_group: true

  # Rewrite file extensions
  rewrite_ext: true

  # Extra parameters for tdl command
  extra_params: ""

  # Path to tdl binary
  tdl_binary: tdl

  # Use takeout mode for Telegram
  takeout: false

# Twitter/X settings
twitter:
  # Path to cookie file (empty = use default based on base_dir)
  cookie_file: ""

  # Path to yt-dlp binary
  ytdlp_binary: yt-dlp

# Gallery-dl settings (catch-all downloader for 100+ sites)
gallerydl:
  # Path to gallery-dl binary
  gallerydl_binary: gallery-dl

  # Ask gallery-dl for post metadata (captions, authors, dates)
  write_metadata: true

  # HTTP retries inside gallery-dl. Keep bounded to avoid long retry loops.
  retries: 2

  # Human-like pacing: wait before each asset download.
  # Can be a fixed number of seconds or a range such as "2.0-5.0".
  sleep: "2.0-5.0"

  # Wait between extractor/API requests while collecting timeline data.
  sleep_request: "0.5-1.5"

  # Wait after HTTP 429 responses.
  sleep_429: "60"

  # Hard cap for a single gallery-dl subprocess. Set to 0s to disable.
  max_runtime: 90m

  # Stop after this many X/Twitter rate-limit waits and preserve partial files.
  # Set to 0 to let gallery-dl wait indefinitely.
  max_rate_limit_waits: 1

# Eagle App import settings
eagle:
  # Eagle local API endpoint (Eagle Web API v2, served under /api/v2; needs Eagle 4.0 build 21+)
  api_endpoint: "http://localhost:41595"

  # Eagle API token (Eagle > Preferences > Developer). Only needed when Eagle
  # runs on another machine; requests from localhost are trusted.
  api_token: ""

  # Automatically import each completed download when Eagle is reachable
  auto_import: false

  # Optional target folder ID in Eagle
  folder_id: ""

  # Retries for Eagle API import calls
  max_retries: 3

  # Files per Eagle item/add call during automatic import (eagle-import has
  # its own --batch-size). Eagle imports a batch in parallel; use 3-8 for a
  # library on a NAS or spinning disk.
  batch_size: 50

  # Move imported files and sidecars to completed/imported/
  move_on_success: true
  imported_subdir: imported

# Notification settings
notification:
  # Enable desktop notifications
  enabled: true

  # Play sound on notification
  sound: true

  # Notification method: osascript (macOS), notify-send (Linux), etc.
  method: osascript

# Logging settings
logging:
  # Log level: debug, info, warn, error
  level: info

  # Log format: json, console
  format: console

  # Output path: stdout, stderr, auto (topic-based logs in base_dir/logs/), or file path
  output_path: stdout
`

	// Ensure directory exists
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	return os.WriteFile(path, []byte(content), 0644)
}

// expandPaths expands environment variables in path configurations
func expandPaths(config *domain.Config) *domain.Config {
	config.Download.BaseDir = expandPath(config.Download.BaseDir)
	config.Download.LogsDirPath = expandPath(config.Download.LogsDirPath)
	config.Queue.DatabasePath = expandPath(config.Queue.DatabasePath)
	config.Telegram.StoragePath = expandPath(config.Telegram.StoragePath)
	config.Twitter.CookieFile = expandPath(config.Twitter.CookieFile)
	config.GalleryDL.CookieFile = expandPath(config.GalleryDL.CookieFile)

	if config.Logging.OutputPath != "stdout" && config.Logging.OutputPath != "stderr" && config.Logging.OutputPath != "auto" {
		config.Logging.OutputPath = expandPath(config.Logging.OutputPath)
	}

	return config
}

// expandPath expands environment variables and ~ in paths
func expandPath(path string) string {
	if path == "" {
		return path
	}

	// Expand environment variables
	path = os.ExpandEnv(path)

	// Expand home directory
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			path = filepath.Join(home, path[2:])
		}
	}

	// Replace $HOME
	if strings.Contains(path, "$HOME") {
		home, err := os.UserHomeDir()
		if err == nil {
			path = strings.ReplaceAll(path, "$HOME", home)
		}
	}

	return path
}

// createBaseDirStructure creates the data directory structure based on base_dir
func createBaseDirStructure(config *domain.Config) error {
	dirs := []string{
		config.Download.BaseDir,
		config.Download.ConfigDir(),
		config.Download.CookiesDir(),
		config.Download.IncomingDir(),
		config.Download.CompletedDir(),
		config.Download.LogsDir(),
	}

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	return nil
}

// validateConfig validates the configuration
func validateConfig(config *domain.Config) error {
	if config.Server.Port < 1 || config.Server.Port > 65535 {
		return fmt.Errorf("invalid server port: %d", config.Server.Port)
	}

	if config.Download.BaseDir == "" {
		return fmt.Errorf("download base directory not configured")
	}

	if config.Download.MaxRetries < 0 {
		return fmt.Errorf("max retries cannot be negative")
	}

	if config.Download.ConcurrentLimit < 1 {
		return fmt.Errorf("concurrent limit must be at least 1")
	}

	if config.Queue.DatabasePath == "" {
		return fmt.Errorf("queue database path not configured")
	}

	if config.Telegram.Profile == "" {
		return fmt.Errorf("telegram profile not configured")
	}

	fillEmptySettings(config)
	if sub := filepath.Clean(config.Eagle.ImportedSubdir); filepath.IsAbs(sub) || sub == ".." || strings.HasPrefix(sub, ".."+string(filepath.Separator)) {
		return fmt.Errorf("eagle.imported_subdir must be a folder inside the completed folder, not %q", config.Eagle.ImportedSubdir)
	}

	if config.Remote.Enabled && config.Remote.AuthToken == "" {
		return fmt.Errorf("remote auth token is required when remote.enabled is true")
	}
	if !isLoopbackHost(config.Server.Host) && strings.TrimSpace(config.Remote.AuthToken) == "" {
		return fmt.Errorf("remote.auth_token is required when server.host (%q) is reachable beyond this machine", config.Server.Host)
	}

	if config.Relay.Enabled {
		if u, err := url.Parse(config.Relay.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("relay.url must be an http(s) URL when relay.enabled is true")
		}
		if strings.TrimSpace(config.Relay.WorkerToken) == "" {
			return fmt.Errorf("relay.worker_token is required when relay.enabled is true")
		}
		// The hosted queue clamps leases to 30s–1h; outside that, renewals
		// every lease/3 would not keep the claim alive.
		if config.Relay.Lease < 30*time.Second || config.Relay.Lease > time.Hour || config.Relay.PollInterval <= 0 || config.Relay.MaxInFlight < 1 {
			return fmt.Errorf("relay needs lease between 30s and 1h, poll_interval > 0 and max_in_flight >= 1")
		}
	}

	if config.Remote.SendProvider == "" {
		config.Remote.SendProvider = "none"
	}
	if config.Remote.TelegramBotEnabled && config.Remote.SendProvider == "none" {
		config.Remote.SendProvider = "telegram"
	}
	if config.Remote.SendProvider != "none" && config.Remote.SendProvider != "telegram" {
		return fmt.Errorf("unsupported remote send provider: %s", config.Remote.SendProvider)
	}
	if config.Remote.SendProvider == "telegram" || config.Remote.TelegramBotEnabled {
		if config.Remote.TelegramBotToken == "" {
			return fmt.Errorf("telegram remote control requires telegram_bot_token")
		}
	}
	if config.Remote.SendProvider == "telegram" && config.Remote.TelegramChatID == "" && len(config.Remote.TelegramAllowedChatIDs) == 0 {
		return fmt.Errorf("telegram remote sender requires telegram_chat_id or telegram_allowed_chat_ids")
	}
	if config.Remote.TelegramBotEnabled && len(config.Remote.TelegramAllowedChatIDs) == 0 && config.Remote.TelegramChatID == "" {
		return fmt.Errorf("telegram bot remote control requires telegram_allowed_chat_ids or telegram_chat_id")
	}

	return nil
}

// fillEmptySettings uses the default for settings written out as empty or
// zero, which have no sensible meaning: an empty imported_subdir would make
// "moved after import" the completed folder itself, an empty Eagle endpoint
// would leave Eagle unreachable.
func fillEmptySettings(config *domain.Config) {
	defaults := domain.DefaultConfig()
	if config.Logging.Level == "" {
		config.Logging.Level = defaults.Logging.Level
	}
	if config.Remote.MaxPreviewSize <= 0 {
		config.Remote.MaxPreviewSize = defaults.Remote.MaxPreviewSize
	}
	if config.Remote.TelegramPollTimeout <= 0 {
		config.Remote.TelegramPollTimeout = defaults.Remote.TelegramPollTimeout
	}
	if config.Remote.SendMaxFileSize <= 0 {
		config.Remote.SendMaxFileSize = defaults.Remote.SendMaxFileSize
	}
	if strings.TrimSpace(config.Eagle.APIEndpoint) == "" {
		config.Eagle.APIEndpoint = defaults.Eagle.APIEndpoint
	}
	if config.Eagle.BatchSize <= 0 {
		config.Eagle.BatchSize = defaults.Eagle.BatchSize
	}
	if config.Eagle.MaxRetries <= 0 {
		config.Eagle.MaxRetries = defaults.Eagle.MaxRetries
	}
	if sub := strings.TrimSpace(config.Eagle.ImportedSubdir); sub == "" || filepath.Clean(sub) == "." {
		config.Eagle.ImportedSubdir = defaults.Eagle.ImportedSubdir
	}
}

// isLoopbackHost reports whether host only accepts connections from this machine.
func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
