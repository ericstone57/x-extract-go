package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/sink"
	"github.com/yourusername/x-extract-go/internal/source"
)

// DownloadManager manages download operations
type DownloadManager struct {
	repo          domain.DownloadRepository
	sources       *source.Registry
	config        *domain.DownloadConfig
	logger        *slog.Logger
	sinks         []sink.Sink
	eagleImporter *EagleImporter
	platformLocks map[domain.Platform]*sync.Mutex // held while a task of the platform runs
	activeCancels sync.Map                        // downloadID -> context.CancelFunc for running downloads
	sinkWg        sync.WaitGroup
	activeSinks   atomic.Int32
}

// NewDownloadManager creates a new download manager
func NewDownloadManager(
	repo domain.DownloadRepository,
	sources *source.Registry,
	config *domain.DownloadConfig,
	logger *slog.Logger,
) *DownloadManager {
	platformLocks := make(map[domain.Platform]*sync.Mutex)
	for _, platform := range sources.Platforms() {
		platformLocks[platform] = &sync.Mutex{}
	}

	return &DownloadManager{
		repo:          repo,
		sources:       sources,
		config:        config,
		logger:        logger,
		platformLocks: platformLocks,
	}
}

// AddSink delivers every completed task to s as well.
func (dm *DownloadManager) AddSink(s sink.Sink) {
	dm.sinks = append(dm.sinks, s)
}

// SetEagleImporter enables the manual Eagle actions (caption refresh and
// item linking). Automatic import is a sink, added with AddSink.
func (dm *DownloadManager) SetEagleImporter(importer *EagleImporter) {
	dm.eagleImporter = importer
}

