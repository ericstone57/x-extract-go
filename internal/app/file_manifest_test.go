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

// eagleV2TestServer models the Eagle Web API v2 calls the manifest makes:
// library/info and item/get filtered by a case-insensitive url substring.
func eagleV2TestServer(t *testing.T, libraryPath string, items []map[string]interface{}, onSearch func(url string)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/library/info":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": map[string]string{"name": "Test", "path": libraryPath}})
		case "/api/v2/item/get":
			search := r.URL.Query().Get("url")
			require.NotEmpty(t, search)
			if onSearch != nil {
				onSearch(search)
			}
			matched := []map[string]interface{}{}
			for _, item := range items {
				if strings.Contains(strings.ToLower(item["url"].(string)), strings.ToLower(search)) {
					matched = append(matched, item)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": map[string]interface{}{"data": matched, "total": len(matched), "offset": 0, "limit": 100}})
		default:
			t.Errorf("unexpected Eagle request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// writeEagleItemFile creates <library>/images/<id>.info/<fileName>.
func writeEagleItemFile(t *testing.T, libraryPath, id, fileName, content string) string {
	t.Helper()
	dir := filepath.Join(libraryPath, "images", id+".info")
	require.NoError(t, os.MkdirAll(dir, 0755))
	path := filepath.Join(dir, fileName)
	require.NoError(t, os.WriteFile(path, []byte(content), 0644))
	return path
}

func TestFileManifestFindsFileFromEagleAPIByURL(t *testing.T) {
	completedDir := t.TempDir()
	incomingDir := filepath.Join(completedDir, "incoming")
	require.NoError(t, os.MkdirAll(incomingDir, 0755))

	library := t.TempDir()
	eaglePath := writeEagleItemFile(t, library, "eagle-item-1", "Example post.mp4", "video")
	writeEagleItemFile(t, library, "eagle-item-1", "metadata.json", "{}")

	originalPath := filepath.Join(completedDir, "post.mp4")
	sourceURL := "https://x.com/example/status/12345"
	metadata, err := json.Marshal(map[string]interface{}{
		"files":       []string{originalPath},
		"webpage_url": sourceURL,
	})
	require.NoError(t, err)

	server := eagleV2TestServer(t, library, []map[string]interface{}{
		{"id": "eagle-item-1", "name": "Example post", "ext": "mp4", "url": sourceURL},
	}, nil)

	download := &domain.Download{
		ID:       "task1234",
		URL:      sourceURL,
		Status:   domain.StatusCompleted,
		FilePath: originalPath,
		Metadata: string(metadata),
	}
	manifest := NewFileManifestService(completedDir, incomingDir)
	manifest.SetEagleAPI(server.URL, "")

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, eaglePath, files[0].Path)
	require.Equal(t, "Example post.mp4", files[0].Name)
}

func TestFileManifestFindsEagleFileWithCanonicalURL(t *testing.T) {
	completedDir := t.TempDir()
	library := t.TempDir()
	eaglePath := writeEagleItemFile(t, library, "eagle-item-2", "Canonical post.jpg", "image")

	seenTokenSearch := false
	server := eagleV2TestServer(t, library, []map[string]interface{}{
		{"id": "eagle-item-2", "name": "Canonical post", "ext": "jpg", "url": "https://twitter.com/example/status/67890"},
	}, func(search string) {
		if search == "67890" {
			seenTokenSearch = true
		}
	})

	download := &domain.Download{
		ID:       "task5678",
		URL:      "https://x.com/example/status/67890?s=20",
		Status:   domain.StatusCompleted,
		FilePath: filepath.Join(completedDir, "missing.jpg"),
	}
	manifest := NewFileManifestService(completedDir, filepath.Join(completedDir, "incoming"))
	manifest.SetEagleAPI(server.URL, "")

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.True(t, seenTokenSearch)
	require.Len(t, files, 1)
	require.Equal(t, eaglePath, files[0].Path)
}

func TestFileManifestFindsEagleFileStoredInDifferentUnicodeForm(t *testing.T) {
	completedDir := t.TempDir()
	library := t.TempDir()
	// The volume keeps the decomposed (NFD) name; Eagle reports the composed (NFC) one.
	nfdName := "YūKi post"
	eaglePath := writeEagleItemFile(t, library, "eagle-item-3", nfdName+".jpg", "image")
	writeEagleItemFile(t, library, "eagle-item-3", nfdName+"_thumbnail.png", "preview")

	sourceURL := "https://x.com/example/status/99999"
	server := eagleV2TestServer(t, library, []map[string]interface{}{
		{"id": "eagle-item-3", "name": "YūKi post", "ext": "jpg", "url": sourceURL},
	}, nil)

	download := &domain.Download{
		ID:       "task9999",
		URL:      sourceURL,
		Status:   domain.StatusCompleted,
		FilePath: filepath.Join(completedDir, "missing.jpg"),
	}
	manifest := NewFileManifestService(completedDir, filepath.Join(completedDir, "incoming"))
	manifest.SetEagleAPI(server.URL, "")

	files, err := manifest.Build(download)

	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, filepath.Base(eaglePath), filepath.Base(files[0].Path))
	require.EqualValues(t, len("image"), files[0].Size)
}

func TestFileManifestUsesOriginalNotGeneratedEagleThumbnail(t *testing.T) {
	for _, ext := range []string{"jpg", "png", "mp4"} {
		t.Run(ext, func(t *testing.T) {
			library := t.TempDir()
			writeEagleItemFile(t, library, "item", "Imported Post_thumbnail.png", "preview")
			original := writeEagleItemFile(t, library, "item", "Imported Post."+ext, "original media")
			server := eagleV2TestServer(t, library, []map[string]interface{}{
				{"id": "item", "name": "Imported Post", "ext": ext, "url": "https://t.me/test/1"},
			}, nil)
			manifest := NewFileManifestService(t.TempDir(), t.TempDir())
			manifest.SetEagleAPI(server.URL, "")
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
