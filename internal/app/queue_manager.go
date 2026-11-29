package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/internal/source"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

const fileExistCheckTimeout = 2 * time.Second

// IsDockerMode returns true if running in Docker mode
func IsDockerMode() bool {
	return os.Getenv("DOCKER_MODE") == "1"
}

// QueueManager manages the download queue
type QueueManager struct {
	repo                  domain.DownloadRepository
	downloadMgr           *DownloadManager
	sources               *source.Registry
	config                *domain.QueueConfig
	multiLogger           *logger.MultiLogger
	completedDir          string // Path to completed downloads directory for file-based dedup
	skipCompletedDirDedup bool
	// ImportedSubdir is eagle.imported_subdir, where imported files move.
	ImportedSubdir string
	mu             sync.RWMutex
	running        bool
	stopChan       chan struct{}
	exitChan       chan struct{} // Signals when auto-exit is triggered
	workerWg       sync.WaitGroup
	events         *events.Bus
	addMu          sync.Mutex // Serializes Submit calls for atomic duplicate check+create
}

// SetSkipCompletedDirDedup disables fallback file scanning for large completed directories.
func (qm *QueueManager) SetSkipCompletedDirDedup(skip bool) {
	qm.skipCompletedDirDedup = skip
}

// NewQueueManager creates a new queue manager
func NewQueueManager(
	repo domain.DownloadRepository,
	downloadMgr *DownloadManager,
	sources *source.Registry,
	config *domain.QueueConfig,
	multiLogger *logger.MultiLogger,
	completedDir string,
	bus *events.Bus,
) *QueueManager {
	return &QueueManager{
		events:       bus,
		repo:         repo,
		downloadMgr:  downloadMgr,
		sources:      sources,
		config:       config,
		multiLogger:  multiLogger,
		completedDir: completedDir,
		stopChan:     make(chan struct{}),
		exitChan:     make(chan struct{}),
	}
}

// WaitForExit returns a channel that is closed when auto-exit is triggered
func (qm *QueueManager) WaitForExit() <-chan struct{} {
	return qm.exitChan
}

// Start starts the queue processor
func (qm *QueueManager) Start(ctx context.Context) error {
	qm.mu.Lock()
	if qm.running {
		qm.mu.Unlock()
		return fmt.Errorf("queue manager already running")
	}
	qm.running = true
	qm.mu.Unlock()

	// Reset any downloads that were stuck in processing state (server was killed)
	if err := qm.resetOrphanedProcessing(); err != nil {
		if qm.multiLogger != nil {
			qm.multiLogger.LogAppError("Failed to reset orphaned processing downloads", slog.Any("error", err))
		}
	}

	if qm.multiLogger != nil {
		qm.multiLogger.LogQueueEvent("queue_started")
	}

	// One loop per platform: tasks of a platform run one at a time, while
	// different platforms run in parallel.
	wake := make(map[domain.Platform]chan struct{})
	for _, platform := range qm.sources.Platforms() {
		wake[platform] = make(chan struct{}, 1)
		qm.workerWg.Add(1)
		go qm.runPlatform(ctx, platform, wake[platform])
	}
	if qm.events != nil {
		qm.workerWg.Add(1)
		go qm.wakeOnQueued(ctx, wake)
	}
	qm.workerWg.Add(1)
	go qm.watchEmpty(ctx)
	return nil
}

// resetOrphanedProcessing resets downloads that are stuck in processing state
func (qm *QueueManager) resetOrphanedProcessing() error {
	count, err := qm.repo.ResetOrphanedProcessing()
	if err != nil {
		return err
	}
	if count > 0 {
		if qm.multiLogger != nil {
			qm.multiLogger.LogQueueEvent("orphaned_processing_reset",
				slog.Int64("count", count))
		}
	}
	return nil
}

// Stop stops the queue processor
func (qm *QueueManager) Stop() error {
	qm.mu.Lock()
	if !qm.running {
		qm.mu.Unlock()
		return fmt.Errorf("queue manager not running")
	}
	qm.running = false
	qm.mu.Unlock()

	if qm.multiLogger != nil {
		qm.multiLogger.LogQueueEvent("queue_stopped")
	}
	close(qm.stopChan)
	qm.workerWg.Wait()

	return nil
}

// IsRunning returns whether the queue manager is running
func (qm *QueueManager) IsRunning() bool {
	qm.mu.RLock()
	defer qm.mu.RUnlock()
	return qm.running
}

