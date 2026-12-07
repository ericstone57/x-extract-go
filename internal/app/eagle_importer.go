package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
	"github.com/yourusername/x-extract-go/internal/source"
)

// EagleStore is the persistence EagleImporter needs to read tasks and record
// their Eagle import and caption state.
type EagleStore interface {
	FindByID(id string) (*domain.Download, error)
	FindAll(filter domain.DownloadFilter) ([]*domain.Download, error)
	domain.EagleStateRepository
}

// EagleImporter imports newly completed downloads into Eagle when Eagle's local
// API is reachable. Imports are serialized because Eagle writes into one library.
type EagleImporter struct {
	repo         EagleStore
	config       *domain.EagleConfig
	completedDir string
	incomingDir  string
	logsDir      string
	fileManifest *FileManifestService
	api          *eagle.Client
	logger       *slog.Logger
	mu           sync.Mutex
}

// NewEagleImporter creates an Eagle importer for completed downloads. It
// records Eagle item IDs on the task through repo.
func NewEagleImporter(repo EagleStore, config *domain.EagleConfig, completedDir, incomingDir, logsDir string, logger *slog.Logger) *EagleImporter {
	api := eagle.NewClient(config.APIEndpoint, config.APIToken, &http.Client{Timeout: 30 * time.Second})
	manifest := NewFileManifestService(completedDir, incomingDir)
	manifest.ImportedSubdir = config.ImportedSubdir
	manifest.SetEagleClient(api)
	return &EagleImporter{
		repo:         repo,
		config:       config,
		completedDir: completedDir,
		incomingDir:  incomingDir,
		logsDir:      logsDir,
		fileManifest: manifest,
		api:          api,
		logger:       logger,
	}
}

// SetSharedClients swaps in the server's shared Eagle API client and file
// manifest service so connection pools and mounted-volume slots are shared.
func (i *EagleImporter) SetSharedClients(api *eagle.Client, manifest *FileManifestService) {
	if api != nil {
		i.api = api
	}
	if manifest != nil {
		i.fileManifest = manifest
	}
}

// Name implements sink.Sink.
func (i *EagleImporter) Name() string { return "eagle" }

// deliverTimeout bounds one automatic import. It counts from when the
// import starts, not from the wait for an import or backfill in progress.
const deliverTimeout = 10 * time.Minute

// Deliver implements sink.Sink by importing the task's files.
func (i *EagleImporter) Deliver(ctx context.Context, task *domain.Download) error {
	return i.importDownload(ctx, task, i.config.BatchSize, deliverTimeout)
}

// IsAvailable checks Eagle's local API before any import attempt.
func (i *EagleImporter) IsAvailable(ctx context.Context) error {
	_, err := i.api.AppInfo(ctx)
	return err
}

// ImportDownload imports the files belonging to one completed download,
// eagle.batch_size files per item/add call.
func (i *EagleImporter) ImportDownload(ctx context.Context, download *domain.Download) error {
	return i.importDownload(ctx, download, i.config.BatchSize, 0)
}

