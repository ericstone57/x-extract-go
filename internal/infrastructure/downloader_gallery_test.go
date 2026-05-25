package infrastructure

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func newTestGalleryDownloader(config *domain.GalleryDLConfig) *GalleryDownloader {
	return NewGalleryDownloader(config, "/tmp/incoming", "/tmp/completed", "/tmp/cookies", "/tmp/logs", nil)
}

func TestBuildGalleryDLCommand_PacingAndRetryArgs(t *testing.T) {
	config := &domain.GalleryDLConfig{
		GalleryDLBinary:   "gallery-dl",
		WriteMetadata:     true,
		Retries:           2,
		Sleep:             "2.0-5.0",
		SleepRequest:      "0.5-1.5",
		Sleep429:          "60",
		MaxRuntime:        90 * time.Minute,
		MaxRateLimitWaits: 1,
	}
	downloader := newTestGalleryDownloader(config)
	download := domain.NewDownload("https://x.com/ojthick", domain.PlatformX, domain.ModeDefault)
	downloadDir := filepath.Join(downloader.incomingDir, "gallery-dl-"+download.ID)

	args := downloader.buildArgs(download, downloadDir)

	assert.Contains(t, args, "--retries")
	assert.Contains(t, args, "2")
	assert.Contains(t, args, "--sleep")
	assert.Contains(t, args, "2.0-5.0")
	assert.Contains(t, args, "--sleep-request")
	assert.Contains(t, args, "0.5-1.5")
	assert.Contains(t, args, "--sleep-429")
	assert.Contains(t, args, "60")
	assert.Contains(t, args, "--write-metadata")
	assert.Equal(t, download.URL, args[len(args)-1])

	cmd := exec.Command(config.GalleryDLBinary, args...)
	assert.NotNil(t, cmd)
}

func TestBuildGalleryDLCommand_OptionalPacingCanBeDisabled(t *testing.T) {
	config := &domain.GalleryDLConfig{
		GalleryDLBinary: "gallery-dl",
		Retries:         1,
	}
	downloader := newTestGalleryDownloader(config)
	download := domain.NewDownload("https://example.com/image/1", domain.PlatformGallery, domain.ModeDefault)

	args := downloader.buildArgs(download, filepath.Join(downloader.incomingDir, "gallery-dl-"+download.ID))

	assert.Contains(t, args, "--retries")
	assert.Contains(t, args, "1")
	assert.NotContains(t, args, "--sleep")
	assert.NotContains(t, args, "--sleep-request")
	assert.NotContains(t, args, "--sleep-429")
}

func TestIsGalleryDLRateLimitLine(t *testing.T) {
	assert.True(t, isGalleryDLRateLimitLine("[twitter][info] Waiting until 14:12:13 (rate limit)"))
	assert.False(t, isGalleryDLRateLimitLine("/tmp/downloaded-file.jpg"))
}
