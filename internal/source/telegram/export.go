package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

// TelegramExportData represents the structure of tdl chat export JSON.
type TelegramExportData struct {
	ID       int64                 `json:"id"`
	Messages []TelegramMessageData `json:"messages"`
}

// TelegramMessageData represents a single message in the export.
type TelegramMessageData struct {
	ID   int                 `json:"id"`
	Type string              `json:"type"`
	File string              `json:"file"`
	Date int64               `json:"date"`
	Text string              `json:"text"`
	Raw  *TelegramRawMessage `json:"raw,omitempty"` // Raw message data when --raw flag is used
}

// TelegramRawMessage represents the raw Telegram message structure from tdl --raw export.
// This is a subset of the tg.Message structure from gotd/td.
type TelegramRawMessage struct {
	FromID     *TelegramPeerUser `json:"from_id,omitempty"`     // Sender info
	PeerID     *TelegramPeerInfo `json:"peer_id,omitempty"`     // Chat/channel info
	PostAuthor string            `json:"post_author,omitempty"` // Author signature for channel posts
	GroupedID  int64             `json:"GroupedID,omitempty"`   // Media group ID for album messages (PascalCase from gotd/td)
}

// TelegramPeerUser represents a user peer in Telegram.
type TelegramPeerUser struct {
	UserID int64 `json:"user_id,omitempty"`
}

// TelegramPeerInfo represents peer information (can be user, chat, or channel).
type TelegramPeerInfo struct {
	ChannelID int64 `json:"channel_id,omitempty"`
	ChatID    int64 `json:"chat_id,omitempty"`
	UserID    int64 `json:"user_id,omitempty"`
}

// cachedToMessageData converts a TelegramMessageCache to TelegramMessageData,
// resolving grouped message text if the message has no text but belongs to a media group.
// Strategy: 1) Use grouped_id to find text from other messages in the same album
//  2. For messages without an album ID, search nearby message IDs (±3).
func (d *Source) cachedToMessageData(cached *domain.TelegramMessageCache) *TelegramMessageData {
	text := cached.Text

	if text == "" && d.messageCacheRepo != nil {
		text = d.resolveGroupedText(cached.ChannelID, cached.MessageID, cached.GroupedID)
	}

	groupedID, _ := strconv.ParseInt(cached.GroupedID, 10, 64)
	return &TelegramMessageData{
		ID:   parseMessageID(cached.MessageID),
		Text: text,
		Date: cached.Date,
		Raw: &TelegramRawMessage{
			GroupedID: groupedID,
			FromID: &TelegramPeerUser{
				UserID: parseSenderID(cached.SenderID),
			},
		},
	}
}

// resolveGroupedText attempts to find message text from grouped messages or nearby messages.
// Returns the found text, or empty string if nothing found.
func (d *Source) resolveGroupedText(channelID, messageID, groupedID string) string {
	if groupedID != "" {
		grouped, err := d.messageCacheRepo.GetMessagesByGroupedID(channelID, groupedID)
		if err == nil {
			for _, g := range grouped {
				if g.Text != "" {
					if d.eventLogger != nil {
						d.eventLogger.LogQueueEvent("telegram_grouped_text_found",
							slog.String("channel", channelID),
							slog.String("message_id", messageID),
							slog.String("source_message_id", g.MessageID),
							slog.String("grouped_id", groupedID))
					}
					return g.Text
				}
			}
		}
		// A known album must never inherit a caption from a different album.
		return ""
	}

	nearby, err := d.messageCacheRepo.GetNearbyMessages(channelID, messageID, 3)
	if err == nil {
		for _, n := range nearby {
			if n.Text != "" {
				if d.eventLogger != nil {
					d.eventLogger.LogQueueEvent("telegram_nearby_text_found",
						slog.String("channel", channelID),
						slog.String("message_id", messageID),
						slog.String("source_message_id", n.MessageID))
				}
				return n.Text
			}
		}
	}

	return ""
}