// ErrInvalidLink marks submissions rejected because of the link itself
// (unsupported site, wrong kind of page, unknown platform or mode).
var ErrInvalidLink = errors.New("invalid link")

// SubmitRequest is a link to download, from any entry point.
type SubmitRequest struct {
	URL      string
	Platform domain.Platform     // optional; chosen from the URL when empty
	Mode     domain.DownloadMode // optional; Telegram album handling
	Filters  string              // optional gallery-dl options, "key=value|key=value"
}

// Submit queues a link. Every entry point (API, CLI, Telegram bot, Apple
// Shortcuts) comes through here, so routing and duplicate checks are the
// same everywhere. A link already queued, or already downloaded with its
// files still present, returns the existing task.
func (qm *QueueManager) Submit(req SubmitRequest) (*domain.Download, error) {
	url := strings.TrimSpace(req.URL)
	src, err := qm.sources.Route(url, req.Platform)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLink, err)
	}
	platform := src.Platform()
	mode := req.Mode
	if mode == "" {
		mode = domain.ModeDefault
	}
	if !domain.ValidateMode(mode) {
		return nil, fmt.Errorf("%w: invalid mode: %s", ErrInvalidLink, mode)
	}
	filters := req.Filters

	// Serialize duplicate check + create to prevent TOCTOU race condition
	// where concurrent AddDownload calls for the same URL both pass the check
	qm.addMu.Lock()
	defer qm.addMu.Unlock()

	// Check for existing download with the same URL that is still active
	// (queued, processing)
	// Note: We do NOT include StatusCompleted here because:
	// 1. If the file exists, user can re-request it via retry
	// 2. If the file is missing, we should allow re-downloading
	activeStatuses := []domain.DownloadStatus{
		domain.StatusQueued,
		domain.StatusProcessing,
	}
	existing, err := qm.repo.FindByURL(url, activeStatuses)
	if err != nil {
		return nil, fmt.Errorf("failed to check for existing download: %w", err)
	}
	if existing != nil {
		if qm.multiLogger != nil {
			qm.multiLogger.LogQueueEvent("download_duplicate_skipped",
				slog.String("existing_id", existing.ID),
				slog.String("url", url),
				slog.String("status", string(existing.Status)))
		}
		return existing, nil
	}

	// Also check for completed downloads - if file exists, return existing
	// If file is missing, allow re-downloading
	completed, err := qm.repo.FindByURL(url, []domain.DownloadStatus{domain.StatusCompleted})
	if err != nil {
		return nil, fmt.Errorf("failed to check for completed download: %w", err)
	}
	if completed != nil {
		// Still have it: in Eagle, or the file is on disk (in completed/ or
		// moved to the imported subfolder after an Eagle import).
		if completed.Eagle != nil && len(completed.Eagle.Items) > 0 {
			qm.logQueue("download_already_in_eagle", slog.String("existing_id", completed.ID), slog.String("url", url))
			return completed, nil
		}
		if completed.FilePath != "" {
			exists, timedOut := fileExistsWithin(completed.FilePath, fileExistCheckTimeout)
			if !exists && !timedOut {
				exists, timedOut = fileExistsWithin(qm.importedCopy(completed.FilePath), fileExistCheckTimeout)
			}
			if timedOut && qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("download_file_exists_check_timeout",
					slog.String("download_id", completed.ID),
					slog.String("url", url),
					slog.String("file_path", completed.FilePath))
			}
			if exists {
				// File exists, return existing completed download
				if qm.multiLogger != nil {
					qm.multiLogger.LogQueueEvent("download_already_completed",
						slog.String("existing_id", completed.ID),
						slog.String("url", url),
						slog.String("file_path", completed.FilePath))
				}
				return completed, nil
			}
		}
		// File doesn't exist, proceed with new download
		if qm.multiLogger != nil {
			qm.multiLogger.LogQueueEvent("download_file_missing",
				slog.String("download_id", completed.ID),
				slog.String("url", url),
				slog.String("file_path", completed.FilePath))
		}
	}

	// Scan completed directory for files matching this URL's content ID
	// This catches cases where DB record is missing/incomplete but files exist on disk
	if !qm.skipCompletedDirDedup {
		if foundFile := qm.findCompletedFile(src, url); foundFile != "" {
			if qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("download_found_in_completed_dir",
					slog.String("url", url),
					slog.String("found_file", foundFile))
			}
			// Create a completed download record so future checks can use the DB
			download := domain.NewDownload(url, platform, mode)
			download.MarkCompleted(foundFile)
			if err := qm.repo.Create(download); err != nil {
				return nil, fmt.Errorf("failed to create completed download record: %w", err)
			}
			return download, nil
		}
	}

	// Create download
	download := domain.NewDownload(url, platform, mode)

	// Encode gallery-dl filters into Metadata for use by GalleryDownloader
	if filters != "" {
		meta := map[string]interface{}{domain.MetadataKeyGalleryFilters: filters}
		data, _ := json.Marshal(meta)
		download.Metadata = string(data)
	}

	// Save to repository
	if err := qm.repo.Create(download); err != nil {
		return nil, fmt.Errorf("failed to create download: %w", err)
	}

	// Log queue event
	if qm.multiLogger != nil {
		qm.multiLogger.LogQueueEvent("download_added",
			slog.String("id", download.ID),
			slog.String("url", url),
			slog.String("platform", string(platform)),
			slog.String("mode", string(mode)))
	}

	return download, nil
}