// TryLockPlatform takes a platform's slot if no task of that platform is
// running, for work that shares the platform's tool session (tdl's storage
// is exclusive). It returns the unlock function, or false if busy.
func (dm *DownloadManager) TryLockPlatform(platform domain.Platform) (func(), bool) {
	mu := dm.platformLocks[platform]
	if mu == nil || !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

// platformLock is held by the runner while it claims and runs a task of
// the platform, so each platform runs one task at a time while different
// platforms run in parallel.
func (dm *DownloadManager) platformLock(platform domain.Platform) *sync.Mutex {
	return dm.platformLocks[platform]
}

// Run downloads a task the runner has claimed, with retries, then delivers
// it to the sinks. Every write is conditional on the claim, so a task that
// is cancelled, retried or deleted meanwhile keeps the state the user gave
// it and the run stops.
func (dm *DownloadManager) Run(ctx context.Context, download *domain.Download) error {
	dlCtx, dlCancel := context.WithCancel(ctx)
	dm.activeCancels.Store(download.ID, dlCancel)
	defer func() {
		dlCancel()
		dm.activeCancels.Delete(download.ID)
	}()
	// save reports whether the run still owns the task.
	save := func() bool {
		err := dm.repo.SaveClaimed(download)
		if errors.Is(err, domain.ErrNotClaimed) {
			dm.logger.Info("Task changed while running, stopping", slog.String("id", download.ID))
			dlCancel()
			return false
		}
		if err != nil {
			dm.logger.Error("Failed to save task", slog.String("id", download.ID), slog.Any("error", err))
		}
		return true
	}
	// requeueOnShutdown puts a task stopped by shutdown (not by the user,
	// whose cancel already changed it) back in the queue, so it shows as
	// queued and the next start runs it again.
	requeueOnShutdown := func() {
		if ctx.Err() == nil {
			return
		}
		download.Status = domain.StatusQueued
		download.StartedAt = nil
		download.ErrorMessage = ""
		download.FilePath = "" // from the interrupted attempt
		if err := dm.repo.SaveClaimed(download); err == nil {
			dm.logger.Info("Download requeued for the next start", slog.String("id", download.ID))
		}
	}

	dm.logger.Info("Processing download",
		slog.String("id", download.ID),
		slog.String("url", download.URL),
		slog.String("platform", string(download.Platform)))

	src := dm.sources.Get(download.Platform)
	if src == nil {
		err := fmt.Errorf("no downloader for platform: %s", download.Platform)
		download.MarkFailed(err)
		save()
		return err
	}

	var lastErr error
	for attempt := 0; attempt <= dm.config.MaxRetries; attempt++ {
		if attempt > 0 {
			dm.logger.Info("Retrying download",
				slog.String("id", download.ID),
				slog.Int("attempt", attempt),
				slog.Int("max_retries", dm.config.MaxRetries))
			select {
			case <-time.After(dm.config.RetryDelay):
			case <-dlCtx.Done():
				requeueOnShutdown()
				return nil
			}
			download.IncrementRetry()
			if !save() {
				return nil
			}
		}

		// dlCtx cancellation kills the subprocess immediately.
		outcome, err := source.Run(dlCtx, src, download, source.Dirs{
			Incoming:  dm.config.IncomingDir(),
			Completed: dm.config.CompletedDir(),
			Logs:      dm.config.LogsDir(),
			Tools:     dm.config.BinDirectory(),
		})
		if outcome != nil { // also set for partial downloads that still fail
			download.FilePath = outcome.Files[0]
			download.Metadata = outcome.Metadata
		}
		if err == nil {
			download.MarkCompleted(download.FilePath)
			if !save() {
				return nil
			}
			dm.logger.Info("Download completed",
				slog.String("id", download.ID),
				slog.String("url", download.URL),
				slog.String("file", download.FilePath))
			dm.deliver(download)
			return nil
		}

		// Cancelled by the user or by shutdown: the subprocess was killed on
		// purpose.
		if dlCtx.Err() != nil {
			dm.logger.Info("Download stopped", slog.String("id", download.ID))
			requeueOnShutdown()
			return nil
		}

		lastErr = err
		noRetry := domain.IsNoRetryError(err)
		dm.logger.Warn("Download attempt failed",
			slog.String("id", download.ID),
			slog.Int("attempt", attempt),
			slog.Bool("no_retry", noRetry),
			slog.Any("error", err))
		if noRetry {
			break
		}
	}

	download.MarkFailed(lastErr)
	if save() {
		dm.logger.Error("Download failed after retries",
			slog.String("id", download.ID),
			slog.String("url", download.URL),
			slog.Any("error", lastErr))
	}
	return lastErr
}

// deliver hands a completed task to every sink in the background. Sinks run
// one after another so, for example, a later sink sees files Eagle moved.
func (dm *DownloadManager) deliver(download *domain.Download) {
	if len(dm.sinks) == 0 {
		return
	}
	task := *download
	dm.activeSinks.Add(1)
	dm.sinkWg.Add(1)
	go func() {
		defer dm.sinkWg.Done()
		defer dm.activeSinks.Add(-1)
		for _, s := range dm.sinks {
			err := s.Deliver(context.Background(), &task)
			if err != nil && dm.logger != nil {
				dm.logger.Warn("Delivery skipped or failed",
					slog.String("sink", s.Name()),
					slog.String("id", task.ID),
					slog.Any("error", err))
			}
		}
	}()
}

// InFlightSinks returns the number of background sink deliveries still running.
func (dm *DownloadManager) InFlightSinks() int {
	return int(dm.activeSinks.Load())
}

// WaitForSinks waits until all in-flight sink deliveries finish or ctx ends.
func (dm *DownloadManager) WaitForSinks(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		dm.sinkWg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CancelDownload cancels a download
func (dm *DownloadManager) CancelDownload(id string) error {
	download, err := dm.repo.FindByID(id)
	if err != nil {
		return fmt.Errorf("download not found: %w", err)
	}
	if download == nil {
		return fmt.Errorf("%w: %s", domain.ErrNotFound, id)
	}

	if download.IsTerminal() {
		return fmt.Errorf("%w: download already in terminal state: %s", domain.ErrInvalidState, download.Status)
	}

	// Conditional, so a task that completed a moment ago stays completed.
	changed, err := dm.repo.Cancel(id)
	if err != nil {
		return fmt.Errorf("failed to update download: %w", err)
	}
	if !changed {
		return fmt.Errorf("%w: download already finished", domain.ErrInvalidState)
	}

	// Kill the subprocess if it is actively running.
	if cancelFn, ok := dm.activeCancels.Load(id); ok {
		cancelFn.(context.CancelFunc)()
	}

	if dm.logger != nil {
		dm.logger.Info("Download cancelled", slog.String("id", id))
	}
	return nil
}

// RetryDownload retries a failed or cancelled download
func (dm *DownloadManager) RetryDownload(ctx context.Context, id string) error {
	download, err := dm.repo.FindByID(id)
	if err != nil {
		return fmt.Errorf("download not found: %w", err)
	}
	if download == nil {
		return fmt.Errorf("%w: %s", domain.ErrNotFound, id)
	}

	// Allow retry for failed or cancelled downloads
	if download.Status == domain.StatusQueued {
		return fmt.Errorf("%w: download is already queued: %s", domain.ErrInvalidState, download.Status)
	}
	if download.Status == domain.StatusProcessing {
		return fmt.Errorf("%w: download is currently processing: %s", domain.ErrInvalidState, download.Status)
	}
	if download.Status == domain.StatusCompleted {
		return fmt.Errorf("%w: download is already completed: %s", domain.ErrInvalidState, download.Status)
	}

	metadata := preserveRetryMetadata(download.Metadata)

	// Reset download state
	download.Status = domain.StatusQueued
	download.RetryCount = 0
	download.ErrorMessage = ""
	download.FilePath = ""
	download.Metadata = metadata
	download.ProcessLog = ""
	download.StartedAt = nil
	download.CompletedAt = nil
	download.UpdatedAt = time.Now()

	if err := dm.repo.Update(download); err != nil {
		return fmt.Errorf("failed to update download: %w", err)
	}

	if dm.logger != nil {
		dm.logger.Info("Download queued for retry", slog.String("id", id))
	}
	return nil
}

func preserveRetryMetadata(metadata string) string {
	if metadata == "" {
		return ""
	}

	var data map[string]interface{}
	if err := json.Unmarshal([]byte(metadata), &data); err != nil {
		return ""
	}

	filters, ok := data[domain.MetadataKeyGalleryFilters]
	if !ok {
		return ""
	}

	preserved := map[string]interface{}{domain.MetadataKeyGalleryFilters: filters}
	encoded, err := json.Marshal(preserved)
	if err != nil {
		return ""
	}
	return string(encoded)
}
