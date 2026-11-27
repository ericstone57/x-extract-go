package handlers

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
)

func TestCatalogAPIValidationAndArchive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "catalog.db"))
	require.NoError(t, err)
	defer repo.Close()
	d := domain.NewDownload("https://t.me/example/1", domain.PlatformTelegram, domain.ModeDefault)
	d.Metadata = `{"description":"Searchable caption"}`
	require.NoError(t, repo.Create(d))
	router := gin.New()
	h := NewCatalogHandler(repo, []domain.Platform{domain.PlatformX, domain.PlatformTelegram})
	router.GET("/tasks", h.Tasks)
	router.POST("/tasks/:id/archive", h.Archive)
	for _, tc := range []struct {
		url    string
		status int
	}{{"/tasks?limit=101", 400}, {"/tasks?limit=0", 400}, {"/tasks?platform=unknown", 400}, {"/tasks?view=unknown", 400}, {"/tasks?cursor=broken", 400}, {"/tasks?search=Searchable", 200}} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", tc.url, nil))
		require.Equal(t, tc.status, w.Code, w.Body.String())
		if tc.status == 200 {
			require.Contains(t, w.Body.String(), "Searchable caption")
			require.NotContains(t, w.Body.String(), "process_log")
			require.NotContains(t, w.Body.String(), "search_text")
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("POST", "/tasks/"+d.ID+"/archive", strings.NewReader(`{"archived":true}`)))
	require.Equal(t, 409, w.Code)
	d.MarkCompleted("")
	require.NoError(t, repo.Update(d))
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("POST", "/tasks/"+d.ID+"/archive", strings.NewReader(`{"archived":true}`)))
	require.Equal(t, 200, w.Code)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/tasks?view=archived", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), d.ID)
}