// extractMessageContent fetches message content from Telegram using tdl chat export.
// It prefers cached content and a bounded album export before warming the full cache.
func (d *Source) extractMessageContent(ctx context.Context, url string) (*TelegramMessageData, error) {
	channel := extractTelegramChannel(url)
	messageID := extractTelegramID(url)

	if channel == "unknown" || messageID == "unknown" {
		return nil, fmt.Errorf("invalid Telegram URL format")
	}

	if d.messageCacheRepo != nil {
		cached, err := d.messageCacheRepo.GetMessage(channel, messageID)
		if err == nil && cached != nil {
			if msg := d.cachedToMessageData(cached); msg.Text != "" {
				return msg, nil
			}
		}
	}

	// Fetch the album directly before attempting an expensive full-channel export.
	// Empty cache entries may predate their caption-bearing sibling.
	msgIDInt, err := strconv.Atoi(messageID)
	if err != nil || msgIDInt < 1 {
		return nil, fmt.Errorf("invalid Telegram message ID: %s", messageID)
	}
	msg, exportErr := d.exportMessageFromTelegram(ctx, channel, messageID, msgIDInt+telegramMessageExportWindow)
	if exportErr == nil {
		return msg, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if d.messageCacheRepo != nil {
		hasCache, err := d.messageCacheRepo.HasChannelCache(channel)
		if err == nil && hasCache {
			cachedIDs, _ := d.messageCacheRepo.GetCachedMessages(channel)
			if d.eventLogger != nil {
				d.eventLogger.LogQueueEvent("telegram_export_with_filter",
					slog.String("channel", channel),
					slog.String("message_id", messageID),
					slog.Int("cached_messages_count", len(cachedIDs)),
					slog.String("action", "Exporting all messages, saving only new ones"))
			}
			if err := d.exportAndCacheChannel(ctx, channel, cachedIDs); err != nil {
				if d.eventLogger != nil {
					d.eventLogger.LogAppError("Failed to export and save new messages", slog.Any("error", err))
				}
			} else if cached, err := d.messageCacheRepo.GetMessage(channel, messageID); err == nil && cached != nil {
				return d.cachedToMessageData(cached), nil
			}
		} else {
			if d.eventLogger != nil {
				d.eventLogger.LogQueueEvent("telegram_full_channel_export",
					slog.String("channel", channel),
					slog.String("message_id", messageID),
					slog.String("action", "Exporting all messages from channel and caching"))
			}
			if err := d.exportAndCacheChannel(ctx, channel, nil); err != nil {
				if d.eventLogger != nil {
					d.eventLogger.LogAppError("Failed to export channel for cache", slog.Any("error", err))
				}
			} else if cached, err := d.messageCacheRepo.GetMessage(channel, messageID); err == nil && cached != nil {
				return d.cachedToMessageData(cached), nil
			}
		}
	}

	return nil, exportErr
}

// exportAndCacheChannel exports all messages from a channel and caches them.
// When skipIDs is non-nil, messages already present in skipIDs are skipped
// (tdl has no date-based export filter, so incremental caching filters client-side).
func (d *Source) exportAndCacheChannel(ctx context.Context, channel string, skipIDs map[string]bool) error {
	prefix := "export_all"
	if skipIDs != nil {
		prefix = "export_new"
	}
	tempFile := filepath.Join(d.incomingDir, fmt.Sprintf("%s_%s.json", prefix, channel))
	defer os.Remove(tempFile)

	args := append(d.tdlBaseArgs(),
		"chat", "export",
		"-c", channel,
		"--with-content",
		"--raw",
		"-o", tempFile,
	)

	output, err := source.RunCommand(ctx, d.toolsDir(), d.config.TDLBinary, args...)
	if err != nil {
		return fmt.Errorf("failed to export channel: %w, output: %s", err, string(output))
	}

	data, err := os.ReadFile(tempFile)
	if err != nil {
		return fmt.Errorf("failed to read export file: %w", err)
	}

	var exportData TelegramExportData
	if err := json.Unmarshal(data, &exportData); err != nil {
		return fmt.Errorf("failed to parse export data: %w", err)
	}

	caches := make([]domain.TelegramMessageCache, 0, len(exportData.Messages))
	for _, msg := range exportData.Messages {
		msgID := strconv.Itoa(msg.ID)
		if skipIDs[msgID] {
			continue
		}
		caches = append(caches, domain.TelegramMessageCache{
			ChannelID: channel,
			MessageID: msgID,
			Text:      msg.Text,
			Date:      msg.Date,
			SenderID:  formatSenderID(msg.Raw),
			GroupedID: formatGroupedID(msg.Raw),
		})
	}

	if len(caches) == 0 {
		if d.eventLogger != nil && skipIDs != nil {
			d.eventLogger.LogQueueEvent("telegram_no_new_messages",
				slog.String("channel", channel),
				slog.Int("cached_count", len(skipIDs)))
		}
		return nil
	}

	if err := d.messageCacheRepo.SaveMessages(caches); err != nil {
		return fmt.Errorf("failed to save message cache: %w", err)
	}

	if d.eventLogger != nil {
		if skipIDs != nil {
			d.eventLogger.LogQueueEvent("telegram_new_messages_cached",
				slog.String("channel", channel),
				slog.Int("new_messages_cached", len(caches)),
				slog.Int("total_cached_before", len(skipIDs)))
		} else {
			d.eventLogger.LogQueueEvent("telegram_all_messages_cached",
				slog.String("channel", channel),
				slog.Int("messages_cached", len(caches)))
		}
	}

	return nil
}

// fetchSingleMessageData retrieves a caption from cache or a bounded album export.
// It never exports the full channel, and preserves cached metadata on export failure.
func (d *Source) fetchSingleMessageData(ctx context.Context, channel, messageID string) *TelegramMessageData {
	var cachedData *TelegramMessageData
	if d.messageCacheRepo != nil {
		if cached, err := d.messageCacheRepo.GetMessage(channel, messageID); err == nil && cached != nil {
			cachedData = d.cachedToMessageData(cached)
			if cachedData.Text != "" {
				return cachedData
			}
		}
	}

	msgIDInt, err := strconv.Atoi(messageID)
	if err != nil || msgIDInt < 1 {
		return nil
	}
	msg, err := d.exportMessageFromTelegram(ctx, channel, messageID, msgIDInt+telegramMessageExportWindow)
	if err != nil {
		if d.eventLogger != nil {
			d.eventLogger.LogAppError("telegram single-mode narrow export failed",
				slog.String("channel", channel),
				slog.String("message_id", messageID),
				slog.Any("error", err))
		}
		return cachedData
	}
	return msg
}

// exportMessageFromTelegram exports a bounded range of messages from Telegram and
// returns the target message with text resolved from the same album. The range
// includes earlier siblings too, since the caption may precede the requested media.
func (d *Source) exportMessageFromTelegram(ctx context.Context, channel, messageID string, endID int) (*TelegramMessageData, error) {
	msgIDInt, err := strconv.Atoi(messageID)
	if err != nil || msgIDInt < 1 || endID < msgIDInt {
		return nil, fmt.Errorf("invalid Telegram message range: %s,%d", messageID, endID)
	}
	startID := msgIDInt - telegramMessageExportWindow
	if startID < 1 {
		startID = 1
	}
	rangeArg := fmt.Sprintf("%d,%d", startID, endID)

	tempFile := filepath.Join(d.incomingDir, fmt.Sprintf("export_%s_%s.json", channel, messageID))
	defer os.Remove(tempFile)

	args := append(d.tdlBaseArgs(),
		"chat", "export",
		"-c", channel,
		"-T", "id",
		"-i", rangeArg,
		"--with-content",
		"--raw",
		"-o", tempFile,
	)

	output, err := source.RunCommand(ctx, d.toolsDir(), d.config.TDLBinary, args...)
	if err != nil {
		return nil, fmt.Errorf("tdl export [%s]: %w — %s", rangeArg, err, string(output))
	}

	data, err := os.ReadFile(tempFile)
	if err != nil {
		return nil, fmt.Errorf("read export file: %w", err)
	}

	var exportData TelegramExportData
	if err := json.Unmarshal(data, &exportData); err != nil {
		return nil, fmt.Errorf("parse export data: %w", err)
	}

	// Cache every original message before resolving text. Storing borrowed captions
	// on the target would hide later edits and lose the caption's true source.
	if d.messageCacheRepo != nil {
		entries := make([]domain.TelegramMessageCache, 0, len(exportData.Messages))
		for _, msg := range exportData.Messages {
			entries = append(entries, domain.TelegramMessageCache{
				ChannelID: channel,
				MessageID: strconv.Itoa(msg.ID),
				Text:      msg.Text,
				Date:      msg.Date,
				SenderID:  formatSenderID(msg.Raw),
				GroupedID: formatGroupedID(msg.Raw),
			})
		}
		if err := d.messageCacheRepo.SaveMessages(entries); err != nil && d.eventLogger != nil {
			d.eventLogger.LogAppError("failed to cache Telegram album export", slog.Any("error", err))
		}
	}

	for _, msg := range exportData.Messages {
		if msg.ID != msgIDInt {
			continue
		}
		if msg.Text == "" && msg.Raw != nil && msg.Raw.GroupedID != 0 {
			for _, sibling := range exportData.Messages {
				if sibling.Raw != nil && sibling.Raw.GroupedID == msg.Raw.GroupedID && sibling.Text != "" {
					msg.Text = sibling.Text
					break
				}
			}
		}
		return &msg, nil
	}

	return nil, fmt.Errorf("message %s not found in export range [%s]", messageID, rangeArg)
}

// FetchCaption retrieves fresh message/album text without downloading media or
// accepting a stale cache hit. The caller serializes access to the tdl session.
func (d *Source) FetchCaption(ctx context.Context, messageURL string) (string, error) {
	if err := d.Validate(messageURL); err != nil {
		return "", err
	}
	channel := extractTelegramChannel(messageURL)
	messageID := extractTelegramID(messageURL)
	id, err := strconv.Atoi(messageID)
	if err != nil || id < 1 {
		return "", fmt.Errorf("invalid Telegram message ID")
	}
	if err := os.MkdirAll(d.incomingDir, 0755); err != nil {
		return "", err
	}
	msg, err := d.exportMessageFromTelegram(ctx, channel, messageID, id+telegramMessageExportWindow)
	if err != nil {
		return "", fmt.Errorf("fetch Telegram caption: %w", err)
	}
	if strings.TrimSpace(msg.Text) == "" {
		return "", fmt.Errorf("no caption found on this Telegram message or its album; existing captions were kept")
	}
	return msg.Text, nil
}
