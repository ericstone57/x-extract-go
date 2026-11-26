package app

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func (i *EagleImporter) currentLibrary(ctx context.Context) (domain.EagleLibrary, error) {
	var data struct {
		Library domain.EagleLibrary `json:"library"`
	}
	err := i.captionRequest(ctx, http.MethodGet, "/api/library/info", nil, &data)
	if err != nil {
		return data.Library, fmt.Errorf("read Eagle library: %w", err)
	}
	if strings.TrimSpace(data.Library.Path) == "" {
		return data.Library, fmt.Errorf("Eagle did not identify the open library")
	}
	data.Library.Path = filepath.Clean(data.Library.Path)
	return data.Library, nil
}

func (i *EagleImporter) requireLibrary(ctx context.Context, expected domain.EagleLibrary) error {
	current, err := i.currentLibrary(ctx)
	if err != nil {
		return err
	}
	if expected.Path == "" || current.Path != expected.Path {
		return fmt.Errorf("open the original Eagle library %q (%s) and try again; no other library will be used", expected.Name, expected.Path)
	}
	return nil
}

func (i *EagleImporter) saveEagleState(download *domain.Download) error {
	repo, ok := i.repo.(domain.EagleStateRepository)
	if !ok {
		return fmt.Errorf("Eagle task persistence is unavailable")
	}
	download.Eagle.CheckedAt = time.Now()
	return repo.UpdateEagleState(download.ID, download.Eagle)
}

func captionHash(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func summarizeEagleCaptions(state *domain.EagleTaskState) {
	if len(state.Items) == 0 {
		state.CaptionStatus = "unknown"
		return
	}
	synced, missing := 0, 0
	for _, item := range state.Items {
		if item.CaptionStatus == "synced" {
			synced++
		}
		if item.CaptionStatus == "missing" {
			missing++
		}
	}
	switch {
	case synced == len(state.Items):
		state.CaptionStatus = "synced"
	case missing == len(state.Items):
		state.CaptionStatus = "missing"
	case synced > 0:
		state.CaptionStatus = "partial"
	default:
		state.CaptionStatus = "needs_attention"
	}
}

// recoverImportPaths uses explicit task-scoped log records, never positional
// matching between an Eagle search and the task's original file list.
func (i *EagleImporter) recoverImportPaths(download *domain.Download) map[string]string {
	paths := make(map[string]string)
	candidates := make(map[string]string)
	for _, path := range i.fileManifest.fileCandidates(download) {
		candidates[filepath.Base(path)] = path
	}
	logs, _ := filepath.Glob(filepath.Join(i.logsDir, "import-*.log"))
	pattern := regexp.MustCompile(`\[auto-` + regexp.QuoteMeta(download.ID) + `-[^\]]+\] Imported (.+) as (\S+)$`)
	for _, path := range logs {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			match := pattern.FindStringSubmatch(scanner.Text())
			if len(match) == 3 && candidates[match[1]] != "" {
				paths[match[2]] = candidates[match[1]]
			}
		}
		file.Close()
	}
	return paths
}

// trackedCaptionItems discovers older imports once, or resolves saved IDs
// directly. Missing/deleted saved items never cause a fallback to other items.
func (i *EagleImporter) trackedCaptionItems(ctx context.Context, download *domain.Download) ([]eagleCaptionItem, error) {
	library, err := i.currentLibrary(ctx)
	if err != nil {
		return nil, err
	}
	if download.Eagle != nil && len(download.Eagle.Items) > 0 {
		if err := i.requireLibrary(ctx, download.Eagle.Library); err != nil {
			return nil, err
		}
		items := make([]eagleCaptionItem, 0, len(download.Eagle.Items))
		for _, link := range download.Eagle.Items {
			item, err := i.captionItem(ctx, link.ItemID)
			if err != nil || item.IsDeleted {
				return nil, fmt.Errorf("saved Eagle item %s is unavailable or deleted; restore it in the original library", link.ItemID)
			}
			items = append(items, item)
		}
		if err := i.requireLibrary(ctx, library); err != nil {
			return nil, err
		}
		return items, nil
	}
	items, err := i.findCaptionItems(ctx, download)
	if err != nil {
		return nil, err
	}
	if err := i.requireLibrary(ctx, library); err != nil {
		return nil, err
	}
	paths := i.recoverImportPaths(download)
	state := &domain.EagleTaskState{Library: library, ImportStatus: "linked", CaptionStatus: "unknown", Items: []domain.EagleTaskItem{}}
	for _, item := range items {
		link := domain.EagleTaskItem{ItemID: item.ID, FilePath: paths[item.ID], ImportStatus: "linked", CaptionStatus: "unknown"}
		if item.Annotation == "" {
			link.CaptionStatus = "missing"
		}
		state.Items = append(state.Items, link)
	}
	download.Eagle = state
	summarizeEagleCaptions(state)
	if err := i.saveEagleState(download); err != nil {
		return nil, err
	}
	return items, nil
}

// LinkEagleItems is a local tracking operation. It never edits/imports Eagle media.
func (dm *DownloadManager) LinkEagleItems(ctx context.Context, id string) (*domain.EagleTaskState, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	download, err := dm.repo.FindByID(id)
	if err != nil || download == nil {
		return nil, ErrCaptionTaskNotFound
	}
	if download.Status != domain.StatusCompleted {
		return nil, fmt.Errorf("only completed tasks can be linked to Eagle")
	}
	importer := dm.eagleImporter
	if importer == nil {
		return nil, fmt.Errorf("Eagle is not configured")
	}
	if !importer.mu.TryLock() {
		return nil, ErrCaptionEagleBusy
	}
	defer importer.mu.Unlock()
	// Re-read after taking the lock so an import that just finished cannot
	// have its saved IDs replaced by legacy discovery.
	download, err = dm.repo.FindByID(id)
	if err != nil || download == nil || download.Status != domain.StatusCompleted {
		return nil, ErrCaptionTaskNotFound
	}
	items, err := importer.trackedCaptionItems(ctx, download)
	if err != nil {
		return nil, err
	}
	// A checked link confirms item existence, not a historical import time.
	var meta domain.MediaMetadata
	if download.Metadata != "" {
		_ = json.Unmarshal([]byte(download.Metadata), &meta)
	}
	for index, item := range items {
		link := &download.Eagle.Items[index]
		if link.ImportStatus == "pending" {
			link.ImportStatus = "linked"
		}
		if item.Annotation == "" {
			link.CaptionStatus = "missing"
			link.CaptionSyncedAt = nil
		} else if meta.Description != "" && item.Annotation == meta.Description {
			now := time.Now()
			link.CaptionStatus = "synced"
			link.CaptionHash = captionHash(item.Annotation)
			link.CaptionSyncedAt = &now
		} else {
			link.CaptionStatus = "unknown"
			link.CaptionSyncedAt = nil
		}
	}
	if download.Eagle.ImportStatus == "importing" || download.Eagle.ImportStatus == "failed" || download.Eagle.ImportStatus == "partial" {
		download.Eagle.ImportStatus = "linked"
	}
	download.Eagle.ImportError = ""
	download.Eagle.CaptionError = ""
	summarizeEagleCaptions(download.Eagle)
	if err := importer.saveEagleState(download); err != nil {
		return nil, err
	}
	return download.Eagle, nil
}
