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

func TestRefreshCaptionHandlerRejectsIneligibleTasks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, scenario := range []struct {
		name     string
		platform domain.Platform
		status   domain.DownloadStatus
		code     int
	}{
		{"missing", domain.PlatformTelegram, domain.StatusCompleted, http.StatusNotFound},
		{"wrong platform", domain.PlatformX, domain.StatusCompleted, http.StatusBadRequest},
		{"unfinished", domain.PlatformTelegram, domain.StatusQueued, http.StatusBadRequest},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
			require.NoError(t, err)
			defer repo.Close()
			download := domain.NewDownload("https://t.me/example/108", scenario.platform, domain.ModeGroup)
			download.Status = scenario.status
			if scenario.name != "missing" {
				require.NoError(t, repo.Create(download))
			}
			config := domain.DefaultConfig()
			manager := app.NewDownloadManager(repo, nil, &config.Download, logger.Nop())
			handler := NewDownloadHandler(nil, manager, logger.Nop())
			router := gin.New()
			router.POST("/api/v1/downloads/:id/refresh-caption", handler.RefreshCaption)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/downloads/"+download.ID+"/refresh-caption", nil))
			require.Equal(t, scenario.code, response.Code)
			require.Contains(t, response.Body.String(), "error")
		})
	}
}
