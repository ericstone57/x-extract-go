package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/yourusername/x-extract-go/internal/domain"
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
	mu                    sync.RWMutex
	running               bool
	stopChan              chan struct{}
	exitChan              chan struct{} // Signals when auto-exit is triggered
	workerWg              sync.WaitGroup
	processingURLs        sync.Map   // In-memory guard: URL -> bool, prevents double-dispatch
	addMu                 sync.Mutex // Serializes Submit calls for atomic duplicate check+create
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
) *QueueManager {
	return &QueueManager{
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
			qm.multiLogger.LogAppError("Failed to reset orphaned processing downloads", zap.Error(err))
		}
	}

	if qm.multiLogger != nil {
		qm.multiLogger.LogQueueEvent("queue_started")
	}

	qm.workerWg.Add(1)
	go qm.processQueue(ctx)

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
				zap.Int64("count", count))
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
				zap.String("existing_id", existing.ID),
				zap.String("url", url),
				zap.String("status", string(existing.Status)))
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
		// Check if file exists on disk
		if completed.FilePath != "" {
			exists, timedOut := fileExistsWithin(completed.FilePath, fileExistCheckTimeout)
			if timedOut && qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("download_file_exists_check_timeout",
					zap.String("download_id", completed.ID),
					zap.String("url", url),
					zap.String("file_path", completed.FilePath))
			}
			if exists {
				// File exists, return existing completed download
				if qm.multiLogger != nil {
					qm.multiLogger.LogQueueEvent("download_already_completed",
						zap.String("existing_id", completed.ID),
						zap.String("url", url),
						zap.String("file_path", completed.FilePath))
				}
				return completed, nil
			}
		}
		// File doesn't exist, proceed with new download
		if qm.multiLogger != nil {
			qm.multiLogger.LogQueueEvent("download_file_missing",
				zap.String("download_id", completed.ID),
				zap.String("url", url),
				zap.String("file_path", completed.FilePath))
		}
	}

	// Scan completed directory for files matching this URL's content ID
	// This catches cases where DB record is missing/incomplete but files exist on disk
	if !qm.skipCompletedDirDedup {
		if foundFile := qm.findCompletedFile(src, url); foundFile != "" {
			if qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("download_found_in_completed_dir",
					zap.String("url", url),
					zap.String("found_file", foundFile))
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
			zap.String("id", download.ID),
			zap.String("url", url),
			zap.String("platform", string(platform)),
			zap.String("mode", string(mode)))
	}

	return download, nil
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

	qm.multiLogger.LogQueueEvent("download_deleted", zap.String("id", id))
	return nil
}

// shouldAutoExit returns true when the queue has been empty long enough to trigger auto-exit.
func (qm *QueueManager) shouldAutoExit(emptyStartTime time.Time) bool {
	return !IsDockerMode() &&
		qm.config.AutoExitOnEmpty &&
		!emptyStartTime.IsZero() &&
		time.Since(emptyStartTime) > qm.config.EmptyWaitTime
}

