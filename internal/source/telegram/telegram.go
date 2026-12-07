// Package telegram downloads Telegram messages with tdl.
package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// Source implements source.Source for Telegram using tdl.
type Source struct {
	config           *domain.TelegramConfig
	incomingDir      string              // scratch space for message exports
	eventLogger      *logger.MultiLogger // structured events only (LogQueueEvent, LogAppError)
	channelRepo      domain.TelegramChannelRepository
	messageCacheRepo domain.TelegramMessageCacheRepository
}

const telegramChannelListTimeout = 20 * time.Second

// Include album members on either side of the requested message.
const telegramMessageExportWindow = 10

// New returns the Telegram source. workDir holds temporary message exports;
// channels and messages cache channel names and captions (either may be nil).
func New(config *domain.TelegramConfig, workDir string, eventLogger *logger.MultiLogger, channels domain.TelegramChannelRepository, messages domain.TelegramMessageCacheRepository) *Source {
	return &Source{config: config, incomingDir: workDir, eventLogger: eventLogger, channelRepo: channels, messageCacheRepo: messages}
}

// Platform returns the platform this downloader handles.
func (d *Source) Platform() domain.Platform {
	return domain.PlatformTelegram
}

func (d *Source) Match(u *url.URL) bool { return source.HostIs(u, "t.me") }

// Validate rejects links that are not Telegram messages.
func (d *Source) Validate(rawURL string) error {
	if u, err := url.Parse(rawURL); err != nil || !source.HostIs(u, "t.me") {
		return fmt.Errorf("invalid Telegram URL: %s", rawURL)
	}
	return nil
}

// CompletedMatcher recognises <channel>_<message id>_<media id>.<ext> files.
func (d *Source) CompletedMatcher(rawURL string) func(string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" {
		return nil // a channel link, not a message
	}
	id := parts[len(parts)-1]
	return func(name string) bool {
		parts := strings.Split(strings.TrimSuffix(name, filepath.Ext(name)), "_")
		return len(parts) >= 2 && parts[1] == id
	}
}