// importedCopy is where an Eagle import moves a completed file.
func (qm *QueueManager) importedCopy(path string) string {
	subdir := qm.ImportedSubdir
	if subdir == "" {
		subdir = domain.DefaultImportedSubdir
	}
	return filepath.Join(filepath.Dir(path), subdir, filepath.Base(path))
}

// GetDownload retrieves a download by ID
func (qm *QueueManager) GetDownload(id string) (*domain.Download, error) {
	return qm.repo.FindByID(id)
}

// ListDownloads lists all downloads with optional filters
func (qm *QueueManager) ListDownloads(filters map[string]interface{}) ([]*domain.Download, error) {
	return qm.repo.FindAll(filters)
}

// GetStats returns queue statistics
func (qm *QueueManager) GetStats() (*domain.DownloadStats, error) {
	return qm.repo.GetStats()
}

// DeleteDownload deletes a download by ID
func (qm *QueueManager) DeleteDownload(id string) error {
	// Check if download exists
	download, err := qm.repo.FindByID(id)
	if err != nil {
		return fmt.Errorf("download not found: %w", err)
	}

	// Don't allow deletion of processing downloads
	if download.Status == domain.StatusProcessing {
		return fmt.Errorf("cannot delete download in processing state")
	}

	if err := qm.repo.Delete(id); err != nil {
		return fmt.Errorf("failed to delete download: %w", err)
	}

	qm.multiLogger.LogQueueEvent("download_deleted", slog.String("id", id))
	return nil
}

// shouldAutoExit returns true when the queue has been empty long enough to trigger auto-exit.
func (qm *QueueManager) shouldAutoExit(emptyStartTime time.Time) bool {
	return !IsDockerMode() &&
		qm.config.AutoExitOnEmpty &&
		!emptyStartTime.IsZero() &&
		time.Since(emptyStartTime) > qm.config.EmptyWaitTime
}

func fileExistsWithin(path string, timeout time.Duration) (bool, bool) {
	if timeout <= 0 {
		_, err := os.Stat(path)
		return err == nil, false
	}

	result := make(chan bool, 1)
	go func() {
		_, err := os.Stat(path)
		result <- err == nil
	}()

	select {
	case exists := <-result:
		return exists, false
	case <-time.After(timeout):
		return false, true
	}
}

// findCompletedFile looks in the completed folder for a file the source
// already produced for this URL. It catches links whose task record is gone
// but whose files are still on disk.
func (qm *QueueManager) findCompletedFile(src source.Source, url string) string {
	matcher, ok := src.(source.CompletedMatcher)
	if !ok || qm.completedDir == "" {
		return ""
	}
	match := matcher.CompletedMatcher(url)
	if match == nil {
		return ""
	}
	entries, err := os.ReadDir(qm.completedDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if name := entry.Name(); !entry.IsDir() && source.IsMediaFile(name) && match(name) {
			return filepath.Join(qm.completedDir, name)
		}
	}
	return ""
}

// Platforms lists the platforms tasks can be submitted to.
func (qm *QueueManager) Platforms() []domain.Platform { return qm.sources.Platforms() }

// Catalog exposes the persisted history capability without changing legacy queue clients.
func (qm *QueueManager) Catalog() domain.CatalogRepository {
	repo, _ := qm.repo.(domain.CatalogRepository)
	return repo
}