// processQueue processes the download queue
func (qm *QueueManager) processQueue(ctx context.Context) {
	defer qm.workerWg.Done()

	ticker := time.NewTicker(qm.config.CheckInterval)
	defer ticker.Stop()

	emptyStartTime := time.Time{}

	for {
		select {
		case <-ctx.Done():
			if qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("queue_processor_stopped",
					zap.String("reason", "context_cancelled"))
			}
			return
		case <-qm.stopChan:
			if qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("queue_processor_stopped",
					zap.String("reason", "stop_signal"))
			}
			return
		case <-ticker.C:
			// Get pending downloads
			pending, err := qm.repo.FindPending()
			if err != nil {
				if qm.multiLogger != nil {
					qm.multiLogger.LogAppError("Failed to fetch pending downloads", zap.Error(err))
				}
				continue
			}

			// Check if there are any active downloads (pending + processing)
			// This is important for parallel downloads - we need to wait for all to complete
			activeCount, err := qm.repo.CountActive()
			if err != nil {
				if qm.multiLogger != nil {
					qm.multiLogger.LogAppError("Failed to count active downloads", zap.Error(err))
				}
				continue
			}

			// Diagnostic: log queue state each tick when there's activity
			if qm.multiLogger != nil && (len(pending) > 0 || activeCount > 0) {
				qm.multiLogger.LogQueueEvent("queue_tick",
					zap.Int("pending_count", len(pending)),
					zap.Int64("active_count", activeCount))
			}

			if len(pending) == 0 && activeCount == 0 {
				// Queue is truly empty (no pending and no processing)
				if emptyStartTime.IsZero() {
					emptyStartTime = time.Now()
					if qm.multiLogger != nil {
						qm.multiLogger.LogQueueEvent("queue_empty")
					}
				} else if qm.shouldAutoExit(emptyStartTime) {
					if qm.multiLogger != nil {
						qm.multiLogger.LogQueueEvent("queue_auto_exit",
							zap.String("reason", "empty_timeout"),
							zap.Duration("wait_time", qm.config.EmptyWaitTime))
					}
					close(qm.exitChan)
					return
				}
				continue
			}

			// Reset empty timer if there are active downloads
			emptyStartTime = time.Time{}

			// Process downloads in parallel using goroutines
			for _, download := range pending {
				// Check if file already exists (might have been completed but status wasn't updated)
				if qm.skipIfFileExists(download) {
					continue
				}

				// Capture the download variable for the goroutine
				dl := download

				// In-memory dedup guard: skip if this URL is already being processed
				// This is a belt-and-suspenders check on top of the DB status update
				if _, alreadyProcessing := qm.processingURLs.LoadOrStore(dl.URL, true); alreadyProcessing {
					if qm.multiLogger != nil {
						qm.multiLogger.LogQueueEvent("download_dedup_skipped",
							zap.String("id", dl.ID),
							zap.String("url", dl.URL),
							zap.String("reason", "url_already_processing_in_memory"))
					}
					continue
				}

				// Log dispatch (download stays "queued" until it acquires the semaphore
				// inside ProcessDownload and is actually started)
				if qm.multiLogger != nil {
					qm.multiLogger.LogQueueEvent("download_dispatched",
						zap.String("id", dl.ID),
						zap.String("url", dl.URL),
						zap.String("platform", string(dl.Platform)))
				}

				// Spawn a goroutine for each download.
				// The processingURLs sync.Map above prevents re-dispatch on the next tick.
				// The semaphore in DownloadManager serializes downloads within the same platform.
				qm.workerWg.Add(1)
				go func(download *domain.Download) {
					defer qm.workerWg.Done()
					defer qm.processingURLs.Delete(download.URL) // Release in-memory guard when done

					if err := qm.downloadMgr.ProcessDownload(ctx, download); err != nil {
						// Log download failure
						if qm.multiLogger != nil {
							qm.multiLogger.LogQueueEvent("download_failed",
								zap.String("id", download.ID),
								zap.Error(err))
							qm.multiLogger.LogAppError("Failed to process download",
								zap.String("id", download.ID),
								zap.Error(err))
						}
					} else {
						// Log download completion
						if qm.multiLogger != nil {
							qm.multiLogger.LogQueueEvent("download_completed",
								zap.String("id", download.ID),
								zap.String("status", string(download.Status)),
								zap.String("file_path", download.FilePath))
						}
					}
				}(dl)
			}
		}
	}
}

// skipIfFileExists checks if a download's file already exists and marks it as completed
// Returns true if the download was skipped
func (qm *QueueManager) skipIfFileExists(download *domain.Download) bool {
	// Check if we have a file path and it exists
	if download.FilePath != "" {
		exists, timedOut := fileExistsWithin(download.FilePath, fileExistCheckTimeout)
		if timedOut && qm.multiLogger != nil {
			qm.multiLogger.LogQueueEvent("queued_file_exists_check_timeout",
				zap.String("id", download.ID),
				zap.String("file_path", download.FilePath))
		}
		if exists {
			// File exists, mark as completed
			download.MarkCompleted(download.FilePath)
			if err := qm.repo.Update(download); err != nil {
				if qm.multiLogger != nil {
					qm.multiLogger.LogAppError("Failed to update download status",
						zap.String("id", download.ID),
						zap.Error(err))
				}
			}
			if qm.multiLogger != nil {
				qm.multiLogger.LogQueueEvent("download_skipped_file_exists",
					zap.String("id", download.ID),
					zap.String("file_path", download.FilePath))
			}
			return true
		}
	}
	return false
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
