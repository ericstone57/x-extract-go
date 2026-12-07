package api

import (
	"bytes"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yourusername/x-extract-go/api/handlers"
	"github.com/yourusername/x-extract-go/api/middleware"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
	dashboard "github.com/yourusername/x-extract-go/web-dashboard"
)

// RouterDeps holds the server-owned services wired into the HTTP router.
type RouterDeps struct {
	Queue         *app.QueueManager
	Downloads     *app.DownloadManager
	FileManifest  *app.FileManifestService
	Catalog       domain.CatalogRepository
	Eagle         *eagle.Client
	EagleImporter *app.EagleImporter
	Captions      *app.CaptionService
	Events        *events.Bus
	Config        *domain.Config
	Logger        *slog.Logger
}

// SetupRouter sets up the HTTP router with shared server dependencies.
func SetupRouter(deps RouterDeps) *gin.Engine {
	config := deps.Config
	log := deps.Logger
	queueMgr := deps.Queue
	downloadMgr := deps.Downloads
	logsDir := config.Download.LogsDir()

	// Set Gin mode
	gin.SetMode(gin.ReleaseMode)

	router := gin.New()

	// Middleware
	router.Use(middleware.Logger(log))
	router.Use(middleware.Recovery(log))
	router.Use(middleware.CORSWithOrigins(config.Remote.AllowedOrigins))

	// Health endpoints
	healthHandler := handlers.NewHealthHandler(queueMgr)
	router.GET("/health", healthHandler.Health)
	router.GET("/ready", healthHandler.Ready)

	// Apple Shortcuts can post Telegram Bot API-shaped requests here by changing
	// only the host from api.telegram.org to this server.
	telegramShortcutHandler := handlers.NewTelegramShortcutHandler(queueMgr, &config.Remote, log)
	router.POST("/bot:token/sendMessage", telegramShortcutHandler.SendMessage)

	// API v1 routes
	v1 := router.Group("/api/v1")
	v1.Use(middleware.RemoteAuth(config.Remote))
	{
		// Download endpoints
		downloadHandler := handlers.NewDownloadHandler(queueMgr, downloadMgr, log)
		maintenanceHandler := handlers.NewMaintenanceHandler(deps.EagleImporter, deps.Captions)
		fileHandler := handlers.NewFileHandler(queueMgr, deps.FileManifest, &config.Remote, log)
		logHandler := handlers.NewLogHandler(logsDir)
		downloads := v1.Group("/downloads")
		{
			downloads.POST("", downloadHandler.AddDownload)
			downloads.GET("", downloadHandler.ListDownloads)
			downloads.GET("/stats", downloadHandler.GetStats)
			downloads.GET("/:id", downloadHandler.GetDownload)
			downloads.GET("/:id/progress", logHandler.GetDownloadProgress)
			downloads.GET("/:id/logs", logHandler.GetDownloadLog)
			downloads.GET("/:id/files", fileHandler.ListFiles)
			downloads.GET("/:id/files/:file_id/preview", fileHandler.PreviewFile)
			downloads.GET("/:id/files/:file_id/download", fileHandler.DownloadFile)
			downloads.POST("/:id/send", fileHandler.SendFiles)
			downloads.POST("/:id/cancel", downloadHandler.CancelDownload)
			downloads.POST("/:id/retry", downloadHandler.RetryDownload)
			downloads.POST("/:id/refresh-caption", maintenanceHandler.RefreshCaption)
			downloads.POST("/:id/eagle-link", maintenanceHandler.LinkEagleItems)
			downloads.DELETE("/:id", downloadHandler.DeleteDownload)
		}

		// Bounded catalog endpoints keep history separate from file availability.
		catalogHandler := handlers.NewCatalogHandler(deps.Catalog, queueMgr.Platforms())
		v1.GET("/catalog/tasks", catalogHandler.Tasks)
		v1.GET("/catalog/files", catalogHandler.Files)
		thumbnailHandler := handlers.NewThumbnailHandler(deps.Catalog, deps.Eagle, filepath.Join(config.Download.BaseDir, "cache", "eagle-thumbnails"))
		thumbnailHandler.SetLogger(log)
		v1.GET("/catalog/files/:id/thumbnail", thumbnailHandler.Thumbnail)
		v1.POST("/catalog/tasks/:id/archive", catalogHandler.Archive)
		v1.POST("/catalog/files/:id/destinations", catalogHandler.Destination)

		// Maintenance jobs, run by the CLI (x-extract eagle-import, regenerate-metadata).
		v1.POST("/eagle/import-pending", maintenanceHandler.ImportPendingToEagle)
		v1.POST("/maintenance/telegram-captions", maintenanceHandler.RepairTelegramCaptions)

		// Task changes as server-sent events, so the dashboard need not poll.
		v1.GET("/events", handlers.NewEventsHandler(deps.Events).Stream)

		// Log endpoints
		logs := v1.Group("/logs")
		{
			logs.GET("/categories", logHandler.GetCategories)
			logs.GET("/:category", logHandler.GetLogs)
			logs.GET("/:category/search", logHandler.SearchLogs)
			logs.GET("/:category/export", logHandler.ExportLogs)
		}
	}

	// Serve embedded Next.js dashboard
	dashboardFS := dashboard.GetDashboardFS()

	// Serve static assets from _next directory
	router.GET("/_next/*filepath", func(c *gin.Context) {
		filePath := strings.TrimPrefix(c.Request.URL.Path, "/")
		serveFile(c, dashboardFS, filePath)
	})

	// Explicitly handle root path
	router.GET("/", func(c *gin.Context) {
		serveIndexHTML(c, dashboardFS)
	})

	// Serve all other routes with SPA routing
	router.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path

		// Don't serve dashboard for API routes
		if strings.HasPrefix(path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}

		// Remove leading slash for filesystem lookup
		filePath := strings.TrimPrefix(path, "/")

		// Root path
		if filePath == "" {
			serveIndexHTML(c, dashboardFS)
			return
		}

		// Remove trailing slash
		filePath = strings.TrimSuffix(filePath, "/")

		// For paths like /downloads, Next.js static export creates /downloads/index.html
		pathWithIndex := filePath + "/index.html"
		if _, err := fs.Stat(dashboardFS, pathWithIndex); err == nil {
			serveFile(c, dashboardFS, pathWithIndex)
			return
		}

		// Try the exact path
		if _, err := fs.Stat(dashboardFS, filePath); err == nil {
			serveFile(c, dashboardFS, filePath)
			return
		}

		// Fallback to index.html for client-side routing
		serveIndexHTML(c, dashboardFS)
	})

	return router
}

// serveIndexHTML serves the index.html file from the embedded filesystem
func serveIndexHTML(c *gin.Context, dashboardFS fs.FS) {
	serveFile(c, dashboardFS, "index.html")
}

// serveFile serves a file from the embedded filesystem using http.ServeContent.
func serveFile(c *gin.Context, dashboardFS fs.FS, filePath string) {
	file, err := dashboardFS.Open(filePath)
	if err != nil {
		c.String(http.StatusNotFound, "File not found: %v", err)
		return
	}
	defer file.Close()

	var modTime time.Time
	if info, err := file.Stat(); err == nil {
		modTime = info.ModTime()
	}
	if seeker, ok := file.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, filepath.Base(filePath), modTime, seeker)
		return
	}
	content, err := io.ReadAll(file)
	if err != nil {
		c.String(http.StatusInternalServerError, "Failed to read file: %v", err)
		return
	}
	http.ServeContent(c.Writer, c.Request, filepath.Base(filePath), modTime, bytes.NewReader(content))
}
