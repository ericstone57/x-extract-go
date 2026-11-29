package logger

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetDownloadProgress_GalleryDLFileCount(t *testing.T) {
	logsDir := t.TempDir()
	logPath := filepath.Join(logsDir, "dl-gallery1.log")
	err := os.WriteFile(logPath, []byte(`
=== [2026-05-25 19:29:50] Download: gallery1 ===
$ gallery-dl https://x.com/example
/tmp/gallery-dl-gallery1/2058573388621439355_1.jpg
/tmp/gallery-dl-gallery1/2048783878295576862_1.mp4
`), 0644)
	require.NoError(t, err)

	progress, err := NewLogReader(logsDir).GetDownloadProgress("gallery1")
	require.NoError(t, err)
	require.NotNil(t, progress)
	assert.Equal(t, 2, progress.Files)
	assert.Equal(t, "2 files", progress.Downloaded)
	assert.Equal(t, "Downloaded 2048783878295576862_1.mp4", progress.Message)
}

func TestGetDownloadProgress_GalleryDLRateLimit(t *testing.T) {
	logsDir := t.TempDir()
	logPath := filepath.Join(logsDir, "dl-gallery2.log")
	err := os.WriteFile(logPath, []byte(`
/tmp/gallery-dl-gallery2/2058573388621439355_1.jpg
[twitter][info] Waiting until 19:48:43 (rate limit)
`), 0644)
	require.NoError(t, err)

	progress, err := NewLogReader(logsDir).GetDownloadProgress("gallery2")
	require.NoError(t, err)
	require.NotNil(t, progress)
	assert.Equal(t, 1, progress.Files)
	assert.Equal(t, "1 files", progress.Downloaded)
	assert.Contains(t, progress.Message, "rate limit")
	assert.Contains(t, progress.Message, "1 files saved")
}

func TestGetDownloadProgress_PercentProgressStillWins(t *testing.T) {
	logsDir := t.TempDir()
	logPath := filepath.Join(logsDir, "dl-ytdlp1.log")
	err := os.WriteFile(logPath, []byte(`
/tmp/gallery-dl-ytdlp1/2058573388621439355_1.jpg
[download] 42.5% of 10.00MiB at 1.00MiB/s ETA 00:08
`), 0644)
	require.NoError(t, err)

	progress, err := NewLogReader(logsDir).GetDownloadProgress("ytdlp1")
	require.NoError(t, err)
	require.NotNil(t, progress)
	assert.Equal(t, "42.5", progress.Percent)
}

func TestParseJSONLogLineReadsSlogAndOlderZapLines(t *testing.T) {
	slogLine := parseJSONLogLine(`{"time":"2026-11-29T10:00:00.1+08:00","level":"WARN","msg":"Download attempt failed","id":"t1","attempt":2}`, CategoryApp)
	assert.Equal(t, LogEntry{Timestamp: "2026-11-29T10:00:00.1+08:00", Level: "warn", Message: "Download attempt failed", Category: "app",
		Fields: map[string]interface{}{"id": "t1", "attempt": float64(2)}}, slogLine)

	zapLine := parseJSONLogLine(`{"level":"info","ts":"2026-11-28T15:57:36.171+0800","msg":"queue_started"}`, CategoryQueue)
	assert.Equal(t, "2026-11-28T15:57:36.171+0800", zapLine.Timestamp)
	assert.Equal(t, "queue_started", zapLine.Message)
	assert.Nil(t, zapLine.Fields)

	assert.Equal(t, "not json", parseJSONLogLine("not json", CategoryError).Message)
}
