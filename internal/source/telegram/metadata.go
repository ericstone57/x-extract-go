package telegram

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

var hashtagPattern = regexp.MustCompile(`#\w+`)

// extractMessageIDFromFilename extracts the message ID from a Telegram downloaded filename.
// Format: {channel_id}_{message_id}_{media_id}.{ext}
// Example: 3464638440_2685_6086895199301864978.jpg -> returns "2685"
func extractMessageIDFromFilename(filename string) string {
	name := strings.TrimSuffix(filename, filepath.Ext(filename))
	parts := strings.Split(name, "_")
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}

// buildTelegramMetadata builds a unified MediaMetadata from Telegram message data.
// This is the single source of truth for all Telegram metadata — used by both
// per-file .info.json generation and the download record metadata.
func (d *Source) buildTelegramMetadata(url string, messageData *TelegramMessageData, files []string) *domain.MediaMetadata {
	messageID := extractTelegramID(url)
	channelID := extractTelegramChannel(url)
	isPrivateChannel := isPrivateChannelURL(url)

	// Look up channel name from repository (falls back to channelID if not found)
	channelName := d.GetChannelName(channelID)

	// Default values - use channel name as fallback for uploader
	uploaderName := channelName
	uploaderID := channelID
	description := ""
	timestamp := time.Now().Unix()
	uploadDate := time.Now().Format("20060102")
	tags := []string{}

	if messageData != nil {
		if messageData.Text != "" {
			description = messageData.Text
		}
		if messageData.Date > 0 {
			timestamp = messageData.Date
			uploadDate = time.Unix(messageData.Date, 0).Format("20060102")
		}
		tags = extractHashtags(messageData.Text)
		uploaderName, uploaderID = extractSenderInfo(messageData, channelName)
	}

	tags = append(tags, "telegram")

	// Build title: "{uploader_name}_{channel_name}_{message_id}"
	title := fmt.Sprintf("%s_%s_%s", uploaderName, channelName, messageID)

	// Build uploader: "{channel_name}_{uploader_name}" (or just channel if same)
	uploader := channelName
	if uploaderName != channelName {
		uploader = fmt.Sprintf("%s_%s", channelName, uploaderName)
	}

	var uploaderURL, webpageURL string
	if isPrivateChannel {
		uploaderURL = fmt.Sprintf("https://t.me/c/%s", channelID)
		webpageURL = fmt.Sprintf("https://t.me/c/%s/%s", channelID, messageID)
	} else {
		uploaderURL = fmt.Sprintf("https://t.me/%s", channelID)
		webpageURL = fmt.Sprintf("https://t.me/%s/%s", channelID, messageID)
	}

	return &domain.MediaMetadata{
		ID:           messageID,
		Title:        title,
		Description:  description,
		Uploader:     uploader,
		UploaderID:   uploaderID,
		UploaderURL:  uploaderURL,
		WebpageURL:   webpageURL,
		URL:          url,
		Timestamp:    timestamp,
		UploadDate:   uploadDate,
		Tags:         tags,
		Platform:     "telegram",
		Extractor:    "telegram",
		ExtractorKey: "Telegram",
		Files:        files,
	}
}

// extractHashtags extracts unique lowercase hashtags from message text.
func extractHashtags(text string) []string {
	matches := hashtagPattern.FindAllString(text, -1)

	seen := make(map[string]bool)
	var tags []string
	for _, tag := range matches {
		tagLower := strings.ToLower(tag)
		if !seen[tagLower] {
			seen[tagLower] = true
			tags = append(tags, tagLower)
		}
	}

	return tags
}

// extractTelegramID extracts ID from a Telegram URL.
func extractTelegramID(url string) string {
	parts := strings.Split(url, "/")
	if len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return "unknown"
}

// extractTelegramChannel extracts channel/chat name from a Telegram URL.
// Handles both public (https://t.me/channelname/id) and private (https://t.me/c/1234567890/id) URLs.
func extractTelegramChannel(url string) string {
	parts := strings.Split(url, "/")
	if len(parts) >= 4 {
		if parts[3] == "c" && len(parts) >= 5 {
			return parts[4]
		}
		return parts[3]
	}
	return "unknown"
}

// isPrivateChannelURL checks if a Telegram URL is for a private channel (https://t.me/c/...).
func isPrivateChannelURL(url string) bool {
	parts := strings.Split(url, "/")
	return len(parts) >= 5 && parts[3] == "c"
}

// extractSenderInfo extracts (uploaderName, uploaderID) from raw message data,
// falling back to channel when sender info is unavailable.
func extractSenderInfo(messageData *TelegramMessageData, channel string) (string, string) {
	if messageData == nil || messageData.Raw == nil {
		return channel, channel
	}

	raw := messageData.Raw
	if raw.PostAuthor != "" {
		cleanAuthor := strings.ReplaceAll(raw.PostAuthor, " ", "_")
		return cleanAuthor, cleanAuthor
	}
	if raw.FromID != nil && raw.FromID.UserID != 0 {
		userIDStr := fmt.Sprintf("%d", raw.FromID.UserID)
		return channel, userIDStr
	}

	return channel, channel
}

func parseMessageID(id string) int {
	idInt, _ := strconv.Atoi(id)
	return idInt
}

func parseSenderID(id string) int64 {
	idInt, _ := strconv.ParseInt(id, 10, 64)
	return idInt
}

func formatSenderID(raw *TelegramRawMessage) string {
	if raw == nil || raw.FromID == nil {
		return ""
	}
	return fmt.Sprintf("%d", raw.FromID.UserID)
}

func formatGroupedID(raw *TelegramRawMessage) string {
	if raw == nil || raw.GroupedID == 0 {
		return ""
	}
	return fmt.Sprintf("%d", raw.GroupedID)
}
