package handlers

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// LogHandler handles log-related requests
type LogHandler struct {
	logReader *logger.LogReader
}

// NewLogHandler creates a new log handler
func NewLogHandler(logsDir string) *LogHandler {
	return &LogHandler{
		logReader: logger.NewLogReader(logsDir),
	}
}

// logCategories lists the daily log files the API may read (all JSON). A
// task's own tool output is in its dl-<id>.log, served by GET
// /downloads/:id/logs.
var logCategories = []string{"app", "queue", "error"}

// logCategory validates a category path parameter, replying 400 if unknown.
func logCategory(c *gin.Context, name string) (logger.LogCategory, bool) {
	for _, known := range logCategories {
		if name == known {
			return logger.LogCategory(name), true
		}
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": "invalid category"})
	return "", false
}

// GetLogs handles GET /api/v1/logs/:category
func (h *LogHandler) GetLogs(c *gin.Context) {
	categoryStr := c.Param("category")

	category, ok := logCategory(c, categoryStr)
	if !ok {
		return
	}

	// Get query parameters
	limitStr := c.DefaultQuery("limit", "100")
	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit < 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000 // Max limit
	}

	dateStr := c.Query("date")
	var date time.Time
	if dateStr != "" {
		date, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid date format, use YYYY-MM-DD"})
			return
		}
	} else {
		date = time.Now()
	}

	// Read logs
	entries, err := h.logReader.ReadLogs(category, date, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read logs"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"category": category,
		"date":     date.Format("2006-01-02"),
		"count":    len(entries),
		"entries":  entries,
	})
}

// SearchLogs handles GET /api/v1/logs/:category/search
func (h *LogHandler) SearchLogs(c *gin.Context) {
	category, ok := logCategory(c, c.Param("category"))
	if !ok {
		return
	}

	query := c.Query("q")
	if query == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "query parameter 'q' is required"})
		return
	}

	limitStr := c.DefaultQuery("limit", "100")
	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit < 0 {
		limit = 100
	}

	dateStr := c.Query("date")
	var date time.Time
	if dateStr != "" {
		date, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid date format"})
			return
		}
	} else {
		date = time.Now()
	}

	// Search logs
	entries, err := h.logReader.SearchLogs(category, date, query, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to search logs"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"category": category,
		"query":    query,
		"count":    len(entries),
		"entries":  entries,
	})
}

// GetCategories handles GET /api/v1/logs/categories
func (h *LogHandler) GetCategories(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"categories": logCategories})
}

// GetDownloadProgress handles GET /api/v1/downloads/:id/progress
// Returns structured progress fields parsed from the per-download log file.
func (h *LogHandler) GetDownloadProgress(c *gin.Context) {
	downloadID := c.Param("id")
	if downloadID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing download id"})
		return
	}

	progress, err := h.logReader.GetDownloadProgress(downloadID)
	if err != nil {
		if errors.Is(err, logger.ErrInvalidDownloadID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid download id"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read progress"})
		return
	}

	if progress == nil {
		c.JSON(http.StatusOK, gin.H{"id": downloadID})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":         downloadID,
		"percent":    progress.Percent,
		"downloaded": progress.Downloaded,
		"speed":      progress.Speed,
		"eta":        progress.ETA,
		"elapsed":    progress.Elapsed,
		"files":      progress.Files,
		"message":    progress.Message,
	})
}

// GetDownloadLog handles GET /api/v1/downloads/:id/logs
// It returns the raw per-download log file as text/plain for browser log viewers.
func (h *LogHandler) GetDownloadLog(c *gin.Context) {
	downloadID := c.Param("id")
	if downloadID == "" {
		c.String(http.StatusBadRequest, "missing download id")
		return
	}

	logPath, err := h.logReader.GetDownloadLogPath(downloadID)
	if err != nil {
		if errors.Is(err, logger.ErrInvalidDownloadID) {
			c.String(http.StatusBadRequest, "invalid download id")
			return
		}
		c.String(http.StatusInternalServerError, "failed to resolve log path")
		return
	}

	if _, err := os.Stat(logPath); err != nil {
		if os.IsNotExist(err) {
			c.Header("Cache-Control", "no-store")
			c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte("No log file has been written for this download yet.\n"))
			return
		}
		c.String(http.StatusInternalServerError, "failed to read log file")
		return
	}

	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.File(logPath)
}

// ExportLogs handles GET /api/v1/logs/:category/export
func (h *LogHandler) ExportLogs(c *gin.Context) {
	category, ok := logCategory(c, c.Param("category"))
	if !ok {
		return
	}

	dateStr := c.Query("date")
	var date time.Time
	var err error
	if dateStr != "" {
		date, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid date format"})
			return
		}
	} else {
		date = time.Now()
	}

	// Get log file path
	logPath := h.logReader.GetLogPath(category, date)

	// Set headers for download
	filename := string(category) + "-" + date.Format("20060102") + ".log"
	c.Header("Content-Description", "File Transfer")
	c.Header("Content-Disposition", "attachment; filename="+filename)
	c.Header("Content-Type", "application/octet-stream")

	c.File(logPath)
}
