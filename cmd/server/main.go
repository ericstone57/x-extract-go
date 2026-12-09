package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/yourusername/x-extract-go/api"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/bot"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/infrastructure/binmanager"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

var serverMode = flag.Bool("server-mode", false, "Internal flag: run in server mode (called by daemon)")
var noExit = flag.Bool("no-exit", false, "Disable auto-exit when queue is empty (for LaunchAgent / always-on service use)")

func main() {
	flag.Parse()

	// If not in server mode, run as daemon
	if !*serverMode {
		startAsDaemon()
		return
	}

	// Run as server (called by daemon)
	runServer()
}

// startAsDaemon forks the current process and runs the server in background
func startAsDaemon() {
	// Get the executable path
	execPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to get executable path: %v\n", err)
		os.Exit(1)
	}

	// Get current working directory
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "/"
	}

	// Fork the process
	args := []string{"-server-mode"}
	if *noExit {
		args = append(args, "-no-exit")
	}
	cmd := exec.Command(execPath, args...)
	cmd.Dir = cwd
	cmd.Env = os.Environ()

	// Detach from parent process
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true, // Create new session
	}

	// Redirect output to /dev/null
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to open /dev/null: %v\n", err)
		os.Exit(1)
	}
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull

	// Start the child process
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start daemon: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Server started as daemon (PID: %d)\n", cmd.Process.Pid)
	os.Exit(0)
}

