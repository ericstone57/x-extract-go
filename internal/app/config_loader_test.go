package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestValidateConfigRequiresTokenBeyondLoopback(t *testing.T) {
	for host, needsToken := range map[string]bool{
		"localhost": false, "127.0.0.1": false, "::1": false, "[::1]": false,
		"0.0.0.0": true, "": true, "192.168.1.5": true, "nas.local": true,
	} {
		config := domain.DefaultConfig()
		config.Server.Host = host
		config.Queue.DatabasePath = "queue.db"
		err := validateConfig(config)
		if needsToken {
			require.Error(t, err, host)
			config.Remote.AuthToken = "secret"
			require.NoError(t, validateConfig(config), host)
		} else {
			require.NoError(t, err, host)
		}
	}
}

func TestTemplateLoadsAsTheDefaults(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the defaults put data under $HOME
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, createDefaultConfigFile(path))
	got, err := loadConfigFile(path)
	require.NoError(t, err)

	want := domain.DefaultConfig()
	want.Queue.DatabasePath = domain.DefaultQueueDBPath()
	// The commented template documents every default; a change to one side
	// without the other shows up here.
	assert.Equal(t, want, got)
}

func TestEnvironmentOverridesConfigKeys(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  port: 9091\n"), 0644))
	t.Setenv("XEXTRACT_SERVER_PORT", "8088")
	t.Setenv("XEXTRACT_SERVER_HOST", "0.0.0.0")
	t.Setenv("XEXTRACT_REMOTE_AUTH_TOKEN", "secret") // a key the file never mentions
	t.Setenv("XEXTRACT_QUEUE_CHECK_INTERVAL", "3s")

	got, err := loadConfigFile(path)
	require.NoError(t, err)
	assert.Equal(t, 8088, got.Server.Port)
	assert.Equal(t, "secret", got.Remote.AuthToken)
	assert.Equal(t, 3*time.Second, got.Queue.CheckInterval)
	assert.True(t, got.Download.AutoInstall, "defaults survive")
}

func TestBaseDirOverrideFileMergesOverSystemConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	base := filepath.Join(home, "data")
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("download:\n  base_dir: "+base+"\n  max_retries: 5\neagle:\n  batch_size: 9\n"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "config"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(base, "config", "config.yaml"), []byte("eagle:\n  batch_size: 4\n"), 0644))

	got, err := loadConfigFile(path)
	require.NoError(t, err)
	assert.Equal(t, 4, got.Eagle.BatchSize)
	assert.Equal(t, 5, got.Download.MaxRetries, "keys the override omits keep the system value")
	assert.Equal(t, base, got.Download.BaseDir)
}

func TestEmptySettingsFallBackToDefaults(t *testing.T) {
	config := domain.DefaultConfig()
	config.Server.Host = "localhost"
	config.Queue.DatabasePath = "queue.db"
	config.Eagle.ImportedSubdir = ""
	config.Eagle.APIEndpoint = " "
	config.Eagle.BatchSize = 0
	config.Logging.Level = ""
	config.Remote.TelegramPollTimeout = 0
	require.NoError(t, validateConfig(config))

	defaults := domain.DefaultConfig()
	assert.Equal(t, defaults.Eagle.ImportedSubdir, config.Eagle.ImportedSubdir)
	assert.Equal(t, defaults.Eagle.APIEndpoint, config.Eagle.APIEndpoint)
	assert.Equal(t, defaults.Eagle.BatchSize, config.Eagle.BatchSize)
	assert.Equal(t, "info", config.Logging.Level)
	assert.Equal(t, 25*time.Second, config.Remote.TelegramPollTimeout)
}

func TestImportedSubdirMustStayInsideCompleted(t *testing.T) {
	for _, sub := range []string{"../elsewhere", "/tmp/x", ".."} {
		config := domain.DefaultConfig()
		config.Server.Host = "localhost"
		config.Queue.DatabasePath = "queue.db"
		config.Eagle.ImportedSubdir = sub
		assert.Error(t, validateConfig(config), sub)
	}
}
