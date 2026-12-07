package handlers

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/telegrambot"
)

// FileHandler serves completed download files through scoped remote endpoints.
type FileHandler struct {
	queueMgr     *app.QueueManager
	fileManifest *app.FileManifestService
	remoteConfig *domain.RemoteConfig
	telegramAPI  *telegrambot.Client
	logger       *slog.Logger
}

// NewFileHandler creates a new file handler.
func NewFileHandler(
	queueMgr *app.QueueManager,
	remoteConfig *domain.RemoteConfig,
	completedDir string,
	incomingDir string,
	eagleConfig domain.EagleConfig,
	logger *slog.Logger,
) *FileHandler {
	fileManifest := app.NewFileManifestService(completedDir, incomingDir)
	fileManifest.ImportedSubdir = eagleConfig.ImportedSubdir
	fileManifest.SetEagleAPI(eagleConfig.APIEndpoint, eagleConfig.APIToken)
	var tg *telegrambot.Client
	if remoteConfig != nil {
		tg = telegrambot.NewClient(remoteConfig.TelegramBotToken, &http.Client{Timeout: 5 * time.Minute})
	}
	return &FileHandler{
		queueMgr:     queueMgr,
		fileManifest: fileManifest,
		remoteConfig: remoteConfig,
		telegramAPI:  tg,
		logger:       logger,
	}
}

// ListFiles handles GET /api/v1/downloads/:id/files.
func (h *FileHandler) ListFiles(c *gin.Context) {
	download, files, ok := h.resolveDownloadFiles(c)
	if !ok {
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"download_id": download.ID,
		"files":       files,
	})
}

// PreviewFile handles GET /api/v1/downloads/:id/files/:file_id/preview.
func (h *FileHandler) PreviewFile(c *gin.Context) {
	file, ok := h.resolveFile(c)
	if !ok {
		return
	}
	if !file.Previewable {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": "file is not previewable"})
		return
	}
	if h.remoteConfig.MaxPreviewSize > 0 && file.Size > h.remoteConfig.MaxPreviewSize {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "file is too large to preview"})
		return
	}

	c.Header("Content-Type", file.ContentType)
	c.File(file.Path)
}

// DownloadFile handles GET /api/v1/downloads/:id/files/:file_id/download.
func (h *FileHandler) DownloadFile(c *gin.Context) {
	file, ok := h.resolveFile(c)
	if !ok {
		return
	}
	c.FileAttachment(file.Path, file.Name)
}

// SendFilesRequest represents a request to deliver downloaded files.
type SendFilesRequest struct {
	FileIDs []string `json:"file_ids,omitempty"`
}

// SendFiles handles POST /api/v1/downloads/:id/send.
func (h *FileHandler) SendFiles(c *gin.Context) {
	_, files, ok := h.resolveDownloadFiles(c)
	if !ok {
		return
	}

	var req SendFilesRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && err != io.EOF {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	selected := selectFiles(files, req.FileIDs)
	if len(selected) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no matching files to send"})
		return
	}

	switch h.remoteConfig.SendProvider {
	case "telegram":
		sent, err := h.sendFilesToTelegram(c.Request.Context(), selected)
		if err != nil {
			if h.logger != nil {
				h.logger.Error("Failed to send files", slog.Any("error", err))
			}
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "sent": sent})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "files sent", "sent": sent})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "remote sender is not configured"})
	}
}

func (h *FileHandler) resolveDownloadFiles(c *gin.Context) (*domain.Download, []domain.DownloadFile, bool) {
	id := c.Param("id")
	download, err := h.queueMgr.GetDownload(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "download not found"})
		return nil, nil, false
	}
	if download.Status != domain.StatusCompleted {
		c.JSON(http.StatusBadRequest, gin.H{"error": "download is not completed"})
		return nil, nil, false
	}

	files, err := h.fileManifest.Build(download)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return nil, nil, false
	}
	if len(files) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no downloaded files found"})
		return nil, nil, false
	}
	return download, files, true
}

func (h *FileHandler) resolveFile(c *gin.Context) (domain.DownloadFile, bool) {
	_, files, ok := h.resolveDownloadFiles(c)
	if !ok {
		return domain.DownloadFile{}, false
	}

	fileID := c.Param("file_id")
	for _, file := range files {
		if file.ID == fileID {
			return file, true
		}
	}

	c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
	return domain.DownloadFile{}, false
}

func selectFiles(files []domain.DownloadFile, ids []string) []domain.DownloadFile {
	if len(ids) == 0 {
		return files
	}

	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}

	selected := make([]domain.DownloadFile, 0, len(ids))
	for _, file := range files {
		if wanted[file.ID] {
			selected = append(selected, file)
		}
	}
	return selected
}

// sendChatID is where the dashboard's send action delivers files:
// remote.telegram_chat_id, or else the first of telegram_allowed_chat_ids
// (startup validation accepts either).
func (h *FileHandler) sendChatID() string {
	if h.remoteConfig.TelegramChatID != "" {
		return h.remoteConfig.TelegramChatID
	}
	if len(h.remoteConfig.TelegramAllowedChatIDs) > 0 {
		return strconv.FormatInt(h.remoteConfig.TelegramAllowedChatIDs[0], 10)
	}
	return ""
}

func (h *FileHandler) sendFilesToTelegram(ctx context.Context, files []domain.DownloadFile) (int, error) {
	if h.remoteConfig.TelegramBotToken == "" || h.sendChatID() == "" {
		return 0, fmt.Errorf("telegram sender is not configured")
	}

	sent := 0
	for _, file := range files {
		if h.remoteConfig.SendMaxFileSize > 0 && file.Size > h.remoteConfig.SendMaxFileSize {
			return sent, fmt.Errorf("file exceeds send limit: %s", file.Name)
		}
		if err := h.sendTelegramDocument(ctx, file); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

func (h *FileHandler) sendTelegramDocument(ctx context.Context, file domain.DownloadFile) error {
	client := h.telegramAPI
	if client == nil {
		client = telegrambot.NewClient(h.remoteConfig.TelegramBotToken, &http.Client{Timeout: 5 * time.Minute})
	}
	if err := client.SendDocument(ctx, telegrambot.DocumentRequest{
		ChatID:   h.sendChatID(),
		FilePath: file.Path,
		FileName: file.Name,
		Caption:  file.Name,
	}); err != nil {
		return fmt.Errorf("telegram send failed: %w", err)
	}
	return nil
}
