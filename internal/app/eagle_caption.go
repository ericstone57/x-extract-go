package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
)

type eagleCaptionItem struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Annotation string `json:"annotation"`
	IsDeleted  bool   `json:"isDeleted"`
	Ext        string `json:"ext"`
	Size       int64  `json:"size"`
}

func (item eagleCaptionItem) matches(sources []string) bool {
	return !item.IsDeleted && item.ID != "" && eagleItemMatchesSources(eagleManifestItem{URL: item.URL}, sources)
}

func captionItemFrom(item eagle.Item) eagleCaptionItem {
	return eagleCaptionItem{ID: item.ID, URL: item.URL, Annotation: item.Annotation, IsDeleted: item.IsDeleted, Ext: item.Ext, Size: item.Size}
}

// captionItem reads one item. Eagle v2 never returns trashed items, so an item
// that is missing (trashed or deleted) is reported with IsDeleted set, which
// every caller already treats as unavailable.
func (i *EagleImporter) captionItem(ctx context.Context, id string) (eagleCaptionItem, error) {
	item, err := i.api.GetItem(ctx, id)
	if errors.Is(err, eagle.ErrItemNotFound) {
		return eagleCaptionItem{ID: id, IsDeleted: true}, nil
	}
	if err != nil {
		return eagleCaptionItem{}, err
	}
	if item.ID != id {
		return eagleCaptionItem{}, fmt.Errorf("Eagle returned a different item")
	}
	return captionItemFrom(item), nil
}

// errNoEagleMatch means Eagle has no item with the task's source link.
var errNoEagleMatch = errors.New("no existing Eagle items match this task's source link; nothing was imported")

// Resolve existing imports by exact source URL, never by title or message ID alone.
// Pagination must complete before any annotation is changed.
func (i *EagleImporter) findCaptionItems(ctx context.Context, download *domain.Download) ([]eagleCaptionItem, error) {
	sources := sourceURLsFromDownload(download)
	seenKeywords, seenItems := make(map[string]bool), make(map[string]bool)
	var found []eagleCaptionItem
	const pageSize = 100
	for _, keyword := range eagleSearchKeywords(sources) {
		if keyword == "" || seenKeywords[keyword] {
			continue
		}
		seenKeywords[keyword] = true
		for page := 0; ; page++ {
			if page >= 100 {
				return nil, fmt.Errorf("Eagle search is too large; caption refresh stopped without updating items")
			}
			// item/get's url filter is a case-insensitive substring match and
			// returns complete items, so no per-item detail request is needed.
			result, err := i.api.GetItems(ctx, eagle.ItemQuery{URL: keyword, Offset: page * pageSize, Limit: pageSize})
			if err != nil {
				return nil, err
			}
			for _, raw := range result.Items {
				item := captionItemFrom(raw)
				if item.ID == "" || seenItems[item.ID] {
					continue
				}
				seenItems[item.ID] = true
				if item.matches(sources) {
					found = append(found, item)
				}
			}
			if len(result.Items) < pageSize {
				break
			}
		}
	}
	if len(found) == 0 {
		return nil, errNoEagleMatch
	}
	return found, nil
}

func (i *EagleImporter) refreshEagleCaption(ctx context.Context, download *domain.Download, caption string) (result *CaptionRefreshResult, returnErr error) {
	if !i.mu.TryLock() {
		return nil, ErrCaptionEagleBusy
	}
	defer i.mu.Unlock()
	result = &CaptionRefreshResult{}
	// Read current tracking state after acquiring the import lock.
	if i.repo != nil {
		latest, err := i.repo.FindByID(download.ID)
		if err != nil || latest == nil {
			return result, ErrCaptionTaskNotFound
		}
		download.Eagle = latest.Eagle
	}
	defer func() {
		if download.Eagle == nil {
			return
		}
		if returnErr != nil {
			download.Eagle.CaptionStatus = "failed"
			download.Eagle.CaptionError = returnErr.Error()
		} else {
			summarizeEagleCaptions(download.Eagle)
			download.Eagle.CaptionError = ""
		}
		if err := i.saveEagleState(download); err != nil {
			returnErr = fmt.Errorf("caption operation finished, but Eagle tracking could not be saved: %w", err)
		}
	}()
	items, err := i.trackedCaptionItems(ctx, download)
	if err != nil {
		return result, err
	}
	var previous struct {
		Description string `json:"description"`
	}
	if download.Metadata != "" {
		_ = json.Unmarshal([]byte(download.Metadata), &previous)
	}
	for index, original := range items {
		link := &download.Eagle.Items[index]
		if err := i.requireLibrary(ctx, download.Eagle.Library); err != nil {
			return result, err
		}
		current, err := i.captionItem(ctx, original.ID)
		if err != nil {
			return result, fmt.Errorf("Eagle updated %d items before an error; retry to finish: %w", result.Updated, err)
		}
		if current.IsDeleted || current.Annotation != original.Annotation {
			link.CaptionStatus = "skipped"
			result.Skipped++
			continue
		}
		if current.Annotation == caption {
			now := time.Now()
			link.CaptionStatus = "synced"
			link.CaptionHash = captionHash(caption)
			link.CaptionSyncedAt = &now
			result.Unchanged++
			continue
		}
		old := strings.TrimSpace(current.Annotation)
		// Preserve unrelated manual notes. Missing, truncated, or previously saved
		// source captions may be replaced with the newly fetched Telegram caption.
		if old != "" && old != strings.TrimSpace(previous.Description) && !strings.HasPrefix(strings.TrimSpace(caption), old) && (link.CaptionHash == "" || captionHash(current.Annotation) != link.CaptionHash) {
			link.CaptionStatus = "skipped"
			result.Skipped++
			continue
		}
		if err := i.requireLibrary(ctx, download.Eagle.Library); err != nil {
			return result, err
		}
		err = i.api.UpdateAnnotation(ctx, current.ID, caption)
		if err != nil {
			return result, fmt.Errorf("Eagle updated %d items; an update could not be confirmed. Retry to finish: %w", result.Updated, err)
		}
		verified, err := i.captionItem(ctx, current.ID)
		if err != nil || verified.Annotation != caption {
			return result, fmt.Errorf("Eagle updated %d items; the latest annotation could not be verified. Retry to finish", result.Updated)
		}
		if err := i.requireLibrary(ctx, download.Eagle.Library); err != nil {
			return result, err
		}
		now := time.Now()
		link.CaptionStatus = "synced"
		link.CaptionHash = captionHash(caption)
		link.CaptionSyncedAt = &now
		result.Updated++
		if err := i.saveEagleState(download); err != nil {
			return result, err
		}
	}
	return result, nil
}
