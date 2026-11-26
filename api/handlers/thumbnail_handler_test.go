package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
)

func thumbnailFixture(t *testing.T) (*ThumbnailHandler, *gin.Engine, string, string, []byte) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { repo.Close() })
	library := t.TempDir()
	itemDir := filepath.Join(library, "images", "ITEM1.info")
	require.NoError(t, os.MkdirAll(itemDir, 0700))
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	path := filepath.Join(itemDir, "photo_thumbnail.png")
	require.NoError(t, os.WriteFile(path, data.Bytes(), 0600))
	d := domain.NewDownload("https://t.me/example/1", domain.PlatformTelegram, domain.ModeDefault)
	d.MarkCompleted("missing-original.jpg")
	d.Eagle = &domain.EagleTaskState{Library: domain.EagleLibrary{Name: "test", Path: library}, ImportStatus: "imported", Items: []domain.EagleTaskItem{{ItemID: "ITEM1", FilePath: "missing-original.jpg", ImportStatus: "imported"}}}
	require.NoError(t, repo.Create(d))
	page, err := repo.QueryFiles(domain.CatalogQuery{TaskID: d.ID, Limit: 10})
	require.NoError(t, err)
	var id string
	for _, f := range page.Items {
		if len(f.Destinations) > 0 {
			id = f.ID
		}
	}
	require.NotEmpty(t, id)
	h := NewThumbnailHandler(repo, nil, t.TempDir())
	r := gin.New()
	r.GET("/files/:id/thumbnail", h.Thumbnail)
	return h, r, id, path, data.Bytes()
}
func thumbnailRequest(r http.Handler, id string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/files/"+id+"/thumbnail", nil))
	return w
}

// eagleThumbnailServer models Eagle Web API v2: library/info reports
// openLibrary, and item/get returns ITEM1 unless it is in the trash.
func eagleThumbnailServer(t *testing.T, h *ThumbnailHandler, openLibrary string, deleted bool) *atomic.Int32 {
	t.Helper()
	calls := &atomic.Int32{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var data interface{}
		switch r.URL.Path {
		case "/api/v2/library/info":
			data = domain.EagleLibrary{Name: "test", Path: openLibrary}
		case "/api/v2/item/get":
			require.Equal(t, "ITEM1", r.URL.Query().Get("id"))
			items := []map[string]interface{}{}
			if !deleted { // v2 never returns trashed items
				items = append(items, map[string]interface{}{"id": "ITEM1", "name": "photo", "ext": "jpg"})
			}
			data = map[string]interface{}{"data": items, "total": len(items), "offset": 0, "limit": 1}
		default:
			t.Errorf("unexpected Eagle endpoint %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": data})
	}))
	t.Cleanup(s.Close)
	h.api = eagle.NewClient(s.URL, "", nil)
	return calls
}

// libraryOf returns the library folder of a thumbnail at <library>/images/<id>.info/<file>.
func libraryOf(path string) string { return filepath.Dir(filepath.Dir(filepath.Dir(path))) }

func TestEagleThumbnailCacheSurvivesOfflineAndTaskDeletion(t *testing.T) {
	h, r, id, path, want := thumbnailFixture(t)
	calls := eagleThumbnailServer(t, h, libraryOf(path), false)
	w := thumbnailRequest(r, id)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, want, w.Body.Bytes())
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.EqualValues(t, 2, calls.Load())
	page, err := h.repo.QueryFiles(domain.CatalogQuery{FileID: id, Limit: 1})
	require.NoError(t, err)
	require.NoError(t, h.repo.(*infrastructure.SQLiteDownloadRepository).Delete(page.Items[0].TaskID))
	require.NoError(t, os.Remove(path))
	h.api = eagle.NewClient("http://127.0.0.1:1", "", nil)
	w = thumbnailRequest(r, id)
	require.Equal(t, 200, w.Code)
	require.Equal(t, want, w.Body.Bytes())
	require.EqualValues(t, 2, calls.Load())
	req := httptest.NewRequest("GET", "/files/"+id+"/thumbnail", nil)
	req.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 304, w.Code)
}
func TestEagleThumbnailServesWebPNamedPNG(t *testing.T) {
	// Eagle stores <name>_thumbnail.png previews as WebP (1x1 lossless here).
	webp, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	require.NoError(t, err)
	h, r, id, path, _ := thumbnailFixture(t)
	require.NoError(t, os.WriteFile(path, webp, 0600))
	eagleThumbnailServer(t, h, libraryOf(path), false)
	w := thumbnailRequest(r, id)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, webp, w.Body.Bytes())
	require.Equal(t, "image/webp", w.Header().Get("Content-Type"))
}

func TestEagleThumbnailFallsBackToOriginalImage(t *testing.T) {
	h, r, id, path, want := thumbnailFixture(t)
	// Eagle makes no _thumbnail.png for some small images; v1 item/thumbnail
	// then returned the original, and so does the v2 folder lookup.
	original := filepath.Join(filepath.Dir(path), "photo.jpg")
	require.NoError(t, os.Rename(path, original))
	eagleThumbnailServer(t, h, libraryOf(path), false)
	w := thumbnailRequest(r, id)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, want, w.Body.Bytes())
}
func TestEagleThumbnailRejectsWrongLibraryDeletedAndNonImage(t *testing.T) {
	for _, kind := range []string{"wrong-library", "deleted", "non-image", "outside-item"} {
		t.Run(kind, func(t *testing.T) {
			h, r, id, path, _ := thumbnailFixture(t)
			openLibrary := libraryOf(path)
			if kind == "wrong-library" {
				openLibrary = t.TempDir()
			}
			if kind == "non-image" {
				require.NoError(t, os.WriteFile(path, []byte("<svg onload='alert(1)'/>"), 0600))
			}
			if kind == "outside-item" { // The preview links to another item's file.
				other := filepath.Join(openLibrary, "images", "OTHER.info", "photo_thumbnail.png")
				require.NoError(t, os.MkdirAll(filepath.Dir(other), 0700))
				require.NoError(t, os.Rename(path, other))
				require.NoError(t, os.Symlink(other, path))
			}
			eagleThumbnailServer(t, h, openLibrary, kind == "deleted")
			w := thumbnailRequest(r, id)
			require.Equal(t, 503, w.Code)
			require.NotContains(t, w.Body.String(), path)
			entries, err := os.ReadDir(h.cacheDir)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}
func TestEagleThumbnailUnknownFileDoesNotContactEagle(t *testing.T) {
	h, r, _, path, _ := thumbnailFixture(t)
	calls := eagleThumbnailServer(t, h, libraryOf(path), false)
	w := thumbnailRequest(r, "unknown")
	require.Equal(t, 404, w.Code)
	require.Zero(t, calls.Load())
}
func TestEagleThumbnailBusyStorageRespectsCancellation(t *testing.T) {
	h, r, id, _, _ := thumbnailFixture(t)
	h.slots <- struct{}{}
	h.slots <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest("GET", "/files/"+id+"/thumbnail", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 504, w.Code)
	require.Len(t, h.slots, 2)
}
