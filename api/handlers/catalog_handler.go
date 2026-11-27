package handlers

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yourusername/x-extract-go/internal/domain"
)

type CatalogHandler struct {
	repo      domain.CatalogRepository
	platforms []domain.Platform
}

// NewCatalogHandler serves task and file history. platforms are the values
// the platform filter accepts.
func NewCatalogHandler(repo domain.CatalogRepository, platforms []domain.Platform) *CatalogHandler {
	return &CatalogHandler{repo: repo, platforms: platforms}
}
func (h *CatalogHandler) query(c *gin.Context) (domain.CatalogQuery, bool) {
	q := domain.CatalogQuery{Search: strings.TrimSpace(c.Query("search")), Platform: c.Query("platform"), View: c.Query("view"), Cursor: c.Query("cursor"), TaskID: c.Query("task_id"), Limit: 50}
	if h.repo == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Download history is unavailable"})
		return q, false
	}
	if value := c.Query("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be between 1 and 100"})
			return q, false
		}
		q.Limit = n
	}
	if len([]rune(q.Search)) > 200 || len(q.Cursor) > 512 || len(q.TaskID) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "query is too long"})
		return q, false
	}
	if q.Platform != "" && !slices.Contains(h.platforms, domain.Platform(q.Platform)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown source"})
		return q, false
	}
	switch q.View {
	case "", "all", "active", "attention", "finished", "archived":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown view"})
		return q, false
	}
	return q, true
}
func (h *CatalogHandler) Tasks(c *gin.Context) {
	q, ok := h.query(c)
	if !ok {
		return
	}
	page, err := h.repo.QueryTasks(q)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Could not load tasks: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, page)
}
func (h *CatalogHandler) Files(c *gin.Context) {
	q, ok := h.query(c)
	if !ok {
		return
	}
	page, err := h.repo.QueryFiles(q)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Could not load file history: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, page)
}
func (h *CatalogHandler) Archive(c *gin.Context) {
	if h.repo == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "history unavailable"})
		return
	}
	var req struct {
		Archived *bool `json:"archived"`
	}
	if c.ShouldBindJSON(&req) != nil || req.Archived == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "archived is required"})
		return
	}
	if err := h.repo.SetArchived(c.Param("id"), *req.Archived); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Task visibility updated. File history retained."})
}
func (h *CatalogHandler) Destination(c *gin.Context) {
	if h.repo == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "history unavailable"})
		return
	}
	var req struct {
		Name       string `json:"name"`
		Location   string `json:"location"`
		ExternalID string `json:"external_id"`
	}
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid location"})
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Location = strings.TrimSpace(req.Location)
	if req.Name == "" || req.Location == "" || len(req.Name) > 120 || len(req.Location) > 2048 || len(req.ExternalID) > 256 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Provide a destination name and location"})
		return
	}
	err := h.repo.AddFileDestination(c.Param("id"), domain.FileDestination{Name: req.Name, Location: req.Location, ExternalID: req.ExternalID})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Could not record this location"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Location recorded. This does not move or verify the file."})
}
