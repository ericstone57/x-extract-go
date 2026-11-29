package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func TestTelegramShortcutSendMessageQueuesAndForwards(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var forwardedForm url.Values
	telegramAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/bot123:ABC/sendMessage", r.URL.Path)
		require.NoError(t, r.ParseForm())
		forwardedForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42}}`))
	}))
	defer telegramAPI.Close()

	tempDir := t.TempDir()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(tempDir, "queue.db"))
	require.NoError(t, err)
	defer repo.Close()

	queueMgr := app.NewQueueManager(repo, nil, app.NewSources(domain.DefaultConfig(), nil, nil), &domain.QueueConfig{}, nil, filepath.Join(tempDir, "completed"), nil)
	config := &domain.RemoteConfig{
		TelegramBotToken:       "123:ABC",
		TelegramAllowedChatIDs: []int64{1234},
	}
	handler := NewTelegramShortcutHandler(queueMgr, config, logger.Nop())
	handler.apiBaseURL = telegramAPI.URL

	router := gin.New()
	router.POST("/bot:token/sendMessage", handler.SendMessage)

	form := url.Values{}
	form.Set("chat_id", "1234")
	form.Set("text", "https://x.com/user/status/123")
	form.Set("disable_web_page_preview", "false")

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/bot123:ABC/sendMessage", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)

	var response struct {
		OK     bool `json:"ok"`
		Queued []struct {
			ID       string          `json:"id"`
			URL      string          `json:"url"`
			Platform domain.Platform `json:"platform"`
			Status   string          `json:"status"`
		} `json:"queued"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.OK)
	require.Len(t, response.Queued, 1)
	require.Equal(t, "https://x.com/user/status/123", response.Queued[0].URL)
	require.Equal(t, domain.PlatformX, response.Queued[0].Platform)
	require.Equal(t, "false", forwardedForm.Get("disable_web_page_preview"))

	downloads, err := repo.FindAll(map[string]interface{}{})
	require.NoError(t, err)
	require.Len(t, downloads, 1)
	require.Equal(t, "https://x.com/user/status/123", downloads[0].URL)
}

func TestTelegramShortcutSendMessageRejectsWrongToken(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tempDir := t.TempDir()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(tempDir, "queue.db"))
	require.NoError(t, err)
	defer repo.Close()

	queueMgr := app.NewQueueManager(repo, nil, app.NewSources(domain.DefaultConfig(), nil, nil), &domain.QueueConfig{}, nil, filepath.Join(tempDir, "completed"), nil)
	handler := NewTelegramShortcutHandler(queueMgr, &domain.RemoteConfig{
		TelegramBotToken:       "123:ABC",
		TelegramAllowedChatIDs: []int64{1234},
	}, logger.Nop())

	router := gin.New()
	router.POST("/bot:token/sendMessage", handler.SendMessage)

	form := url.Values{}
	form.Set("chat_id", "1234")
	form.Set("text", "https://x.com/user/status/123")

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/botwrong/sendMessage", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)

	downloads, err := repo.FindAll(map[string]interface{}{})
	require.NoError(t, err)
	require.Empty(t, downloads)
}
