package api

import (
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yourusername/x-extract-go/api/handlers"
	"github.com/yourusername/x-extract-go/api/middleware"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
	"github.com/yourusername/x-extract-go/pkg/logger"
	dashboard "github.com/yourusername/x-extract-go/web-dashboard"
)

// staticContentTypes maps file extension to MIME type for the embedded dashboard assets.
var staticContentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "application/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".svg":   "image/svg+xml",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".txt":   "text/plain; charset=utf-8",
}

// SetupRouterWithMultiLogger sets up the HTTP router with multi-logger support
func SetupRouterWithMultiLogger(
	queueMgr *app.QueueManager,
	downloadMgr *app.DownloadManager,
	logAdapter *logger.LoggerAdapter,
	logsDir string,
) *gin.Engine {
	defaultConfig := domain.DefaultConfig()
	return SetupRouterWithConfig(queueMgr, downloadMgr, logAdapter, logsDir, defaultConfig)
}

// SetupRouterWithConfig sets up the HTTP router with runtime configuration.
func SetupRouterWithConfig(
	queueMgr *app.QueueManager,
	downloadMgr *app.DownloadManager,
	logAdapter *logger.LoggerAdapter,
	logsDir string,
	config *domain.Config,
) *gin.Engine {
	// Set Gin mode
	gin.SetMode(gin.ReleaseMode)

	router := gin.New()

	// Middleware
	router.Use(middleware.Logger(logAdapter.GetSingleLogger()))
	router.Use(middleware.Recovery(logAdapter.GetSingleLogger()))
	router.Use(middleware.CORSWithOrigins(config.Remote.AllowedOrigins))

	// Health endpoints
	healthHandler := handlers.NewHealthHandler(queueMgr)
	router.GET("/health", healthHandler.Health)
	router.GET("/ready", healthHandler.Ready)

	// Apple Shortcuts can post Telegram Bot API-shaped requests here by changing
	// only the host from api.telegram.org to this server.
	telegramShortcutHandler := handlers.NewTelegramShortcutHandler(queueMgr, &config.Remote, logAdapter.GetSingleLogger())
	router.POST("/bot:token/sendMessage", telegramShortcutHandler.SendMessage)

	// API v1 routes
	v1 := router.Group("/api/v1")
	v1.Use(middleware.RemoteAuth(config.Remote))
	{
		// Download endpoints
		downloadHandler := handlers.NewDownloadHandler(queueMgr, downloadMgr, logAdapter.GetSingleLogger())
		fileHandler := handlers.NewFileHandler(
			queueMgr,
			&config.Remote,
			config.Download.CompletedDir(),
			config.Download.IncomingDir(),
			config.Eagle,
			logAdapter.GetSingleLogger(),
		)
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
			downloads.POST("/:id/refresh-caption", downloadHandler.RefreshCaption)
			downloads.POST("/:id/eagle-link", downloadHandler.LinkEagleItems)
			downloads.DELETE("/:id", downloadHandler.DeleteDownload)
		}

		// Bounded catalog endpoints keep history separate from file availability.
		catalogHandler := handlers.NewCatalogHandler(queueMgr.Catalog(), queueMgr.Platforms())
		v1.GET("/catalog/tasks", catalogHandler.Tasks)
		v1.GET("/catalog/files", catalogHandler.Files)
		thumbnailHandler := handlers.NewThumbnailHandler(queueMgr.Catalog(), eagle.NewClient(config.Eagle.APIEndpoint, config.Eagle.APIToken, &http.Client{Timeout: 5 * time.Second}), filepath.Join(config.Download.BaseDir, "cache", "eagle-thumbnails"))
		thumbnailHandler.SetLogger(logAdapter.GetSingleLogger())
		v1.GET("/catalog/files/:id/thumbnail", thumbnailHandler.Thumbnail)
		v1.POST("/catalog/tasks/:id/archive", catalogHandler.Archive)
		v1.POST("/catalog/files/:id/destinations", catalogHandler.Destination)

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
			c.JSON(404, gin.H{"error": "not found"})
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
		if strings.HasSuffix(filePath, "/") {
			filePath = strings.TrimSuffix(filePath, "/")
		}

		// For paths like /downloads, Next.js static export creates /downloads/index.html
		// Try the path with /index.html appended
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

// serveFile serves a file from the embedded filesystem with proper content type
func serveFile(c *gin.Context, dashboardFS fs.FS, filePath string) {
	// Read the file from the embedded filesystem
	file, err := dashboardFS.Open(filePath)
	if err != nil {
		c.String(404, "File not found: %v", err)
		return
	}
	defer file.Close()

	// Read the content
	content, err := io.ReadAll(file)
	if err != nil {
		c.String(500, "Failed to read file: %v", err)
		return
	}

	// Determine content type based on file extension
	ext := filepath.Ext(filePath)
	contentType, ok := staticContentTypes[ext]
	if !ok {
		contentType = "application/octet-stream"
	}
	c.Data(200, contentType, content)
}
