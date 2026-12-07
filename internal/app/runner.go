package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
)

// runPlatform claims and runs this platform's tasks one at a time until
// stop or ctx ends. It sleeps between claims until a task is queued (an
// event wakes it) or the check interval passes, whichever is first.
func (qm *QueueManager) runPlatform(ctx context.Context, platform domain.Platform, wake <-chan struct{}) {
	defer qm.workerWg.Done()
	lock := qm.downloadMgr.platformLock(platform)
	for {
		select {
		case <-ctx.Done():
			return
		case <-qm.stopChan:
			return
		default:
		}
		lock.Lock()
		task, err := qm.repo.Claim(platform, uuid.NewString())
		if err != nil {
			qm.logError("Failed to claim a task", slog.String("platform", string(platform)), slog.Any("error", err))
		}
		if task != nil {
			qm.runTask(ctx, task)
		}
		lock.Unlock()
		if task != nil {
			continue // drain the platform's queue before sleeping
		}
		select {
		case <-ctx.Done():
			return
		case <-qm.stopChan:
			return
		case <-wake:
		case <-time.After(qm.config.CheckInterval):
		}
	}
}

func (qm *QueueManager) runTask(ctx context.Context, task *domain.Download) {
	qm.logQueue("download_dispatched",
		slog.String("id", task.ID),
		slog.String("url", task.URL),
		slog.String("platform", string(task.Platform)))
	if err := qm.downloadMgr.Run(ctx, task); err != nil {
		qm.logQueue("download_failed", slog.String("id", task.ID), slog.Any("error", err))
		qm.logError("Failed to process download", slog.String("id", task.ID), slog.Any("error", err))
		return
	}
	qm.logQueue("download_completed",
		slog.String("id", task.ID),
		slog.String("status", string(task.Status)),
		slog.String("file_path", task.FilePath))
}

// wakeOnQueued pokes the platform loops when a task becomes queued, so a
// new link starts at once instead of at the next check interval.
func (qm *QueueManager) wakeOnQueued(ctx context.Context, wake map[domain.Platform]chan struct{}) {
	defer qm.workerWg.Done()
	ch, stop := qm.events.Subscribe(64)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-qm.stopChan:
			return
		case e := <-ch:
			if e.Kind != events.TaskChanged || e.Status != domain.StatusQueued {
				continue
			}
			for platform, ch := range wake {
				if e.Platform == "" || e.Platform == platform {
					select {
					case ch <- struct{}{}:
					default: // already due to wake
					}
				}
			}
		}
	}
}

// watchEmpty closes exitChan once the queue has had nothing queued or
// processing for EmptyWaitTime, when auto-exit is enabled.
func (qm *QueueManager) watchEmpty(ctx context.Context) {
	defer qm.workerWg.Done()
	ticker := time.NewTicker(qm.config.CheckInterval)
	defer ticker.Stop()
	var emptySince time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-qm.stopChan:
			return
		case <-ticker.C:
		}
		active, err := qm.repo.CountActive()
		if err != nil {
			qm.logError("Failed to count active downloads", slog.Any("error", err))
			continue
		}
		if active > 0 || (qm.downloadMgr != nil && qm.downloadMgr.InFlightSinks() > 0) {
			emptySince = time.Time{}
			continue
		}
		if emptySince.IsZero() {
			emptySince = time.Now()
			qm.logQueue("queue_empty")
			continue
		}
		if qm.shouldAutoExit(emptySince) {
			qm.logQueue("queue_auto_exit",
				slog.String("reason", "empty_timeout"),
				slog.Duration("wait_time", qm.config.EmptyWaitTime))
			close(qm.exitChan)
			return
		}
	}
}

func (qm *QueueManager) logQueue(event string, fields ...any) {
	if qm.multiLogger != nil {
		qm.multiLogger.LogQueueEvent(event, fields...)
	}
}

func (qm *QueueManager) logError(msg string, fields ...any) {
	if qm.multiLogger != nil {
		qm.multiLogger.LogAppError(msg, fields...)
	}
}
