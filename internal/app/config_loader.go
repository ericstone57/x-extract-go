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
	"github.com/yourusername/x-extract-go/configs"
	"github.com/yourusername/x-extract-go/internal/domain"
)

// EnvPrefix starts the environment variables that override config keys:
// XEXTRACT_SERVER_PORT=8080 sets server.port, XEXTRACT_REMOTE_AUTH_TOKEN
// sets remote.auth_token. Use them for secrets you'd rather keep out of the
// config file, or to override a key for one run.
const EnvPrefix = "XEXTRACT"

// LoadConfig loads the configuration. Later sources override earlier ones:
//  1. defaults (domain.DefaultConfig, the only place defaults live)
//  2. the system config (~/.config/x-extract-go/config.yaml), created with
//     comments if missing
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

// createDefaultConfigFile writes the embedded configs/config.yaml template.
func createDefaultConfigFile(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	return os.WriteFile(path, configs.DefaultConfigYAML, 0644)
}

// expandPaths expands environment variables in path configurations
func expandPaths(config *domain.Config) *domain.Config {
	config.Download.BaseDir = expandPath(config.Download.BaseDir)
	config.Download.LogsDirPath = expandPath(config.Download.LogsDirPath)
	config.Queue.DatabasePath = expandPath(config.Queue.DatabasePath)
	config.Telegram.StoragePath = expandPath(config.Telegram.StoragePath)
	config.Twitter.CookieFile = expandPath(config.Twitter.CookieFile)
	config.GalleryDL.CookieFile = expandPath(config.GalleryDL.CookieFile)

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

	if config.Remote.TelegramNotify == "" {
		config.Remote.TelegramNotify = "all"
	}
	switch config.Remote.TelegramNotify {
	case "all", "failures_only", "off":
	default:
		return fmt.Errorf("unsupported remote.telegram_notify: %q (use all, failures_only, or off)", config.Remote.TelegramNotify)
	}
	if strings.TrimSpace(config.Remote.EagleWebURL) != "" {
		if u, err := url.Parse(config.Remote.EagleWebURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("remote.eagle_web_url must be an http(s) URL")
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
