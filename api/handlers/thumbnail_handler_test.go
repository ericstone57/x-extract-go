package handlers

import (
	"bytes"
	"context"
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
	h := NewThumbnailHandler(repo, "", t.TempDir())
	r := gin.New()
	r.GET("/files/:id/thumbnail", h.Thumbnail)
	return h, r, id, path, data.Bytes()
}
func thumbnailRequest(r http.Handler, id string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/files/"+id+"/thumbnail", nil))
	return w
}
func eagleThumbnailServer(t *testing.T, h *ThumbnailHandler, path string, deleted bool) *atomic.Int32 {
	t.Helper()
	calls := &atomic.Int32{}
	library := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var data interface{}
		switch r.URL.Path {
		case "/api/library/info":
			data = map[string]interface{}{"library": domain.EagleLibrary{Path: library}}
		case "/api/item/info":
			data = map[string]interface{}{"id": "ITEM1", "isDeleted": deleted}
		case "/api/item/thumbnail":
			data = path
		default:
			t.Errorf("unexpected Eagle endpoint %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": data})
	}))
	t.Cleanup(s.Close)
	h.endpoint = s.URL
	return calls
}
func TestEagleThumbnailCacheSurvivesOfflineAndTaskDeletion(t *testing.T) {
	h, r, id, path, want := thumbnailFixture(t)
	calls := eagleThumbnailServer(t, h, path, false)
	w := thumbnailRequest(r, id)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, want, w.Body.Bytes())
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.EqualValues(t, 3, calls.Load())
	page, err := h.repo.QueryFiles(domain.CatalogQuery{FileID: id, Limit: 1})
	require.NoError(t, err)
	require.NoError(t, h.repo.(*infrastructure.SQLiteDownloadRepository).Delete(page.Items[0].TaskID))
	require.NoError(t, os.Remove(path))
	h.endpoint = "http://127.0.0.1:1"
	w = thumbnailRequest(r, id)
	require.Equal(t, 200, w.Code)
	require.Equal(t, want, w.Body.Bytes())
	require.EqualValues(t, 3, calls.Load())
	req := httptest.NewRequest("GET", "/files/"+id+"/thumbnail", nil)
	req.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 304, w.Code)
}
func TestEagleThumbnailRejectsWrongLibraryDeletedAndNonImage(t *testing.T) {
	for _, kind := range []string{"wrong-library", "deleted", "non-image", "outside-item"} {
		t.Run(kind, func(t *testing.T) {
			h, r, id, path, _ := thumbnailFixture(t)
			if kind == "wrong-library" {
				path = filepath.Join(t.TempDir(), "images", "ITEM1.info", "photo.png")
			}
			if kind == "non-image" {
				require.NoError(t, os.WriteFile(path, []byte("<svg onload='alert(1)'/>"), 0600))
			}
			if kind == "outside-item" { // Same library, different item directory.
				path = filepath.Join(filepath.Dir(filepath.Dir(path)), "OTHER.info", "photo.png")
			}
			eagleThumbnailServer(t, h, path, kind == "deleted")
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
	calls := eagleThumbnailServer(t, h, path, false)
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
