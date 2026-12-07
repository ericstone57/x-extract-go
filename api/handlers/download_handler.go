package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
)

// DownloadHandler handles download-related HTTP requests
type DownloadHandler struct {
	queueMgr    *app.QueueManager
	downloadMgr *app.DownloadManager
	logger      *slog.Logger
}

// NewDownloadHandler creates a new download handler
func NewDownloadHandler(queueMgr *app.QueueManager, downloadMgr *app.DownloadManager, logger *slog.Logger) *DownloadHandler {
	return &DownloadHandler{
		queueMgr:    queueMgr,
		downloadMgr: downloadMgr,
		logger:      logger,
	}
}

// AddDownloadRequest represents a request to add a download
type AddDownloadRequest struct {
	URL      string `json:"url" binding:"required"`
	Platform string `json:"platform,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Filters  string `json:"filters,omitempty"`
}

// AddDownload handles POST /api/downloads
func (h *DownloadHandler) AddDownload(c *gin.Context) {
	var req AddDownloadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	download, err := h.queueMgr.Submit(app.SubmitRequest{
		URL:      req.URL,
		Platform: domain.Platform(req.Platform),
		Mode:     domain.DownloadMode(req.Mode),
		Filters:  req.Filters,
	})
	if errors.Is(err, app.ErrInvalidLink) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		h.logger.Error("Failed to add download", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, download)
}

// GetDownload handles GET /api/downloads/:id
func (h *DownloadHandler) GetDownload(c *gin.Context) {
	id := c.Param("id")

	download, err := h.queueMgr.GetDownload(id)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "download not found"})
			return
		}
		h.logger.Error("Failed to load download", slog.String("id", id), slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Inspectors load activity separately; retain the legacy response by default.
	if c.Query("include_log") == "false" {
		summary := *download
		summary.ProcessLog = ""
		c.JSON(http.StatusOK, &summary)
		return
	}
	c.JSON(http.StatusOK, download)
}

// ListDownloads handles GET /api/downloads
func (h *DownloadHandler) ListDownloads(c *gin.Context) {
	filter := domain.DownloadFilter{
		Status:   domain.DownloadStatus(c.Query("status")),
		Platform: domain.Platform(c.Query("platform")),
	}

	downloads, err := h.queueMgr.ListDownloads(filter)
	if err != nil {
		h.logger.Error("Failed to list downloads", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, downloads)
}

// GetStats handles GET /api/downloads/stats
func (h *DownloadHandler) GetStats(c *gin.Context) {
	stats, err := h.queueMgr.GetStats()
	if err != nil {
		h.logger.Error("Failed to get stats", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, stats)
}

// writeTaskActionError maps domain task errors to appropriate HTTP status codes.
func (h *DownloadHandler) writeTaskActionError(c *gin.Context, action, id string, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, domain.ErrInvalidState):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		h.logger.Error("Failed to "+action+" download", slog.String("id", id), slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

// CancelDownload handles POST /api/downloads/:id/cancel
func (h *DownloadHandler) CancelDownload(c *gin.Context) {
	id := c.Param("id")

	if err := h.downloadMgr.CancelDownload(id); err != nil {
		h.writeTaskActionError(c, "cancel", id, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "download cancelled"})
}

// RetryDownload handles POST /api/downloads/:id/retry
func (h *DownloadHandler) RetryDownload(c *gin.Context) {
	id := c.Param("id")

	if err := h.downloadMgr.RetryDownload(c.Request.Context(), id); err != nil {
		h.writeTaskActionError(c, "retry", id, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "download queued for retry"})
}

// DeleteDownload handles DELETE /api/downloads/:id
func (h *DownloadHandler) DeleteDownload(c *gin.Context) {
	id := c.Param("id")

	if err := h.queueMgr.DeleteDownload(id); err != nil {
		h.writeTaskActionError(c, "delete", id, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "download deleted"})
}

// RefreshCaption handles POST /api/v1/downloads/:id/refresh-caption.
func (h *DownloadHandler) RefreshCaption(c *gin.Context) {
	result, err := h.downloadMgr.RefreshCaption(c.Request.Context(), c.Param("id"))
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, app.ErrCaptionTaskNotFound):
			status = http.StatusNotFound
		case errors.Is(err, app.ErrCaptionTaskIneligible):
			status = http.StatusBadRequest
		case errors.Is(err, app.ErrCaptionRefreshBusy), errors.Is(err, app.ErrCaptionEagleBusy):
			status = http.StatusConflict
		case errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		}
		c.JSON(status, gin.H{"error": err.Error(), "result": result})
		return
	}
	c.JSON(http.StatusOK, result)
}

// LinkEagleItems verifies and saves existing Eagle associations without importing.
func (h *DownloadHandler) LinkEagleItems(c *gin.Context) {
	state, err := h.downloadMgr.LinkEagleItems(c.Request.Context(), c.Param("id"))
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, app.ErrCaptionTaskNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, app.ErrCaptionEagleBusy) {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Eagle items linked and verified.", "eagle": state})
}
