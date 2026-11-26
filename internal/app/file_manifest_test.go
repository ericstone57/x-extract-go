package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestFileManifestFindsFilesMovedToImportedSubdir(t *testing.T) {
	completedDir := t.TempDir()
	importedDir := filepath.Join(completedDir, "imported")
	require.NoError(t, os.MkdirAll(importedDir, 0755))

	originalPath := filepath.Join(completedDir, "post.mp4")
	importedPath := filepath.Join(importedDir, "post.mp4")
	require.NoError(t, os.WriteFile(importedPath, []byte("video"), 0644))

	metadata, err := json.Marshal(map[string]interface{}{
		"files": []string{originalPath},
	})
	require.NoError(t, err)

	download := &domain.Download{
		ID:       "task1234",
		Status:   domain.StatusCompleted,
		FilePath: originalPath,
		Metadata: string(metadata),
	}
	manifest := NewFileManifestService(completedDir, filepath.Join(completedDir, "incoming"))

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, importedPath, files[0].Path)
	require.Equal(t, "post.mp4", files[0].Name)
}

func TestFileManifestFindsFileFromEagleAPIByWebsite(t *testing.T) {
	completedDir := t.TempDir()
	incomingDir := filepath.Join(completedDir, "incoming")
	require.NoError(t, os.MkdirAll(incomingDir, 0755))

	eagleDir := t.TempDir()
	eaglePath := filepath.Join(eagleDir, "eagle-post.mp4")
	require.NoError(t, os.WriteFile(eaglePath, []byte("video"), 0644))

	originalPath := filepath.Join(completedDir, "post.mp4")
	sourceURL := "https://x.com/example/status/12345"
	metadata, err := json.Marshal(map[string]interface{}{
		"files":       []string{originalPath},
		"webpage_url": sourceURL,
	})
	require.NoError(t, err)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/item/list", r.URL.Path)
		require.NotEmpty(t, r.URL.Query().Get("keyword"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status": "success",
			"data": {
				"items": [
					{
						"id": "eagle-item-1",
						"name": "Example post",
						"website": "https://x.com/example/status/12345",
						"filePath": ` + quoteJSON(eaglePath) + `
					}
				]
			}
		}`))
	}))
	defer server.Close()

	download := &domain.Download{
		ID:       "task1234",
		URL:      sourceURL,
		Status:   domain.StatusCompleted,
		FilePath: originalPath,
		Metadata: string(metadata),
	}
	manifest := NewFileManifestService(completedDir, incomingDir)
	manifest.SetEagleAPIEndpoint(server.URL)

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, eaglePath, files[0].Path)
	require.Equal(t, "eagle-post.mp4", files[0].Name)
}

func TestFileManifestFindsEagleFileWithCanonicalURL(t *testing.T) {
	completedDir := t.TempDir()
	eagleDir := t.TempDir()
	eaglePath := filepath.Join(eagleDir, "canonical-post.jpg")
	require.NoError(t, os.WriteFile(eaglePath, []byte("image"), 0644))

	seenCanonicalKeyword := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/item/list", r.URL.Path)
		keyword := r.URL.Query().Get("keyword")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(keyword, "?") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"items":[]}}`))
			return
		}
		seenCanonicalKeyword = true
		_, _ = w.Write([]byte(`{
			"status": "success",
			"data": [
				{
					"id": "eagle-item-2",
					"name": "Canonical post",
					"website": "https://twitter.com/example/status/67890",
					"filePath": ` + quoteJSON(eaglePath) + `
				}
			]
		}`))
	}))
	defer server.Close()

	download := &domain.Download{
		ID:       "task5678",
		URL:      "https://twitter.com/example/status/67890?s=20",
		Status:   domain.StatusCompleted,
		FilePath: filepath.Join(completedDir, "missing.jpg"),
	}
	manifest := NewFileManifestService(completedDir, filepath.Join(completedDir, "incoming"))
	manifest.SetEagleAPIEndpoint(server.URL)

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.True(t, seenCanonicalKeyword)
	require.Len(t, files, 1)
	require.Equal(t, eaglePath, files[0].Path)
}

func TestFileManifestDerivesEagleFileFromThumbnailPath(t *testing.T) {
	completedDir := t.TempDir()
	eagleDir := t.TempDir()
	eaglePath := filepath.Join(eagleDir, "Imported Post.jpg")
	require.NoError(t, os.WriteFile(eaglePath, []byte("image"), 0644))

	sourceURL := "https://x.com/example/status/99999"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/item/list":
			_, _ = w.Write([]byte(`{
				"status": "success",
				"data": [
					{
						"id": "eagle-item-3",
						"name": "Imported Post",
						"url": "https://x.com/example/status/99999",
						"ext": "jpg"
					}
				]
			}`))
		case "/api/item/thumbnail":
			require.Equal(t, "eagle-item-3", r.URL.Query().Get("id"))
			_, _ = w.Write([]byte(`{"status":"success","data":` + quoteJSON(filepath.Join(eagleDir, "Imported%20Post.jpg")) + `}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	download := &domain.Download{
		ID:       "task9999",
		URL:      sourceURL,
		Status:   domain.StatusCompleted,
		FilePath: filepath.Join(completedDir, "missing.jpg"),
	}
	manifest := NewFileManifestService(completedDir, filepath.Join(completedDir, "incoming"))
	manifest.SetEagleAPIEndpoint(server.URL)

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, eaglePath, files[0].Path)
}

func quoteJSON(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func TestFileManifestUsesOriginalNotGeneratedEagleThumbnail(t *testing.T) {
	for _, ext := range []string{"jpg", "png", "mp4"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			preview := filepath.Join(dir, "Imported Post_thumbnail.png")
			original := filepath.Join(dir, "Imported Post."+ext)
			require.NoError(t, os.WriteFile(preview, []byte("preview"), 0600))
			require.NoError(t, os.WriteFile(original, []byte("original media"), 0600))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/item/list", "/api/item/info":
					_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": []eagleManifestItem{{ID: "item", Name: "Imported Post", Ext: ext, URL: "https://t.me/test/1"}}})
				case "/api/item/thumbnail":
					_ = json.NewEncoder(w).Encode(map[string]string{"status": "success", "data": strings.ReplaceAll(preview, " ", "%20")})
				}
			}))
			defer server.Close()
			manifest := NewFileManifestService(t.TempDir(), t.TempDir())
			manifest.SetEagleAPIEndpoint(server.URL)
			d := &domain.Download{ID: "task", URL: "https://t.me/test/1", Status: domain.StatusCompleted}
			files, err := manifest.Build(d)
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Equal(t, original, files[0].Path)
			require.EqualValues(t, len("original media"), files[0].Size)
			// A missing original must not silently become a thumbnail download.
			require.NoError(t, os.Remove(original))
			files, err = manifest.Build(d)
			require.NoError(t, err)
			require.Empty(t, files)
		})
	}
}

func TestFileManifestContextBoundsBusyStorage(t *testing.T) {
	manifest := NewFileManifestService(t.TempDir(), t.TempDir())
	manifest.lookupSlot <- struct{}{} // model a previous blocked filesystem call
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := manifest.BuildContext(ctx, &domain.Download{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, manifest.lookupSlot, 1)
	<-manifest.lookupSlot
}
