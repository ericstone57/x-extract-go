package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type dryRunRequest struct {
	DryRun bool `json:"dry_run"`
}

// ImportPendingToEagle handles POST /api/v1/eagle/import-pending. It
// imports completed tasks that were never imported into Eagle (see
// app.EagleImporter.PendingImports); with {"dry_run": true} it only lists
// them. The request lasts as long as the imports do.
func (h *DownloadHandler) ImportPendingToEagle(c *gin.Context) {
	var req dryRunRequest
	_ = c.ShouldBindJSON(&req) // an empty body means a real run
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
	var req dryRunRequest
	_ = c.ShouldBindJSON(&req)
	result, err := h.downloadMgr.RepairTelegramCaptions(req.DryRun)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