// importDownload imports under the importer lock; timeout, if set, bounds
// the import from when the lock is taken.
func (i *EagleImporter) importDownload(ctx context.Context, download *domain.Download, batchSize int, timeout time.Duration) (returnErr error) {
	if download == nil {
		return fmt.Errorf("download is nil")
	}
	if download.Status != domain.StatusCompleted {
		return fmt.Errorf("download %s is %s, not completed", download.ID, download.Status)
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if i.repo == nil {
		return fmt.Errorf("Eagle task persistence is unavailable")
	}
	latest, err := i.repo.FindByID(download.ID)
	if err != nil || latest == nil || latest.Status != domain.StatusCompleted {
		return fmt.Errorf("completed task no longer exists")
	}
	download = latest
	if download.Eagle != nil && len(download.Eagle.Items) > 0 {
		return fmt.Errorf("this task already has saved Eagle item IDs; check its Eagle link instead of importing duplicates")
	}
	download.Eagle = &domain.EagleTaskState{ImportStatus: domain.EagleImportImporting, CaptionStatus: domain.EagleCaptionUnknown, Items: []domain.EagleTaskItem{}}
	if err := i.saveEagleState(download); err != nil {
		return err
	}
	defer func() {
		if returnErr != nil {
			download.Eagle.ImportStatus = domain.EagleImportFailed
			for _, item := range download.Eagle.Items {
				if item.ImportStatus == domain.EagleImportImported {
					download.Eagle.ImportStatus = domain.EagleImportPartial
					break
				}
			}
			download.Eagle.ImportError = returnErr.Error()
		} else {
			download.Eagle.ImportStatus = domain.EagleImportImported
			download.Eagle.ImportError = ""
		}
		summarizeEagleCaptions(download.Eagle)
		if err := i.saveEagleState(download); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("save Eagle import state: %w", err))
		}
	}()

	runID := fmt.Sprintf("auto-%s-%s", download.ID, time.Now().Format("20060102-150405"))
	importLog, err := infrastructure.NewImportLogger(i.logsDir, runID, i.completedDir, false)
	if err != nil && i.logger != nil {
		i.logger.Warn("Failed to open Eagle import log", slog.String("download_id", download.ID), slog.Any("error", err))
	}
	if importLog != nil {
		defer importLog.Close(0, 0)
	}

	if err := i.IsAvailable(ctx); err != nil {
		if importLog != nil {
			importLog.Logf("Eagle unavailable, skipping %s: %v", download.ID, err)
		}
		return err
	}

	library, err := i.currentLibrary(ctx)
	if err != nil {
		return err
	}
	download.Eagle.Library = library
	if err := i.saveEagleState(download); err != nil {
		return err
	}

	files, err := i.fileManifest.Build(download)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no files found for download %s", download.ID)
	}

	items := make([]*domain.EagleItem, 0, len(files))
	for _, file := range files {
		if !source.IsMediaFile(file.Path) {
			continue
		}
		item := i.eagleItemForFile(download, file.Path)
		if item.Name == "" {
			item.Name = strings.TrimSuffix(filepath.Base(file.Path), filepath.Ext(file.Path))
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return fmt.Errorf("no media files found for download %s", download.ID)
	}

	if err := i.requireLibrary(ctx, library); err != nil {
		return err
	}
	ids, aligned, addErr := i.addInBatches(ctx, items, batchSize)
	if addErr != nil && importLog != nil {
		importLog.Logf("Import failed for %s after %d of %d files: %v", download.ID, aligned, len(items), addErr)
	}
	if len(ids) == 0 {
		return addErr
	}
	// Save returned IDs immediately, even when verification later fails.
	for index, id := range ids {
		link := domain.EagleTaskItem{ItemID: id, ImportStatus: domain.EagleImportPending, CaptionStatus: domain.EagleCaptionUnknown}
		if index < aligned {
			link.FilePath = items[index].Path
		}
		download.Eagle.Items = append(download.Eagle.Items, link)
	}
	if err := i.saveEagleState(download); err != nil {
		return err
	}
	if err := i.requireLibrary(ctx, library); err != nil {
		return err
	}

	importedDir := i.importedDirForMove()
	// Check and move the files Eagle accepted, even if a later batch failed.
	imported, failed, verifyErr := i.verifyAndMoveBatch(ctx, items[:aligned], ids[:aligned], importedDir, importLog, func(index int, item *domain.EagleItem, detail eagle.Item) error {
		link := &download.Eagle.Items[index]
		now := time.Now()
		link.ImportStatus = domain.EagleImportImported
		link.ImportedAt = &now
		switch {
		case detail.Annotation == "":
			link.CaptionStatus = domain.EagleCaptionMissing
		case detail.Annotation == item.Annotation:
			link.CaptionStatus = domain.EagleCaptionSynced
			link.CaptionHash = captionHash(item.Annotation)
			link.CaptionSyncedAt = &now
		default:
			link.CaptionStatus = domain.EagleCaptionUnknown
		}
		return i.saveEagleState(download)
	})
	if verifyErr != nil {
		return verifyErr
	}
	if err := i.requireLibrary(ctx, library); err != nil {
		return err
	}

	if importLog != nil {
		_ = importLog.Close(imported, failed)
	}
	if addErr != nil {
		return fmt.Errorf("Eagle took %d of %d files before an error: %w", aligned, len(items), addErr)
	}
	if failed > 0 {
		return fmt.Errorf("eagle import completed with %d imported, %d failed", imported, failed)
	}
	if i.logger != nil {
		i.logger.Info("Eagle auto-import completed", slog.String("download_id", download.ID), slog.Int("imported", imported))
	}
	return nil
}

func (i *EagleImporter) eagleItemForFile(download *domain.Download, filePath string) *domain.EagleItem {
	metadata := i.metadataForFile(download, filePath)
	item := metadata.ToEagleItem(filePath)
	if item.Website == "" {
		// Without a link Eagle could not be searched for the item later.
		item.Website = download.URL
	}
	return item
}

func (i *EagleImporter) metadataForFile(download *domain.Download, filePath string) domain.MediaMetadata {
	if data, err := os.ReadFile(source.SidecarPath(filePath)); err == nil {
		var metadata domain.MediaMetadata
		if err := json.Unmarshal(data, &metadata); err == nil {
			return metadata
		}
	}
	if strings.TrimSpace(download.Metadata) != "" {
		var metadata domain.MediaMetadata
		if err := json.Unmarshal([]byte(download.Metadata), &metadata); err == nil {
			return metadata
		}
	}
	return domain.MediaMetadata{
		Title:      strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath)),
		WebpageURL: download.URL,
		URL:        download.URL,
	}
}

// addInBatches sends items to Eagle size at a time (Eagle imports a batch in
// parallel; small batches keep a library on a NAS responsive). It stops at
// the first failed batch and returns the IDs Eagle gave so far; the first
// aligned of them belong to items[:aligned] in order. IDs of a batch whose
// count does not match are kept but belong to no particular file.
func (i *EagleImporter) addInBatches(ctx context.Context, items []*domain.EagleItem, size int) (ids []string, aligned int, err error) {
	if size <= 0 {
		size = len(items)
	}
	for start := 0; start < len(items); start += size {
		end := min(start+size, len(items))
		got, err := i.addItems(ctx, items[start:end])
		if err != nil {
			return ids, aligned, err
		}
		ids = append(ids, got...)
		if len(got) != end-start {
			return ids, aligned, fmt.Errorf("eagle returned %d IDs for %d items; recorded the IDs without guessing file associations", len(got), end-start)
		}
		aligned = end
	}
	return ids, aligned, nil
}

