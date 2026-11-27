package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
)

var shortcutURLPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// TelegramShortcutHandler accepts Telegram Bot API-shaped sendMessage requests
// from Apple Shortcuts and queues links before forwarding the visible message.
type TelegramShortcutHandler struct {
	queueMgr   *app.QueueManager
	config     *domain.RemoteConfig
	logger     *zap.Logger
	client     *http.Client
	apiBaseURL string
}

// NewTelegramShortcutHandler creates a handler for Bot API-compatible Shortcut posts.
func NewTelegramShortcutHandler(queueMgr *app.QueueManager, config *domain.RemoteConfig, logger *zap.Logger) *TelegramShortcutHandler {
	return &TelegramShortcutHandler{
		queueMgr: queueMgr,
		config:   config,
		logger:   logger,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		apiBaseURL: "https://api.telegram.org",
	}
}

// SendMessage handles POST /bot<TOKEN>/sendMessage with Telegram-style form fields.
func (h *TelegramShortcutHandler) SendMessage(c *gin.Context) {
	token := c.Param("token")
	if strings.TrimSpace(h.config.TelegramBotToken) == "" || subtle.ConstantTimeCompare([]byte(token), []byte(h.config.TelegramBotToken)) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{
			"ok":          false,
			"description": "Unauthorized",
		})
		return
	}

	if err := c.Request.ParseForm(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"ok":          false,
			"description": fmt.Sprintf("Bad Request: %v", err),
		})
		return
	}

	chatIDText := strings.TrimSpace(c.PostForm("chat_id"))
	chatID, err := strconv.ParseInt(chatIDText, 10, 64)
	if err != nil || !telegramShortcutChatAllowed(h.config, chatID) {
		c.JSON(http.StatusForbidden, gin.H{
			"ok":          false,
			"description": "Forbidden: chat_id is not allowed",
		})
		return
	}

	text := strings.TrimSpace(c.PostForm("text"))
	queued, skipped := h.queueLinksFromText(text)
	forwarded, err := h.forwardSendMessage(c.Request.Context(), token, c.Request.PostForm)
	if err != nil {
		h.logger.Warn("Telegram Shortcut sendMessage forward failed", zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{
			"ok":          false,
			"description": fmt.Sprintf("Telegram forward failed: %v", err),
			"queued":      queued,
			"skipped":     skipped,
		})
		return
	}

	response := gin.H{
		"ok":      true,
		"result":  forwarded,
		"queued":  queued,
		"skipped": skipped,
	}
	if len(queued) == 0 && len(skipped) == 0 {
		response["description"] = "Message forwarded; no URL found to queue."
	}
	c.JSON(http.StatusOK, response)
}

func (h *TelegramShortcutHandler) queueLinksFromText(text string) ([]gin.H, []string) {
	urls := extractShortcutURLs(text)
	queued := make([]gin.H, 0, len(urls))
	var skipped []string

	for _, rawURL := range urls {
		platform := domain.DetectPlatform(rawURL)
		if platform == "" {
			skipped = append(skipped, rawURL)
			continue
		}
		mode := domain.ModeDefault
		if platform == domain.PlatformTelegram {
			mode = domain.ModeGroup
		}
		download, err := h.queueMgr.AddDownload(rawURL, platform, mode, "")
		if err != nil {
			h.logger.Warn("Telegram Shortcut queue failed", zap.String("url", rawURL), zap.Error(err))
			skipped = append(skipped, rawURL)
			continue
		}
		queued = append(queued, gin.H{
			"id":       download.ID,
			"url":      download.URL,
			"platform": download.Platform,
			"status":   download.Status,
		})
	}

	return queued, skipped
}

func (h *TelegramShortcutHandler) forwardSendMessage(ctx context.Context, token string, form url.Values) (map[string]interface{}, error) {
	endpoint := strings.TrimRight(h.apiBaseURL, "/") + "/bot" + token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	if ok, _ := parsed["ok"].(bool); !ok {
		return nil, fmt.Errorf("%v", parsed["description"])
	}
	result, _ := parsed["result"].(map[string]interface{})
	return result, nil
}

func telegramShortcutChatAllowed(config *domain.RemoteConfig, chatID int64) bool {
	for _, allowed := range config.TelegramAllowedChatIDs {
		if allowed == chatID {
			return true
		}
	}
	if config.TelegramChatID == "" {
		return false
	}
	configured, err := strconv.ParseInt(config.TelegramChatID, 10, 64)
	return err == nil && configured == chatID
}

func extractShortcutURLs(text string) []string {
	matches := shortcutURLPattern.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	urls := make([]string, 0, len(matches))
	for _, match := range matches {
		cleaned := strings.TrimRight(strings.TrimSpace(match), ".,;:!?)]}")
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		urls = append(urls, cleaned)
	}
	return urls
}
