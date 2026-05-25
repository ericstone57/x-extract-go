package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDefaultConfig(t *testing.T) {
	config := DefaultConfig()

	assert.NotNil(t, config)
	assert.Equal(t, "localhost", config.Server.Host)
	assert.Equal(t, 9091, config.Server.Port)
	assert.Equal(t, 3, config.Download.MaxRetries)
	assert.Equal(t, 30*time.Second, config.Download.RetryDelay)
	assert.Equal(t, 3, config.Download.ConcurrentLimit)
	assert.True(t, config.Download.AutoStartWorkers)
	assert.Equal(t, 2, config.GalleryDL.Retries)
	assert.Equal(t, "2.0-5.0", config.GalleryDL.Sleep)
	assert.Equal(t, "0.5-1.5", config.GalleryDL.SleepRequest)
	assert.Equal(t, "60", config.GalleryDL.Sleep429)
	assert.Equal(t, 90*time.Minute, config.GalleryDL.MaxRuntime)
	assert.Equal(t, 1, config.GalleryDL.MaxRateLimitWaits)
	assert.Equal(t, 10*time.Second, config.Queue.CheckInterval)
	assert.True(t, config.Queue.AutoExitOnEmpty)
	assert.Equal(t, 30*time.Second, config.Queue.EmptyWaitTime)
	assert.Equal(t, "default", config.Telegram.Profile)
	assert.Equal(t, "bolt", config.Telegram.StorageType)
	assert.True(t, config.Telegram.UseGroup)
	assert.True(t, config.Telegram.RewriteExt)
	assert.True(t, config.Notification.Enabled)
	assert.Equal(t, "info", config.Logging.Level)
}
