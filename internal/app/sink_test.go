package app

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/source"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// fileSource writes one file, after waiting on block if set.
type fileSource struct{ block chan struct{} }

func (fileSource) Platform() domain.Platform { return domain.PlatformGallery }
func (fileSource) Match(*url.URL) bool       { return true }
func (s fileSource) Download(ctx context.Context, job *source.Job) (*source.Result, error) {
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	path := filepath.Join(job.Dir, "a.jpg")
	return &source.Result{Files: []string{path}}, os.WriteFile(path, []byte("jpg"), 0644)
}

type recordingSink struct {
	name string
	got  chan *domain.Download
	err  error
}

func (s *recordingSink) Name() string { return s.name }
func (s *recordingSink) Deliver(_ context.Context, task *domain.Download) error {
	s.got <- task
	return s.err
}

// startQueue runs a queue over a real database with src as the only source.
// The check interval is long, so tasks only start promptly if events wake
// the runner.
func startQueue(t *testing.T, src source.Source) (*QueueManager, *DownloadManager, *infrastructure.SQLiteDownloadRepository) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return startQueueCtx(t, ctx, src)
}

// startQueueCtx is startQueue with a context that ends the queue (shutdown).
func startQueueCtx(t *testing.T, ctx context.Context, src source.Source) (*QueueManager, *DownloadManager, *infrastructure.SQLiteDownloadRepository) {
	t.Helper()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { repo.Close() })
	repo.Events = events.NewBus()
	sources := source.NewRegistry(src)
	dm := NewDownloadManager(repo, sources, &domain.DownloadConfig{BaseDir: t.TempDir()}, logger.Nop())
	qm := NewQueueManager(repo, dm, sources, &domain.QueueConfig{CheckInterval: time.Hour}, nil, "", repo.Events)
	require.NoError(t, qm.Start(ctx))
	return qm, dm, repo
}

func waitStatus(t *testing.T, repo domain.DownloadRepository, id string, want domain.DownloadStatus) *domain.Download {
	t.Helper()
	var task *domain.Download
	require.Eventually(t, func() bool {
		task, _ = repo.FindByID(id)
		return task != nil && task.Status == want
	}, 5*time.Second, 10*time.Millisecond, "task never became %s", want)
	return task
}

func TestSubmittedTaskRunsAndIsDeliveredToEverySinkInOrder(t *testing.T) {
	qm, dm, repo := startQueue(t, fileSource{})
	got := make(chan *domain.Download, 2)
	// A failing sink does not stop the next one or fail the task.
	dm.AddSink(&recordingSink{name: "first", got: got, err: errors.New("offline")})
	dm.AddSink(&recordingSink{name: "second", got: got})

	task, err := qm.Submit(SubmitRequest{URL: "https://example.com/a"})
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		select {
		case delivered := <-got:
			assert.Equal(t, task.ID, delivered.ID)
			assert.Equal(t, domain.StatusCompleted, delivered.Status)
			assert.FileExists(t, delivered.FilePath)
		case <-time.After(5 * time.Second):
			t.Fatal("sink was not called")
		}
	}
	waitStatus(t, repo, task.ID, domain.StatusCompleted)
}

func TestCancelledRunKeepsCancelledStatus(t *testing.T) {
	block := make(chan struct{})
	qm, dm, repo := startQueue(t, fileSource{block: block})
	task, err := qm.Submit(SubmitRequest{URL: "https://example.com/a"})
	require.NoError(t, err)
	waitStatus(t, repo, task.ID, domain.StatusProcessing)

	// The caption refresh path sees the platform as busy while a task runs.
	_, free := dm.TryLockPlatform(domain.PlatformGallery)
	assert.False(t, free)

	require.NoError(t, dm.CancelDownload(task.ID))
	close(block)
	require.Eventually(t, func() bool {
		unlock, ok := dm.TryLockPlatform(domain.PlatformGallery)
		if ok {
			unlock()
		}
		return ok
	}, 5*time.Second, 10*time.Millisecond, "run did not stop")
	saved := waitStatus(t, repo, task.ID, domain.StatusCancelled)
	assert.Empty(t, saved.FilePath)
}

func TestShutdownRequeuesTheRunningTask(t *testing.T) {
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	qm, _, repo := startQueueCtx(t, ctx, fileSource{block: make(chan struct{})})
	task, err := qm.Submit(SubmitRequest{URL: "https://example.com/a"})
	require.NoError(t, err)
	waitStatus(t, repo, task.ID, domain.StatusProcessing)

	shutdown()
	qm.Stop()
	saved := waitStatus(t, repo, task.ID, domain.StatusQueued)
	assert.Nil(t, saved.StartedAt)
	assert.Empty(t, saved.FilePath)
}

type blockingSink struct {
	started chan struct{}
	release chan struct{}
}

func (s *blockingSink) Name() string { return "blocking" }
func (s *blockingSink) Deliver(_ context.Context, _ *domain.Download) error {
	close(s.started)
	<-s.release
	return nil
}

func TestWaitForSinksAndAutoExitRespectInFlightDeliveries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	defer repo.Close()
	repo.Events = events.NewBus()
	sources := source.NewRegistry(fileSource{})
	dm := NewDownloadManager(repo, sources, &domain.DownloadConfig{BaseDir: t.TempDir()}, logger.Nop())
	sink := &blockingSink{started: make(chan struct{}), release: make(chan struct{})}
	dm.AddSink(sink)
	qm := NewQueueManager(repo, dm, sources, &domain.QueueConfig{
		CheckInterval:   15 * time.Millisecond,
		AutoExitOnEmpty: true,
		EmptyWaitTime:   40 * time.Millisecond,
	}, nil, "", repo.Events)
	require.NoError(t, qm.Start(ctx))
	defer qm.Stop()

	task, err := qm.Submit(SubmitRequest{URL: "https://example.com/a"})
	require.NoError(t, err)
	waitStatus(t, repo, task.ID, domain.StatusCompleted)

	select {
	case <-sink.started:
	case <-time.After(5 * time.Second):
		t.Fatal("sink did not start")
	}
	assert.Equal(t, 1, dm.InFlightSinks())

	// Auto-exit must not trigger while the sink is still delivering.
	select {
	case <-qm.WaitForExit():
		t.Fatal("auto-exit triggered while sink was still in flight")
	case <-time.After(100 * time.Millisecond):
	}

	// WaitForSinks respects context timeout while blocked.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer shortCancel()
	assert.ErrorIs(t, dm.WaitForSinks(shortCtx), context.DeadlineExceeded)

	// Releasing the sink lets WaitForSinks return and auto-exit proceed.
	close(sink.release)
	require.NoError(t, dm.WaitForSinks(context.Background()))
	assert.Equal(t, 0, dm.InFlightSinks())
	select {
	case <-qm.WaitForExit():
	case <-time.After(2 * time.Second):
		t.Fatal("auto-exit did not trigger after sink finished")
	}
}
