package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

var (
	ErrCaptionEagleBusy      = errors.New("Eagle is busy importing; try refreshing the caption when the import finishes")
	ErrCaptionTaskNotFound   = errors.New("download not found")
	ErrCaptionTaskIneligible = errors.New("caption refresh is available for completed Telegram tasks")
	ErrCaptionRefreshBusy    = errors.New("Telegram is busy; try refreshing the caption after the current operation finishes")
)

type captionFetcher interface {
	FetchCaption(context.Context, string) (string, error)
}

// CaptionRefreshResult reports changes to existing Eagle items; it never imports.
type CaptionRefreshResult struct {
	Message   string `json:"message"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
	Skipped   int    `json:"skipped"`
}

// RefreshCaption fetches Telegram text, repairs existing Eagle annotations, then
// updates only caption metadata. It never changes queue state or media files.
func (dm *DownloadManager) RefreshCaption(ctx context.Context, id string) (*CaptionRefreshResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	download, err := dm.repo.FindByID(id)
	if err != nil || download == nil {
		return nil, ErrCaptionTaskNotFound
	}
	if download.Platform != domain.PlatformTelegram || download.Status != domain.StatusCompleted {
		return nil, ErrCaptionTaskIneligible
	}
	fetcher, ok := dm.sources.Get(domain.PlatformTelegram).(captionFetcher)
	if !ok {
		return nil, fmt.Errorf("Telegram caption retrieval is unavailable")
	}
	repo, ok := dm.repo.(domain.DownloadMetadataRepository)
	if !ok {
		return nil, fmt.Errorf("caption metadata updates are unavailable")
	}
	if dm.eagleImporter == nil {
		return nil, fmt.Errorf("Eagle is not configured")
	}
	// Share the same semaphore as downloads: tdl's session storage is exclusive.
	sem := dm.platformSemaphores[domain.PlatformTelegram]
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		return nil, ErrCaptionRefreshBusy
	}
	if err := dm.eagleImporter.IsAvailable(ctx); err != nil {
		return nil, fmt.Errorf("open Eagle and try again: %w", err)
	}
	caption, err := fetcher.FetchCaption(ctx, download.URL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(caption) == "" {
		return nil, fmt.Errorf("no Telegram caption found; existing captions were kept")
	}
	metadata, err := withCaption(download.Metadata, caption)
	if err != nil {
		return nil, fmt.Errorf("read task metadata: %w", err)
	}
	patches, err := dm.eagleImporter.captionSidecars(download, caption)
	if err != nil {
		return nil, err
	}
	// Recheck after the network fetch so deletion/status changes do not get ignored.
	latest, err := dm.repo.FindByID(id)
	if err != nil || latest == nil || latest.Status != domain.StatusCompleted || latest.Metadata != download.Metadata {
		return nil, fmt.Errorf("task changed during caption retrieval; refresh the page and try again")
	}
	result, err := dm.eagleImporter.refreshEagleCaption(ctx, download, caption)
	if err != nil {
		return result, err
	}
	for _, patch := range patches {
		if err := patch.apply(); err != nil {
			return result, fmt.Errorf("Eagle caption sync finished, but a local metadata file could not be saved; retry: %w", err)
		}
	}
	changed, err := repo.UpdateMetadataIfUnchanged(id, download.Metadata, metadata)
	if err != nil || !changed {
		return result, fmt.Errorf("Eagle caption sync finished, but task metadata could not be saved; refresh the page and retry")
	}
	result.Message = fmt.Sprintf("Caption refreshed. Eagle: %d updated, %d already current.", result.Updated, result.Unchanged)
	if result.Skipped > 0 {
		result.Message += fmt.Sprintf(" %d skipped to preserve existing notes or changed items.", result.Skipped)
	}
	return result, nil
}

func withCaption(original, caption string) (string, error) {
	metadata := make(map[string]json.RawMessage)
	if strings.TrimSpace(original) != "" {
		if err := json.Unmarshal([]byte(original), &metadata); err != nil {
			return "", err
		}
	}
	if metadata == nil {
		metadata = make(map[string]json.RawMessage)
	}
	metadata["description"], _ = json.Marshal(caption)
	data, err := json.Marshal(metadata)
	return string(data), err
}

type captionSidecarPatch struct{ path, original, updated string }

// Only local download sidecars are touched, never Eagle's library files.
func (i *EagleImporter) captionSidecars(download *domain.Download, caption string) ([]captionSidecarPatch, error) {
	seen := make(map[string]bool)
	var patches []captionSidecarPatch
	for _, candidate := range i.fileManifest.fileCandidates(download) {
		paths := []string{candidate}
		if !filepath.IsAbs(candidate) {
			paths = []string{filepath.Join(i.completedDir, candidate)}
		}
		for _, path := range append([]string(nil), paths...) {
			paths = append(paths, filepath.Join(i.completedDir, i.config.ImportedSubdir, filepath.Base(path)))
		}
		for _, path := range paths {
			sidecar := strings.TrimSuffix(path, filepath.Ext(path)) + ".info.json"
			resolved, err := filepath.EvalSymlinks(sidecar)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("locate caption metadata: %w", err)
			}
			if seen[resolved] || !i.isCaptionSidecarAllowed(resolved) {
				continue
			}
			seen[resolved] = true
			data, err := os.ReadFile(resolved)
			if err != nil {
				return nil, err
			}
			updated, err := withCaption(string(data), caption)
			if err != nil {
				return nil, fmt.Errorf("parse caption metadata for %s: %w", filepath.Base(sidecar), err)
			}
			patches = append(patches, captionSidecarPatch{resolved, string(data), updated})
		}
	}
	return patches, nil
}

func (p captionSidecarPatch) apply() error {
	current, err := os.ReadFile(p.path)
	if err != nil {
		return err
	}
	if string(current) == p.updated {
		return nil
	}
	if string(current) != p.original {
		return fmt.Errorf("metadata changed for %s", filepath.Base(p.path))
	}
	temp, err := os.CreateTemp(filepath.Dir(p.path), ".caption-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.WriteString(p.updated + "\n"); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), p.path)
}

func (i *EagleImporter) isCaptionSidecarAllowed(path string) bool {
	for _, root := range []string{i.completedDir, i.incomingDir} {
		if root == "" {
			continue
		}
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(resolvedRoot, path)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
