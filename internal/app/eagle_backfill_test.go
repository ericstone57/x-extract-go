package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func TestImportPendingSkipsTasksAlreadyInEagleOrTheImportedFolder(t *testing.T) {
	completedDir := t.TempDir()
	file := func(rel string) string {
		path := filepath.Join(completedDir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, []byte("jpg"), 0644))
		return path
	}
	var adds atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/info":
			_, _ = w.Write([]byte(`{"status":"success","data":{"version":"4.0.0"}}`))
		case "/api/v2/library/info":
			_, _ = w.Write([]byte(`{"status":"success","data":{"name":"Test","path":"/test/library.library"}}`))
		case "/api/v2/item/add":
			adds.Add(1)
			_, _ = w.Write([]byte(`{"status":"success","data":{"ids":["item-1"]}}`))
		case "/api/v2/item/get":
			_, _ = w.Write([]byte(`{"status":"success","data":{"data":[{"id":"item-1"}],"total":1,"offset":0,"limit":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	defer repo.Close()
	task := func(path string) *domain.Download {
		d := domain.NewDownload("https://example.com/"+filepath.Base(path), domain.PlatformGallery, domain.ModeDefault)
		d.MarkCompleted(path)
		require.NoError(t, repo.Create(d))
		return d
	}
	fresh := task(file("fresh.jpg"))
	task(file("imported/old.jpg")) // imported before, maybe without a record
	tracked := task(file("tracked.jpg"))
	require.NoError(t, repo.UpdateEagleState(tracked.ID, &domain.EagleTaskState{ImportStatus: "imported", Items: []domain.EagleTaskItem{{ItemID: "x"}}}))
	task(filepath.Join(completedDir, "gone.jpg")) // file deleted
	queued := domain.NewDownload("https://example.com/q", domain.PlatformGallery, domain.ModeDefault)
	require.NoError(t, repo.Create(queued))

	importer := NewEagleImporter(repo, &domain.EagleConfig{APIEndpoint: server.URL, MaxRetries: 1, ImportedSubdir: "imported"}, completedDir, t.TempDir(), t.TempDir(), logger.Nop())

	dry, err := importer.ImportPending(context.Background(), true)
	require.NoError(t, err)
	require.Len(t, dry.Pending, 1)
	assert.Equal(t, fresh.ID, dry.Pending[0].ID)
	assert.Zero(t, adds.Load(), "a dry run sends nothing to Eagle")

	run, err := importer.ImportPending(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, 1, run.Imported, run.Errors)
	assert.Equal(t, int32(1), adds.Load())

	again, err := importer.ImportPending(context.Background(), true)
	require.NoError(t, err)
	assert.Empty(t, again.Pending, "the imported task now has a record")
}
