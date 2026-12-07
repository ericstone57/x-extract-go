package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func TestEagleImporterImportsCompletedDownloadAndMovesFiles(t *testing.T) {
	completedDir := t.TempDir()
	incomingDir := t.TempDir()
	logsDir := t.TempDir()

	mediaPath := filepath.Join(completedDir, "post.mp4")
	infoPath := filepath.Join(completedDir, "post.info.json")
	require.NoError(t, os.WriteFile(mediaPath, []byte("video"), 0644))
	require.NoError(t, os.WriteFile(infoPath, []byte(`{
		"title":"Account - Post title",
		"description":"Post body",
		"webpage_url":"https://x.com/user/status/123",
		"tags":["x","user"]
	}`), 0644))

	var addPayload struct {
		Items []eagle.NewItem `json:"items"`
	}
	getItemCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/info":
			_, _ = w.Write([]byte(`{"status":"success","data":{"version":"4.0.0"}}`))
		case "/api/v2/library/info":
			_, _ = w.Write([]byte(`{"status":"success","data":{"name":"Test","path":"/test/library.library"}}`))
		case "/api/v2/item/add":
			require.Equal(t, http.MethodPost, r.Method)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&addPayload))
			_, _ = w.Write([]byte(`{"status":"success","data":{"ids":["item-1"]}}`))
		case "/api/v2/item/get":
			getItemCalls++
			require.Equal(t, "item-1", r.URL.Query().Get("id"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"data":[{"id":"item-1","annotation":"Post body"}],"total":1,"offset":0,"limit":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.MarkCompleted(mediaPath)
	download.Metadata = `{"files":["` + mediaPath + `"]}`

	importer := NewEagleImporter(nil, &domain.EagleConfig{
		APIEndpoint:    server.URL,
		FolderID:       "folder-1",
		MaxRetries:     1,
		MoveOnSuccess:  true,
		ImportedSubdir: "imported",
	}, completedDir, incomingDir, logsDir, logger.Nop())

	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	defer repo.Close()
	require.NoError(t, repo.Create(download))
	importer.repo = repo
	require.NoError(t, importer.ImportDownload(context.Background(), download))
	saved, err := repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Equal(t, "imported", saved.Eagle.ImportStatus)
	require.Equal(t, "synced", saved.Eagle.CaptionStatus)
	require.Equal(t, "/test/library.library", saved.Eagle.Library.Path)
	require.Equal(t, "item-1", saved.Eagle.Items[0].ItemID)
	require.Equal(t, mediaPath, saved.Eagle.Items[0].FilePath)
	require.NotNil(t, saved.Eagle.Items[0].ImportedAt)
	// A second import attempt must never submit another batch.
	require.ErrorContains(t, importer.ImportDownload(context.Background(), download), "already has saved")
	require.Len(t, addPayload.Items, 1)
	require.Equal(t, mediaPath, addPayload.Items[0].Path)
	require.Equal(t, "Account - Post title", addPayload.Items[0].Name)
	require.Equal(t, "Post body", addPayload.Items[0].Annotation)
	require.Equal(t, "https://x.com/user/status/123", addPayload.Items[0].Website)
	require.Equal(t, []string{"folder-1"}, addPayload.Items[0].Folders)

	require.Equal(t, 1, getItemCalls, "verifyImport should return the item without a redundant GetItem call")
	require.NoFileExists(t, mediaPath)
	require.FileExists(t, filepath.Join(completedDir, "imported", "post.mp4"))
	require.FileExists(t, filepath.Join(completedDir, "imported", "post.info.json"))
}

func TestEagleImporterChecksAvailabilityBeforeImport(t *testing.T) {
	completedDir := t.TempDir()
	mediaPath := filepath.Join(completedDir, "post.mp4")
	require.NoError(t, os.WriteFile(mediaPath, []byte("video"), 0644))

	addCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/item/add" {
			addCalled = true
		}
		http.Error(w, "not ready", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.MarkCompleted(mediaPath)

	importer := NewEagleImporter(nil, &domain.EagleConfig{
		APIEndpoint:    server.URL,
		MaxRetries:     1,
		MoveOnSuccess:  true,
		ImportedSubdir: "imported",
	}, completedDir, t.TempDir(), t.TempDir(), logger.Nop())

	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	defer repo.Close()
	require.NoError(t, repo.Create(download))
	importer.repo = repo
	require.Error(t, importer.ImportDownload(context.Background(), download))
	saved, err := repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Equal(t, "failed", saved.Eagle.ImportStatus)
	require.NotEmpty(t, saved.Eagle.ImportError)
	require.False(t, addCalled)
	require.FileExists(t, mediaPath)
}

func TestEagleImporterKeepsReturnedIDsWhenBatchCountDoesNotMatch(t *testing.T) {
	completedDir := t.TempDir()
	mediaPath := filepath.Join(completedDir, "post.mp4")
	require.NoError(t, os.WriteFile(mediaPath, []byte("video"), 0644))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/info":
			_, _ = w.Write([]byte(`{"status":"success","data":{"version":"4.0.0"}}`))
		case "/api/v2/library/info":
			_, _ = w.Write([]byte(`{"status":"success","data":{"name":"Test","path":"/test/library.library"}}`))
		case "/api/v2/item/add":
			_, _ = w.Write([]byte(`{"status":"success","data":{"ids":["item-1","item-2"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.MarkCompleted(mediaPath)
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	defer repo.Close()
	require.NoError(t, repo.Create(download))
	importer := NewEagleImporter(repo, &domain.EagleConfig{APIEndpoint: server.URL, MaxRetries: 1}, completedDir, t.TempDir(), t.TempDir(), logger.Nop())
	require.ErrorContains(t, importer.ImportDownload(context.Background(), download), "without guessing")
	saved, err := repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Len(t, saved.Eagle.Items, 2)
	require.Equal(t, "item-1", saved.Eagle.Items[0].ItemID)
	require.Empty(t, saved.Eagle.Items[0].FilePath)
	require.Nil(t, saved.Eagle.Items[0].ImportedAt)
	require.Equal(t, "failed", saved.Eagle.ImportStatus)
	require.FileExists(t, mediaPath)
	require.ErrorContains(t, importer.ImportDownload(context.Background(), download), "already has saved")
}
