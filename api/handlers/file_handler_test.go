package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func TestFileHandlerListFilesOnlyReturnsScopedFiles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tempDir := t.TempDir()
	completedDir := filepath.Join(tempDir, "completed")
	incomingDir := filepath.Join(tempDir, "incoming")
	require.NoError(t, os.MkdirAll(completedDir, 0755))
	require.NoError(t, os.MkdirAll(incomingDir, 0755))

	allowedPath := filepath.Join(completedDir, "allowed.txt")
	require.NoError(t, os.WriteFile(allowedPath, []byte("ok"), 0644))

	outsidePath := filepath.Join(tempDir, "outside.txt")
	require.NoError(t, os.WriteFile(outsidePath, []byte("nope"), 0644))

	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(tempDir, "queue.db"))
	require.NoError(t, err)
	defer repo.Close()

	download := domain.NewDownload("https://example.com/item", domain.PlatformGallery, domain.ModeDefault)
	download.MarkCompleted(allowedPath)
	metadata, err := json.Marshal(map[string][]string{
		"files": {allowedPath, outsidePath},
	})
	require.NoError(t, err)
	download.Metadata = string(metadata)
	require.NoError(t, repo.Create(download))

	queueMgr := app.NewQueueManager(
		repo,
		nil,
		nil,
		&domain.QueueConfig{},
		nil,
		completedDir,
		nil,
	)
	manifest := app.NewFileManifestService(completedDir, incomingDir)
	handler := NewFileHandler(
		queueMgr,
		manifest,
		&domain.RemoteConfig{MaxPreviewSize: 1024},
		logger.Nop(),
	)

	router := gin.New()
	router.GET("/downloads/:id/files", handler.ListFiles)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/downloads/"+download.ID+"/files", nil)
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)

	var response struct {
		Files []domain.DownloadFile `json:"files"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Files, 1)
	require.Equal(t, "allowed.txt", response.Files[0].Name)
	require.Equal(t, allowedPath, response.Files[0].Path)
}

func TestSendChatIDFallsBackToTheFirstAllowedChat(t *testing.T) {
	h := &FileHandler{remoteConfig: &domain.RemoteConfig{TelegramChatID: "42", TelegramAllowedChatIDs: []int64{7, 8}}}
	require.Equal(t, "42", h.sendChatID())

	h.remoteConfig.TelegramChatID = ""
	require.Equal(t, "7", h.sendChatID(), "allowed chats alone pass startup validation, so they must work for sends too")

	h.remoteConfig.TelegramAllowedChatIDs = nil
	require.Empty(t, h.sendChatID())
}
