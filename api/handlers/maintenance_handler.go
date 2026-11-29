package handlers

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

type dryRunRequest struct {
	DryRun bool `json:"dry_run"`
}

// bindDryRun reads an optional {"dry_run": bool} body. A body that is not
// valid is refused rather than read as a real run.
func bindDryRun(c *gin.Context) (dryRunRequest, bool) {
	var req dryRunRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "body must be {\"dry_run\": true|false}: " + err.Error()})
		return req, false
	}
	return req, true
}

// ImportPendingToEagle handles POST /api/v1/eagle/import-pending. It
// imports completed tasks that were never imported into Eagle (see
// app.EagleImporter.PendingImports); with {"dry_run": true} it only lists
// them. The request lasts as long as the imports do.
func (h *DownloadHandler) ImportPendingToEagle(c *gin.Context) {
	req, ok := bindDryRun(c)
	if !ok {
		return
	}
	result, err := h.downloadMgr.ImportPendingToEagle(c.Request.Context(), req.DryRun)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}

// RepairTelegramCaptions handles POST /api/v1/maintenance/telegram-captions.
// It fills empty Telegram captions from the message cache; with
// {"dry_run": true} it only reports what it would change.
func (h *DownloadHandler) RepairTelegramCaptions(c *gin.Context) {
	req, ok := bindDryRun(c)
	if !ok {
		return
	}
	result, err := h.downloadMgr.RepairTelegramCaptions(req.DryRun)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
