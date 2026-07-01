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
	"go.uber.org/zap"

	"github.com/yourusername/x-extract-go/internal/domain"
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
		Items    []domain.EagleItem `json:"items"`
		FolderID string             `json:"folderId"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/application/info":
			_, _ = w.Write([]byte(`{"status":"success"}`))
		case "/api/item/addFromPaths":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&addPayload))
			_, _ = w.Write([]byte(`{"status":"success","data":["item-1"]}`))
		case "/api/item/info":
			require.Equal(t, "item-1", r.URL.Query().Get("id"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"id":"item-1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.MarkCompleted(mediaPath)
	download.Metadata = `{"files":["` + mediaPath + `"]}`

	importer := NewEagleImporter(&domain.EagleConfig{
		APIEndpoint:    server.URL,
		FolderID:       "folder-1",
		MaxRetries:     1,
		MoveOnSuccess:  true,
		ImportedSubdir: "imported",
	}, completedDir, incomingDir, logsDir, zap.NewNop())

	require.NoError(t, importer.ImportDownload(context.Background(), download))
	require.Len(t, addPayload.Items, 1)
	require.Equal(t, mediaPath, addPayload.Items[0].Path)
	require.Equal(t, "Account - Post title", addPayload.Items[0].Name)
	require.Equal(t, "https://x.com/user/status/123", addPayload.Items[0].Website)
	require.Equal(t, "folder-1", addPayload.FolderID)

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
		if r.URL.Path == "/api/item/addFromPaths" {
			addCalled = true
		}
		http.Error(w, "not ready", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.MarkCompleted(mediaPath)

	importer := NewEagleImporter(&domain.EagleConfig{
		APIEndpoint:    server.URL,
		MaxRetries:     1,
		MoveOnSuccess:  true,
		ImportedSubdir: "imported",
	}, completedDir, t.TempDir(), t.TempDir(), zap.NewNop())

	require.Error(t, importer.ImportDownload(context.Background(), download))
	require.False(t, addCalled)
	require.FileExists(t, mediaPath)
}
