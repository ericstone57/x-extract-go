package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// telegramMessageLookup reads the Telegram message cache.
type telegramMessageLookup interface {
	GetMessage(channelID, messageID string) (*domain.TelegramMessageCache, error)
	GetMessagesByGroupedID(channelID, groupedID string) ([]domain.TelegramMessageCache, error)
	GetNearbyMessages(channelID, messageID string, msgRange int) ([]domain.TelegramMessageCache, error)
}

// CaptionRepairResult reports what RepairTelegramCaptions changed, or would
// change on a dry run.
type CaptionRepairResult struct {
	DryRun   bool     `json:"dry_run"`
	Sidecars []string `json:"sidecars"` // .info.json files given a caption
	Tasks    []string `json:"tasks"`    // task IDs whose metadata got a caption
	Errors   []string `json:"errors,omitempty"`
}

// RepairTelegramCaptions fills in empty captions of completed Telegram
// downloads from the message cache, using album (grouped) messages and
// nearby messages when the file's own message has no text. It updates the
// .info.json sidecars in the completed folder and the task metadata, and
// never downloads anything.
func (dm *DownloadManager) RepairTelegramCaptions(dryRun bool) (*CaptionRepairResult, error) {
	cache, ok := dm.repo.(telegramMessageLookup)
	if !ok {
		return nil, fmt.Errorf("the Telegram message cache is unavailable")
	}
	metadataRepo, ok := dm.repo.(domain.DownloadMetadataRepository)
	if !ok {
		return nil, fmt.Errorf("caption metadata updates are unavailable")
	}
	result := &CaptionRepairResult{DryRun: dryRun, Sidecars: []string{}, Tasks: []string{}}

	completedDir := dm.config.CompletedDir()
	entries, err := os.ReadDir(completedDir)
	if err != nil {
		return nil, fmt.Errorf("read completed folder: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".info.json") {
			continue
		}
		channelID, msgID := extractChannelIDFromFilename(name), extractMessageIDFromFilename(name)
		if channelID == "" || msgID == "" {
			continue
		}
		path := filepath.Join(completedDir, name)
		metadata, ok := readJSONObject(path)
		if desc, _ := metadata["description"].(string); !ok || desc != "" {
			continue
		}
		text := resolveMessageText(cache, channelID, msgID)
		if urlMsgID, ok := metadata["id"].(string); text == "" && ok && urlMsgID != msgID {
			text = resolveMessageText(cache, channelID, urlMsgID)
		}
		if text == "" {
			continue
		}
		metadata["description"] = text
		if !dryRun {
			data, _ := json.MarshalIndent(metadata, "", "  ")
			if err := os.WriteFile(path, data, 0644); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", name, err))
				continue
			}
		}
		result.Sidecars = append(result.Sidecars, name)
	}

	downloads, err := dm.repo.FindAll(map[string]interface{}{"platform": domain.PlatformTelegram, "status": domain.StatusCompleted})
	if err != nil {
		return nil, fmt.Errorf("list Telegram tasks: %w", err)
	}
	for _, dl := range downloads {
		var metadata map[string]interface{}
		if dl.Metadata == "" || json.Unmarshal([]byte(dl.Metadata), &metadata) != nil {
			continue
		}
		if desc, _ := metadata["description"].(string); desc != "" {
			continue
		}
		channelID, msgID := extractIDsFromDownload(dl, metadata)
		if channelID == "" || msgID == "" {
			continue
		}
		text := resolveMessageText(cache, channelID, msgID)
		if text == "" {
			continue
		}
		metadata["description"] = text
		updated, _ := json.Marshal(metadata)
		if !dryRun {
			// Conditional, so a task changed meanwhile is not overwritten.
			if changed, err := metadataRepo.UpdateMetadataIfUnchanged(dl.ID, dl.Metadata, string(updated)); err != nil || !changed {
				result.Errors = append(result.Errors, fmt.Sprintf("task %s changed or could not be saved", dl.ID))
				continue
			}
		}
		result.Tasks = append(result.Tasks, dl.ID)
	}
	return result, nil
}

func readJSONObject(path string) (map[string]interface{}, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var object map[string]interface{}
	return object, json.Unmarshal(data, &object) == nil && object != nil
}

// extractChannelIDFromFilename extracts the channel ID from a Telegram filename.
// Format: {channel_id}_{message_id}_{media_id}.{ext}
// Returns empty string if the first part is not a numeric channel ID.
func extractChannelIDFromFilename(filename string) string {
	name := strings.TrimSuffix(filename, filepath.Ext(filename))
	// Handle .info.json double extension
	name = strings.TrimSuffix(name, ".info")
	parts := strings.Split(name, "_")
	if len(parts) < 2 {
		return ""
	}
	// Validate that it's a numeric channel ID (Telegram private channels)
	if _, err := strconv.ParseInt(parts[0], 10, 64); err != nil {
		return ""
	}
	return parts[0]
}

// resolveMessageText looks up message text from the cache repository,
// using grouped message resolution and nearby message fallback.
func resolveMessageText(repo telegramMessageLookup, channelID, messageID string) string {
	// First try direct lookup
	cached, err := repo.GetMessage(channelID, messageID)
	if err != nil {
		return ""
	}
	if cached != nil && cached.Text != "" {
		return cached.Text
	}

	// If message exists and belongs to an album, resolve only within that album.
	// A known album must never inherit a caption from a different album nearby.
	if cached != nil && cached.GroupedID != "" {
		grouped, err := repo.GetMessagesByGroupedID(channelID, cached.GroupedID)
		if err == nil {
			for _, g := range grouped {
				if g.Text != "" {
					return g.Text
				}
			}
		}
		return ""
	}

	// Fallback: search nearby message IDs (±3) for text
	nearby, err := repo.GetNearbyMessages(channelID, messageID, 3)
	if err == nil {
		for _, n := range nearby {
			if n.Text != "" {
				return n.Text
			}
		}
	}

	return ""
}

// extractIDsFromDownload extracts channel ID and message ID from a download record.
// Tries to extract from the files list first (filename), then from the URL.
func extractIDsFromDownload(dl *domain.Download, metadata map[string]interface{}) (channelID, msgID string) {
	// Try extracting from files list in metadata
	if filesRaw, ok := metadata["files"].([]interface{}); ok && len(filesRaw) > 0 {
		if filePath, ok := filesRaw[0].(string); ok {
			filename := filepath.Base(filePath)
			channelID = extractChannelIDFromFilename(filename)
			msgID = extractMessageIDFromFilename(filename)
			if channelID != "" && msgID != "" {
				return channelID, msgID
			}
		}
	}

	// Fallback: extract from URL (format: https://t.me/c/{channel_id}/{message_id})
	url := dl.URL
	parts := strings.Split(url, "/")
	if len(parts) >= 5 && parts[3] == "c" {
		// Private channel: https://t.me/c/1234567890/messageid
		return parts[4], parts[len(parts)-1]
	}

	return "", ""
}

// Format: {channel_id}_{message_id}_{media_id}.{ext}
func extractMessageIDFromFilename(filename string) string {
	name := strings.TrimSuffix(filename, filepath.Ext(filename))
	parts := strings.Split(name, "_")
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}