// Download fetches the message's media with tdl, then reads its caption
// from the message cache or a bounded export.
func (d *Source) Download(ctx context.Context, job *source.Job) (*source.Result, error) {
	download := job.Task

	// Refresh channel names for metadata at most every 7 days; failures don't block.
	d.UpdateChannelListIfNeeded(ctx)

	// A task that already has files in the library (for example one recovered
	// after a restart) keeps them; files the user deleted are not fetched again.
	if previous := d.getExistingDownloadedFiles(download); len(previous) > 0 {
		var remaining []string
		for _, file := range previous {
			if source.FileExists(file) {
				remaining = append(remaining, file)
			}
		}
		if len(remaining) == 0 {
			return nil, domain.NewNoRetryError(fmt.Errorf("the files from the earlier download were deleted; not downloading them again"))
		}
		var meta domain.MediaMetadata
		_ = json.Unmarshal([]byte(download.Metadata), &meta)
		return &source.Result{Files: remaining, Meta: &meta}, nil
	}

	if err := job.Exec(ctx, nil, d.config.TDLBinary, d.buildTDLCommand(download, job.Dir)...); err != nil {
		return nil, fmt.Errorf("tdl failed: %w", err)
	}
	files, err := source.MediaFiles(job.Dir)
	if err != nil {
		return nil, fmt.Errorf("find downloaded files: %w", err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no files downloaded")
	}

	// The message ID in tdl's file name is more accurate than the URL's when
	// tdl resolved the link to a different message.
	messageURL := download.URL
	if actualMsgID := extractMessageIDFromFilename(filepath.Base(files[0])); actualMsgID != "" {
		messageURL = fmt.Sprintf("https://t.me/c/%s/%s", extractTelegramChannel(download.URL), actualMsgID)
		if d.eventLogger != nil {
			d.eventLogger.LogQueueEvent("telegram_actual_message_id",
				slog.String("download_id", download.ID),
				slog.String("url_message_id", extractTelegramID(download.URL)),
				slog.String("actual_message_id", actualMsgID))
		}
	}

	// Prefer cached content, then a bounded export that resolves album
	// captions. Group/default can still fall back to the full cache-warm path.
	channel := extractTelegramChannel(messageURL)
	msgID := extractTelegramID(messageURL)
	var messageData *TelegramMessageData
	if download.Mode == domain.ModeSingle {
		messageData = d.fetchSingleMessageData(ctx, channel, msgID)
	} else if messageData, err = d.extractMessageContent(ctx, messageURL); err != nil && d.eventLogger != nil {
		d.eventLogger.LogAppError("Failed to extract message content", slog.String("url", messageURL), slog.Any("error", err))
	}
	return &source.Result{Files: files, Meta: d.buildTelegramMetadata(download.URL, messageData, nil)}, nil
}

// tdlBaseArgs returns the common authentication and storage arguments for all tdl commands.
func (d *Source) tdlBaseArgs() []string {
	return []string{
		"-n", d.config.Profile,
		"--storage", fmt.Sprintf("type=%s,path=%s", d.config.StorageType, d.config.StoragePath),
	}
}

func (d *Source) toolsDir() string {
	if filepath.IsAbs(d.config.TDLBinary) {
		return filepath.Dir(d.config.TDLBinary)
	}
	return ""
}

// buildTDLCommand builds the tdl command with appropriate flags.
func (d *Source) buildTDLCommand(download *domain.Download, tempDir string) []string {
	args := append(d.tdlBaseArgs(),
		"dl",
		"-u", download.URL,
		"-d", tempDir,
	)

	// Determine if we should use --group flag
	useGroup := d.config.UseGroup
	switch download.Mode {
	case domain.ModeSingle:
		useGroup = false
	case domain.ModeGroup:
		useGroup = true
	}

	if useGroup {
		args = append(args, "--group")
	}

	if d.config.RewriteExt {
		args = append(args, "--rewrite-ext")
	}

	// Always skip files with the same name and size to avoid re-downloading
	args = append(args, "--skip-same")

	// Always continue unfinished downloads non-interactively.
	// Why: tdl prompts "Found unfinished download, continue?" on resume, but
	// the subprocess has no stdin/TTY so the prompt fails with EOF.
	args = append(args, "--continue")

	// Use takeout mode if configured (useful for large downloads)
	if d.config.Takeout {
		args = append(args, "--takeout")
		if d.eventLogger != nil {
			d.eventLogger.LogQueueEvent("telegram_takeout_mode",
				slog.String("download_id", download.ID),
				slog.String("url", download.URL))
		}
	}

	// Add extra parameters if configured
	if d.config.ExtraParams != "" {
		extraArgs := strings.Fields(d.config.ExtraParams)
		args = append(args, extraArgs...)
	}

	return args
}

// getExistingDownloadedFiles extracts the list of downloaded files from the download's metadata.
// Returns an empty slice if no metadata exists or metadata is invalid.
func (d *Source) getExistingDownloadedFiles(download *domain.Download) []string {
	if download.Metadata == "" {
		if d.eventLogger != nil {
			d.eventLogger.LogQueueEvent("telegram_metadata_empty",
				slog.String("download_id", download.ID),
				slog.String("url", download.URL))
		}
		return nil
	}

	var metadata map[string]interface{}
	if err := json.Unmarshal([]byte(download.Metadata), &metadata); err != nil {
		if d.eventLogger != nil {
			d.eventLogger.LogAppError("telegram_metadata_parse_error",
				slog.String("download_id", download.ID),
				slog.Any("error", err))
		}
		return nil
	}

	filesRaw, ok := metadata["files"]
	if !ok {
		if d.eventLogger != nil {
			d.eventLogger.LogQueueEvent("telegram_metadata_no_files_key",
				slog.String("download_id", download.ID),
				slog.String("metadata_keys", fmt.Sprintf("%v", metadataKeys(metadata))))
		}
		return nil
	}

	filesSlice, ok := filesRaw.([]interface{})
	if !ok {
		return nil
	}

	var files []string
	for _, f := range filesSlice {
		if fileStr, ok := f.(string); ok {
			files = append(files, fileStr)
		}
	}

	return files
}

func metadataKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
