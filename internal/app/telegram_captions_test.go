package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// --- extractChannelIDFromFilename tests ---

func TestExtractChannelIDFromFilename_ValidMediaFile(t *testing.T) {
	result := extractChannelIDFromFilename("3464638440_1907_blacktiger88-15-11-2025-0i57ki4zky2rp84sk21ht_source.m4v")
	assert.Equal(t, "3464638440", result)
}

func TestExtractChannelIDFromFilename_InfoJsonFile(t *testing.T) {
	result := extractChannelIDFromFilename("3464638440_1907_blacktiger88-15-11-2025-0i57ki4zky2rp84sk21ht_source.info.json")
	assert.Equal(t, "3464638440", result)
}

func TestExtractChannelIDFromFilename_NonNumericID(t *testing.T) {
	result := extractChannelIDFromFilename("somechannel_1907_media.m4v")
	assert.Equal(t, "", result)
}

func TestExtractChannelIDFromFilename_TooFewParts(t *testing.T) {
	result := extractChannelIDFromFilename("singlepart.m4v")
	assert.Equal(t, "", result)
}

func TestExtractChannelIDFromFilename_EmptyString(t *testing.T) {
	result := extractChannelIDFromFilename("")
	assert.Equal(t, "", result)
}

func TestExtractChannelIDFromFilename_DifferentChannelID(t *testing.T) {
	result := extractChannelIDFromFilename("9876543210_42_some_media.mp4")
	assert.Equal(t, "9876543210", result)
}

// --- resolveMessageText tests ---

func setupCaptionCacheRepo(t *testing.T) (*infrastructure.SQLiteDownloadRepository, func()) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "cli-test-*")
	require.NoError(t, err)

	dbPath := filepath.Join(tmpDir, "test.db")
	repo, err := infrastructure.NewSQLiteDownloadRepository(dbPath)
	require.NoError(t, err)

	cleanup := func() {
		repo.Close()
		os.RemoveAll(tmpDir)
	}
	return repo, cleanup
}

func TestResolveMessageText_DirectLookup(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()

	// Save a message with text
	require.NoError(t, repo.SaveMessages([]domain.TelegramMessageCache{
		{ChannelID: "123", MessageID: "100", Text: "Hello world"},
	}))

	result := resolveMessageText(repo, "123", "100")
	assert.Equal(t, "Hello world", result)
}

func TestResolveMessageText_GroupedResolution(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()

	// Simulate grouped messages: 1906 has no text, 1907 has text, same group
	require.NoError(t, repo.SaveMessages([]domain.TelegramMessageCache{
		{ChannelID: "3464638440", MessageID: "1906", Text: "", GroupedID: "14126963880319333"},
		{ChannelID: "3464638440", MessageID: "1907", Text: "Kengo系列六期。本期共3个批次，第2批次。#DJ0005 🔺会员专享🔻", GroupedID: "14126963880319333"},
	}))

	result := resolveMessageText(repo, "3464638440", "1906")
	assert.Equal(t, "Kengo系列六期。本期共3个批次，第2批次。#DJ0005 🔺会员专享🔻", result)
}

func TestResolveMessageText_GroupedIDDoesNotBorrowNearbyCaption(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()

	// Message 100 belongs to album A (no text); nearby message 101 belongs to album B.
	require.NoError(t, repo.SaveMessages([]domain.TelegramMessageCache{
		{ChannelID: "123", MessageID: "100", Text: "", GroupedID: "album-a"},
		{ChannelID: "123", MessageID: "101", Text: "Other album caption", GroupedID: "album-b"},
	}))

	result := resolveMessageText(repo, "123", "100")
	assert.Equal(t, "", result)
}

func TestResolveMessageText_NearbyFallback(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()

	// Message 50 has no text and no grouped ID, but nearby message 52 has text
	require.NoError(t, repo.SaveMessages([]domain.TelegramMessageCache{
		{ChannelID: "123", MessageID: "50", Text: ""},
		{ChannelID: "123", MessageID: "52", Text: "Nearby text"},
	}))

	result := resolveMessageText(repo, "123", "50")
	assert.Equal(t, "Nearby text", result)
}