// addItems submits one item/add batch and returns the created IDs in request
// order. Retryable failures (see eagle.IsRetryable) are retried with quadratic
// backoff; an error reported by Eagle is returned as is.
func (i *EagleImporter) addItems(ctx context.Context, items []*domain.EagleItem) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	maxRetries := i.config.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	entries := make([]eagle.NewItem, len(items))
	for index, item := range items {
		entries[index] = eagle.NewItemFromPath(item, i.config.FolderID)
	}

	// Eagle imports a batch in parallel; give big batches time (2s per item,
	// at least 30s), as the old CLI importer did.
	api := i.api
	if timeout := time.Duration(len(entries)) * 2 * time.Second; timeout > 30*time.Second {
		api = eagle.NewClient(i.config.APIEndpoint, i.config.APIToken, &http.Client{Timeout: timeout})
	}
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		ids, err := api.AddItems(ctx, entries)
		if err == nil {
			return ids, nil
		}
		// A timeout may come after Eagle accepted the batch; sending it again
		// could add every file twice. Only failures before acceptance retry.
		if isTimeout(err) || !eagle.IsRetryable(err) {
			return nil, err
		}
		lastErr = fmt.Errorf("attempt %d: %w", attempt, err)
		select {
		case <-time.After(time.Duration(attempt*attempt) * time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("failed after %d attempts: %w", maxRetries, lastErr)
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) ||
		strings.Contains(err.Error(), "Client.Timeout") || strings.Contains(err.Error(), "deadline exceeded")
}

func (i *EagleImporter) verifyImport(ctx context.Context, itemID string, filePath string, importLog *infrastructure.ImportLogger) (eagle.Item, bool) {
	timeout := 30 * time.Second
	if info, err := os.Stat(filePath); err == nil {
		sizeMB := info.Size() / (1024 * 1024)
		if sizeTimeout := time.Duration(sizeMB/100*60) * time.Second; sizeTimeout > timeout {
			timeout = sizeTimeout
		}
	}

	// Poll gently: Eagle's API has stopped answering after bursts of rapid calls.
	deadline := time.Now().Add(timeout)
	interval := time.Second
	for {
		if item, err := i.api.GetItem(ctx, itemID); err == nil && !item.IsDeleted {
			return item, true
		}

		if time.Now().Add(interval).After(deadline) {
			return eagle.Item{}, false
		}
		if importLog != nil {
			importLog.Logf("Waiting for Eagle item %s", itemID)
		}
		select {
		case <-time.After(interval):
		case <-ctx.Done():
			return eagle.Item{}, false
		}
		if interval < 3*time.Second {
			interval += time.Second
		}
	}
}

// verifyAndMoveBatch confirms each added item exists in Eagle, invokes onVerified
// (when non-nil) to persist task state, logs the outcome, and moves the source
// media and sidecars into importedDir when move_on_success is enabled.
func (i *EagleImporter) verifyAndMoveBatch(
	ctx context.Context,
	items []*domain.EagleItem,
	ids []string,
	importedDir string,
	importLog *infrastructure.ImportLogger,
	onVerified func(index int, item *domain.EagleItem, detail eagle.Item) error,
) (imported, failed int, err error) {
	for index, item := range items {
		detail, ok := i.verifyImport(ctx, ids[index], item.Path, importLog)
		if !ok {
			failed++
			if importLog != nil {
				importLog.Logf("Verify failed for %s as %s", filepath.Base(item.Path), ids[index])
			}
			continue
		}
		if onVerified != nil {
			if err := onVerified(index, item, detail); err != nil {
				return imported, failed, err
			}
		}
		imported++
		if importLog != nil {
			importLog.Logf("Imported %s as %s", filepath.Base(item.Path), ids[index])
		}
		if importedDir != "" {
			moveImportedFileSet(item.Path, importedDir, importLog)
		}
	}
	return imported, failed, nil
}

func moveImportedFileSet(mediaPath, importedDir string, importLog *infrastructure.ImportLogger) {
	baseName := strings.TrimSuffix(filepath.Base(mediaPath), filepath.Ext(mediaPath))
	dir := filepath.Dir(mediaPath)
	associatedFiles := []string{
		mediaPath,
		filepath.Join(dir, baseName+".info.json"),
		filepath.Join(dir, baseName+".eagle.json"),
	}
	for _, src := range associatedFiles {
		if _, err := os.Stat(src); err != nil {
			continue
		}
		dst := filepath.Join(importedDir, filepath.Base(src))
		if err := source.MoveFile(src, dst); err != nil && importLog != nil {
			importLog.Logf("Warning: failed to move %s: %v", filepath.Base(src), err)
		}
	}
}
