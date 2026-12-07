package handlers

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func TestDownloadHandlerTaskActionStatusCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tempDir := t.TempDir()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(tempDir, "queue.db"))
	require.NoError(t, err)
	defer repo.Close()

	cfg := domain.DefaultConfig()
	cfg.Download.BaseDir = tempDir
	dm := app.NewDownloadManager(repo, nil, &cfg.Download, logger.Nop())
	qm := app.NewQueueManager(repo, dm, nil, &cfg.Queue, nil, cfg.Download.CompletedDir(), nil)
	h := NewDownloadHandler(qm, dm, logger.Nop())

	router := gin.New()
	router.GET("/downloads/:id", h.GetDownload)
	router.POST("/downloads/:id/cancel", h.CancelDownload)
	router.POST("/downloads/:id/retry", h.RetryDownload)
	router.DELETE("/downloads/:id", h.DeleteDownload)

	// Missing IDs return 404 (not 500).
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/downloads/missing"},
		{http.MethodPost, "/downloads/missing/cancel"},
		{http.MethodPost, "/downloads/missing/retry"},
		{http.MethodDelete, "/downloads/missing"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusNotFound, rec.Code, "%s %s", tc.method, tc.path)
	}

	// Completed download: cancel and retry return 409 Conflict.
	completed := domain.NewDownload("https://x.com/u/status/1", domain.PlatformX, domain.ModeDefault)
	completed.MarkCompleted("/tmp/a.mp4")
	require.NoError(t, repo.Create(completed))

	for _, path := range []string{"/downloads/" + completed.ID + "/cancel", "/downloads/" + completed.ID + "/retry"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		require.Equal(t, http.StatusConflict, rec.Code, path)
	}

	// Processing download: delete returns 409 Conflict.
	processing := domain.NewDownload("https://x.com/u/status/2", domain.PlatformX, domain.ModeDefault)
	processing.MarkProcessing()
	require.NoError(t, repo.Create(processing))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/downloads/"+processing.ID, nil))
	require.Equal(t, http.StatusConflict, rec.Code)

	// Completed download can be deleted (200 OK).
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/downloads/"+completed.ID, nil))
	require.Equal(t, http.StatusOK, rec.Code)
}