func TestResolveMessageText_NoTextFound(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()

	// Message exists but no text anywhere nearby
	require.NoError(t, repo.SaveMessages([]domain.TelegramMessageCache{
		{ChannelID: "123", MessageID: "50", Text: ""},
	}))

	result := resolveMessageText(repo, "123", "50")
	assert.Equal(t, "", result)
}

func TestResolveMessageText_MessageNotInCache(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()

	// No messages in cache at all
	result := resolveMessageText(repo, "123", "999")
	assert.Equal(t, "", result)
}

// --- extractIDsFromDownload tests ---

func TestExtractIDsFromDownload_FromFilesList(t *testing.T) {
	dl := domain.NewDownload("https://t.me/c/3464638440/1907", domain.PlatformTelegram, domain.ModeDefault)
	metadata := map[string]interface{}{
		"files": []interface{}{
			"/path/to/completed/3464638440_1907_blacktiger88_source.m4v",
		},
	}

	channelID, msgID := extractIDsFromDownload(dl, metadata)
	assert.Equal(t, "3464638440", channelID)
	assert.Equal(t, "1907", msgID)
}

func TestExtractIDsFromDownload_FromURL(t *testing.T) {
	dl := domain.NewDownload("https://t.me/c/3464638440/1907", domain.PlatformTelegram, domain.ModeDefault)
	metadata := map[string]interface{}{} // no files

	channelID, msgID := extractIDsFromDownload(dl, metadata)
	assert.Equal(t, "3464638440", channelID)
	assert.Equal(t, "1907", msgID)
}

func TestExtractIDsFromDownload_EmptyMetadata(t *testing.T) {
	dl := domain.NewDownload("https://example.com/video", domain.PlatformTelegram, domain.ModeDefault)
	metadata := map[string]interface{}{}

	channelID, msgID := extractIDsFromDownload(dl, metadata)
	assert.Equal(t, "", channelID)
	assert.Equal(t, "", msgID)
}

func TestExtractIDsFromDownload_NonTelegramURL(t *testing.T) {
	dl := domain.NewDownload("https://x.com/user/status/123", domain.PlatformTelegram, domain.ModeDefault)
	metadata := map[string]interface{}{}

	channelID, msgID := extractIDsFromDownload(dl, metadata)
	assert.Equal(t, "", channelID)
	assert.Equal(t, "", msgID)
}

func TestRepairTelegramCaptionsFillsSidecarsAndTasks(t *testing.T) {
	repo, cleanup := setupCaptionCacheRepo(t)
	defer cleanup()
	config := &domain.DownloadConfig{BaseDir: t.TempDir()}
	require.NoError(t, os.MkdirAll(config.CompletedDir(), 0755))
	require.NoError(t, repo.SaveMessages([]domain.TelegramMessageCache{{ChannelID: "123", MessageID: "100", Text: "Caption"}}))

	sidecar := filepath.Join(config.CompletedDir(), "123_100_a.info.json")
	require.NoError(t, os.WriteFile(sidecar, []byte(`{"description":""}`), 0644))
	task := domain.NewDownload("https://t.me/c/123/100", domain.PlatformTelegram, domain.ModeDefault)
	task.MarkCompleted(filepath.Join(config.CompletedDir(), "123_100_a.mp4"))
	task.Metadata = `{"description":"","files":["` + task.FilePath + `"]}`
	require.NoError(t, repo.Create(task))
	dm := NewDownloadManager(repo, nil, config, logger.Nop())

	dry, err := dm.RepairTelegramCaptions(true)
	require.NoError(t, err)
	assert.Equal(t, []string{"123_100_a.info.json"}, dry.Sidecars)
	assert.Equal(t, []string{task.ID}, dry.Tasks)
	data, _ := os.ReadFile(sidecar)
	assert.JSONEq(t, `{"description":""}`, string(data), "a dry run changes nothing")

	_, err = dm.RepairTelegramCaptions(false)
	require.NoError(t, err)
	data, _ = os.ReadFile(sidecar)
	assert.JSONEq(t, `{"description":"Caption"}`, string(data))
	saved, _ := repo.FindByID(task.ID)
	assert.Contains(t, saved.Metadata, `"description":"Caption"`)

	again, err := dm.RepairTelegramCaptions(false)
	require.NoError(t, err)
	assert.Empty(t, again.Sidecars, "captions already present are left alone")
	assert.Empty(t, again.Tasks)
}
