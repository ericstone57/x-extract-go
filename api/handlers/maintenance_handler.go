package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yourusername/x-extract-go/internal/app"
)

// MaintenanceHandler handles Eagle and caption maintenance endpoints without
// routing them through DownloadManager.
type MaintenanceHandler struct {
	eagle    *app.EagleImporter
	captions *app.CaptionService
}

// NewMaintenanceHandler creates a handler for Eagle and caption operations.
func NewMaintenanceHandler(eagle *app.EagleImporter, captions *app.CaptionService) *MaintenanceHandler {
	return &MaintenanceHandler{
		eagle:    eagle,
		captions: captions,
	}
}

type dryRunRequest struct {
	DryRun    bool `json:"dry_run"`
	BatchSize int  `json:"batch_size"` // Eagle import only; 0 = eagle.batch_size
}

// bindDryRun reads an optional {"dry_run": bool} body. A body that is not
// valid is refused rather than read as a real run.
func bindDryRun(c *gin.Context) (dryRunRequest, bool) {
	var req dryRunRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "body must be {\"dry_run\": true|false}: " + err.Error()})
		return req, false
	}
	if req.BatchSize < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "batch_size cannot be negative"})
		return req, false
	}
	return req, true
}

// RefreshCaption handles POST /api/v1/downloads/:id/refresh-caption.
func (h *MaintenanceHandler) RefreshCaption(c *gin.Context) {
	if h.captions == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "caption service is unavailable"})
		return
	}
	result, err := h.captions.RefreshCaption(c.Request.Context(), c.Param("id"))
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
func (h *MaintenanceHandler) LinkEagleItems(c *gin.Context) {
	if h.eagle == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Eagle is not configured"})
		return
	}
	state, err := h.eagle.LinkEagleItems(c.Request.Context(), c.Param("id"))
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

// ImportPendingToEagle handles POST /api/v1/eagle/import-pending. It
// imports completed tasks that were never imported into Eagle, and media
// files in the completed folder no task refers to (see
// app.EagleImporter.PendingImports); with {"dry_run": true} it only lists
// them, and "batch_size" sets the files per Eagle call. The request lasts
// as long as the imports do.
func (h *MaintenanceHandler) ImportPendingToEagle(c *gin.Context) {
	req, ok := bindDryRun(c)
	if !ok {
		return
	}
	if h.eagle == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Eagle is not configured"})
		return
	}
	result, err := h.eagle.ImportPending(c.Request.Context(), app.EagleBackfillOptions{DryRun: req.DryRun, BatchSize: req.BatchSize})
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}

// RepairTelegramCaptions handles POST /api/v1/maintenance/telegram-captions.
// It fills empty Telegram captions from the message cache; with
// {"dry_run": true} it only reports what it would change.
func (h *MaintenanceHandler) RepairTelegramCaptions(c *gin.Context) {
	req, ok := bindDryRun(c)
	if !ok {
		return
	}
	if h.captions == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "caption service is unavailable"})
		return
	}
	result, err := h.captions.RepairTelegramCaptions(req.DryRun)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
