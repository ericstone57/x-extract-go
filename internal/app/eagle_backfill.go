package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

// PendingEagleImport is a completed task that has never been imported.
type PendingEagleImport struct {
	ID    string   `json:"id"`
	URL   string   `json:"url"`
	Files []string `json:"files"`
}

// EagleBackfillResult reports an ImportPending run.
type EagleBackfillResult struct {
	DryRun   bool                 `json:"dry_run"`
	Pending  []PendingEagleImport `json:"pending"`
	Imported int                  `json:"imported"`
	Failed   int                  `json:"failed"`
	Errors   []string             `json:"errors,omitempty"`
}

// PendingImports lists completed tasks to import: Eagle has no record of
// the task (or its only attempt failed before Eagle returned any item), and
// every media file is still at the top of the completed folder. Files in
// the imported subfolder were imported before, possibly by the old CLI
// importer that kept no record, so they are never sent again.
func (i *EagleImporter) PendingImports() ([]PendingEagleImport, error) {
	tasks, err := i.repo.FindAll(map[string]interface{}{"status": domain.StatusCompleted})
	if err != nil {
		return nil, fmt.Errorf("list completed tasks: %w", err)
	}
	pending := []PendingEagleImport{}
	for _, task := range tasks {
		if state := task.Eagle; state != nil && (len(state.Items) > 0 || state.ImportStatus != "failed") {
			continue
		}
		if files := i.filesInCompletedDir(task); len(files) > 0 {
			pending = append(pending, PendingEagleImport{ID: task.ID, URL: task.URL, Files: files})
		}
	}
	return pending, nil
}

// filesInCompletedDir returns the task's media files, or nil unless all of
// them exist directly in the completed folder.
func (i *EagleImporter) filesInCompletedDir(task *domain.Download) []string {
	seen := map[string]bool{}
	var files []string
	for _, path := range i.fileManifest.fileCandidates(task) {
		if seen[path] || !source.IsMediaFile(path) {
			continue
		}
		seen[path] = true
		if filepath.Dir(path) != filepath.Clean(i.completedDir) || !source.FileExists(path) {
			return nil
		}
		files = append(files, path)
	}
	return files
}

// ImportPending imports every task PendingImports lists, one at a time. A
// dry run only lists them.
func (i *EagleImporter) ImportPending(ctx context.Context, dryRun bool) (*EagleBackfillResult, error) {
	pending, err := i.PendingImports()
	if err != nil {
		return nil, err
	}
	result := &EagleBackfillResult{DryRun: dryRun, Pending: pending}
	if dryRun || len(pending) == 0 {
		return result, nil
	}
	if err := i.IsAvailable(ctx); err != nil {
		return nil, fmt.Errorf("open Eagle and try again: %w", err)
	}
	for _, p := range pending {
		task, err := i.repo.FindByID(p.ID)
		if err == nil {
			err = i.ImportDownload(ctx, task)
		}
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", p.ID, err))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		result.Imported++
	}
	return result, nil
}

// ImportPendingToEagle runs the Eagle backfill (see EagleImporter.ImportPending).
func (dm *DownloadManager) ImportPendingToEagle(ctx context.Context, dryRun bool) (*EagleBackfillResult, error) {
	if dm.eagleImporter == nil {
		return nil, fmt.Errorf("Eagle is not configured")
	}
	return dm.eagleImporter.ImportPending(ctx, dryRun)
}
