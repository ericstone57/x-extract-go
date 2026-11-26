package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

type eagleCaptionItem struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Website    string `json:"website"`
	Annotation string `json:"annotation"`
	IsDeleted  bool   `json:"isDeleted"`
}

func (item eagleCaptionItem) matches(sources []string) bool {
	return !item.IsDeleted && item.ID != "" && eagleItemMatchesSources(eagleManifestItem{URL: item.URL, Website: item.Website}, sources)
}

func (i *EagleImporter) captionRequest(ctx context.Context, method, path string, payload, target interface{}) error {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(i.config.APIEndpoint, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := i.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Eagle returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return err
	}
	if result.Status != "success" {
		return fmt.Errorf("Eagle could not complete the caption request")
	}
	if target != nil {
		return json.Unmarshal(result.Data, target)
	}
	return nil
}

func (i *EagleImporter) captionItem(ctx context.Context, id string) (eagleCaptionItem, error) {
	var item eagleCaptionItem
	err := i.captionRequest(ctx, http.MethodGet, "/api/item/info?id="+url.QueryEscape(id), nil, &item)
	if err == nil && item.ID != id {
		err = fmt.Errorf("Eagle returned a different item")
	}
	return item, err
}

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
			query := url.Values{"keyword": {keyword}, "limit": {"100"}, "offset": {fmt.Sprint(page * pageSize)}, "orderBy": {"CREATEDATE"}}
			var items []eagleCaptionItem
			if err := i.captionRequest(ctx, http.MethodGet, "/api/item/list?"+query.Encode(), nil, &items); err != nil {
				return nil, err
			}
			for _, item := range items {
				if item.ID == "" || seenItems[item.ID] {
					continue
				}
				seenItems[item.ID] = true
				detail, err := i.captionItem(ctx, item.ID)
				if err != nil {
					return nil, err
				}
				if detail.matches(sources) {
					found = append(found, detail)
				}
			}
			if len(items) < pageSize {
				break
			}
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no existing Eagle items match this task's source link; nothing was imported")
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
		err = i.captionRequest(ctx, http.MethodPost, "/api/item/update", map[string]string{"id": current.ID, "annotation": caption}, nil)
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
