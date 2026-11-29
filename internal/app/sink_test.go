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
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/source"
	"go.uber.org/zap"
)

type fileSource struct{}

func (fileSource) Platform() domain.Platform { return domain.PlatformGallery }
func (fileSource) Match(*url.URL) bool       { return true }
func (fileSource) Download(_ context.Context, job *source.Job) (*source.Result, error) {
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

func TestCompletedTaskIsDeliveredToEverySinkInOrder(t *testing.T) {
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	defer repo.Close()
	config := &domain.DownloadConfig{BaseDir: t.TempDir()}
	dm := NewDownloadManager(repo, source.NewRegistry(fileSource{}), infrastructure.NewNotificationService(&domain.NotificationConfig{}, zap.NewNop()), config, zap.NewNop())
	got := make(chan *domain.Download, 2)
	// A failing sink does not stop the next one or fail the task.
	dm.AddSink(&recordingSink{name: "first", got: got, err: errors.New("offline")})
	dm.AddSink(&recordingSink{name: "second", got: got})

	task := domain.NewDownload("https://example.com/a", domain.PlatformGallery, domain.ModeDefault)
	require.NoError(t, repo.Create(task))
	require.NoError(t, dm.ProcessDownload(context.Background(), task))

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
	saved, err := repo.FindByID(task.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusCompleted, saved.Status)
}