func runServer() {
	// Load configuration from default location (~/.config/x-extract-go/config.yaml)
	config, err := app.LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	// Create logs directory
	if err := os.MkdirAll(config.Download.LogsDir(), 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create logs directory: %v\n", err)
		os.Exit(1)
	}

	// Initialize multi-logger (daily app, queue and error logs)
	multiLog, err := logger.NewMultiLogger(logger.MultiLoggerConfig{
		Level:   config.Logging.Level,
		LogsDir: config.Download.LogsDir(),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
	defer multiLog.Close()

	log := multiLog.App()

	// --no-exit (passed by the LaunchAgent) overrides the config value.
	// The relay must keep polling the hosted queue while the local one is idle.
	if *noExit || config.Relay.Enabled {
		config.Queue.AutoExitOnEmpty = false
	}

	log.Info("Starting X-Extract server",
		slog.String("version", "1.0.0"),
		slog.String("host", config.Server.Host),
		slog.Int("port", config.Server.Port),
		slog.Bool("remote_enabled", config.Remote.Enabled),
		slog.Bool("telegram_bot_enabled", config.Remote.TelegramBotEnabled),
		slog.Bool("auto_exit_on_empty", config.Queue.AutoExitOnEmpty),
		slog.Bool("telegram_takeout", config.Telegram.Takeout),
		slog.String("telegram_profile", config.Telegram.Profile))

	// Create directories
	if err := createDirectories(config); err != nil {
		fatal(log, "Failed to create directories", slog.Any("error", err))
	}

	// Initialize repository
	repo, err := infrastructure.NewSQLiteDownloadRepository(config.Queue.DatabasePath)
	if err != nil {
		fatal(log, "Failed to initialize repository", slog.Any("error", err))
	}
	defer repo.Close()
	repo.ImportedSubdir = config.Eagle.ImportedSubdir

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Every committed task change is published here; the dashboard stream,
	// the Telegram panel and desktop notifications follow it.
	bus := events.NewBus()
	repo.Events = bus
	go infrastructure.NewNotificationService(&config.Notification, log).Watch(ctx, bus)

	// External tools run from x-extract's own tools folder, never from PATH.
	binDir := config.Download.BinDirectory()
	autoInstall := config.Download.AutoInstall
	resolveTool(log, binmanager.YTDLP, &config.Twitter.YTDLPBinary, binDir, config.Download.YTDLPVersion, autoInstall)
	resolveTool(log, binmanager.TDL, &config.Telegram.TDLBinary, binDir, config.Download.TDLVersion, autoInstall)
	resolveTool(log, binmanager.GalleryDL, &config.GalleryDL.GalleryDLBinary, binDir, config.Download.GalleryDLVersion, autoInstall)
	resolveTool(log, binmanager.FFmpeg, nil, binDir, "latest", autoInstall)

	// Every platform plugin is registered in app.NewSources.
	sources := app.NewSources(config, repo, multiLog)

	// Shared Eagle API client and file manifest service (one connection pool
	// and one mounted-volume lookup slot across HTTP, bot and Eagle import).
	eagleClient := eagle.NewClient(config.Eagle.APIEndpoint, config.Eagle.APIToken, &http.Client{Timeout: 30 * time.Second})
	fileManifest := app.NewFileManifestService(config.Download.CompletedDir(), config.Download.IncomingDir())
	fileManifest.ImportedSubdir = config.Eagle.ImportedSubdir
	fileManifest.SetEagleClient(eagleClient)

	// Initialize download manager
	downloadMgr := app.NewDownloadManager(repo, sources, &config.Download, log)
	eagleImporter := app.NewEagleImporter(
		repo,
		&config.Eagle,
		config.Download.CompletedDir(),
		config.Download.IncomingDir(),
		config.Download.LogsDir(),
		log,
	)
	eagleImporter.SetSharedClients(eagleClient, fileManifest)
	// Sinks receive every completed task, in this order.
	if config.Eagle.AutoImport {
		downloadMgr.AddSink(eagleImporter)
		log.Info("Eagle auto-import enabled", slog.String("api_endpoint", config.Eagle.APIEndpoint))
	}
	captionSvc := app.NewCaptionService(repo, repo, sources, downloadMgr, eagleImporter, config.Download.CompletedDir())

	// Initialize queue manager
	queueMgr := app.NewQueueManager(repo, downloadMgr, sources, &config.Queue, multiLog, config.Download.CompletedDir(), bus)
	queueMgr.SetSkipCompletedDirDedup(config.Download.SkipCompletedDirDedup)
	queueMgr.ImportedSubdir = config.Eagle.ImportedSubdir

	// Start queue manager
	if config.Download.AutoStartWorkers {
		if err := queueMgr.Start(ctx); err != nil {
			fatal(log, "Failed to start queue manager", slog.Any("error", err))
		}
	}

	if config.Relay.Enabled {
		worker := config.Relay.WorkerName
		if worker == "" {
			worker, _ = os.Hostname()
		}
		go app.NewRelay(&config.Relay, worker, queueMgr, downloadMgr, repo, bus, log).Run(ctx)
	}

	var botDone chan struct{}
	if config.Remote.TelegramBotEnabled {
		telegramBot, err := bot.NewController(&config.Remote, queueMgr, downloadMgr, fileManifest, repo, bus, log)
		if err != nil {
			fatal(log, "Failed to initialize Telegram remote-control bot", slog.Any("error", err))
		}
		telegramBot.SetLogReader(logger.NewLogReader(config.Download.LogsDir()))
		botDone = make(chan struct{})
		go func() {
			defer close(botDone)
			if err := telegramBot.Run(ctx); err != nil && err != context.Canceled {
				log.Error("Telegram remote-control bot stopped", slog.Any("error", err))
			}
		}()
	}

	// Setup HTTP router
	router := api.SetupRouter(api.RouterDeps{
		Queue:         queueMgr,
		Downloads:     downloadMgr,
		FileManifest:  fileManifest,
		Catalog:       repo,
		Eagle:         eagleClient,
		EagleImporter: eagleImporter,
		Captions:      captionSvc,
		Events:        bus,
		Config:        config,
		Logger:        log,
	})

	// Create HTTP server
	addr := fmt.Sprintf("%s:%d", config.Server.Host, config.Server.Port)
	server := &http.Server{
		Addr:    addr,
		Handler: router,
		// Requests share ctx, so shutdown also ends long-lived event streams.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	// Start server in goroutine
	go func() {
		log.Info("HTTP server listening", slog.String("addr", addr))
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fatal(log, "Failed to start server", slog.Any("error", err))
		}
	}()

	// Wait for interrupt signal OR auto-exit from queue manager
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	select {
	case <-quit:
		log.Info("Received shutdown signal")
	case <-queueMgr.WaitForExit():
		log.Info("Queue manager triggered auto-exit (all downloads complete)")
	}

	log.Info("Shutting down server...")

	// Graceful shutdown
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	// Stop running downloads (their tasks stay processing and are requeued
	// at the next start), the relay, the bot and open event streams, then
	// wait for the queue loops to return.
	cancel()
	if err := queueMgr.Stop(); err != nil {
		log.Error("Error stopping queue manager", slog.Any("error", err))
	}
	if err := downloadMgr.WaitForSinks(shutdownCtx); err != nil {
		log.Warn("Timed out waiting for background deliveries to finish", slog.Int("in_flight", downloadMgr.InFlightSinks()), slog.Any("error", err))
	}
	if botDone != nil {
		select {
		case <-botDone:
		case <-shutdownCtx.Done():
			log.Warn("Timed out waiting for Telegram bot handlers to exit")
		}
	}

	// Shutdown HTTP server
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("Server forced to shutdown", slog.Any("error", err))
	}

	log.Info("Server exited")
}

// fatal logs the failure and exits; the log is the only place a launchd
// service's startup errors are visible.
func fatal(log *slog.Logger, msg string, args ...any) {
	log.Error(msg, args...)
	os.Exit(1)
}

func createDirectories(config *domain.Config) error {
	// Create all required subdirectories
	dirs := []string{
		config.Download.BaseDir,
		config.Download.CompletedDir(),
		config.Download.IncomingDir(),
		config.Download.CookiesDir(),
		config.Download.LogsDir(),
		config.Download.ConfigDir(),
		filepath.Join(config.Download.CookiesDir(), "x.com"),
		filepath.Join(config.Download.CookiesDir(), "threads.com"),
		config.Telegram.StoragePath, // cookies/telegram (storage_path is a directory; profile is a file inside it)
	}

	for _, dir := range dirs {
		// Skip empty paths (may be optional paths not configured)
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	return nil
}

// resolveTool installs a managed tool when it is missing (or a pinned
// version is not installed) and auto-install is on, then points
// *binaryPath at the program to run. binaryPath is nil for tools the
// config has no setting for (ffmpeg, which yt-dlp and gallery-dl find
// through the tools folder on their PATH).
func resolveTool(log *slog.Logger, name string, binaryPath *string, binDir, version string, autoInstall bool) {
	override := binaryPath != nil && binmanager.IsOverride(name, *binaryPath)
	if autoInstall && !override {
		if st, installed, err := binmanager.Ensure(name, version, binDir); err != nil {
			log.Warn("Could not install external tool", slog.String("tool", name), slog.Any("error", err))
		} else if installed {
			log.Info("Installed external tool", slog.String("tool", name), slog.String("version", st.Version))
		}
	}
	configured := ""
	if binaryPath != nil {
		configured = *binaryPath
	}
	resolved, err := binmanager.Resolve(name, configured, binDir)
	if err != nil {
		log.Warn("External tool not available", slog.String("tool", name), slog.Any("error", err))
		return
	}
	if binaryPath != nil {
		*binaryPath = resolved
	}
	log.Info("Resolved external tool", slog.String("tool", name), slog.String("path", resolved))
}
