package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// LogCategory represents different log categories
type LogCategory string

const (
	CategoryApp   LogCategory = "app"   // General application log at the configured level (JSON)
	CategoryQueue LogCategory = "queue" // Queue lifecycle events (JSON)
	CategoryError LogCategory = "error" // Application errors only (JSON)
)

// MultiLogger writes each category to its own daily JSON file in LogsDir,
// one slog record per line. Raw download output (stdout/stderr from
// yt-dlp/tdl) is written by the downloaders directly, not through this
// logger.
type MultiLogger struct {
	app, queue, errs *slog.Logger
	files            []*dailyFile
	config           MultiLoggerConfig
}

// MultiLoggerConfig contains configuration for multi-output logging
type MultiLoggerConfig struct {
	Level   string // debug, info, warn, error
	LogsDir string // Directory for log files
}

// NewMultiLogger creates a new multi-output logger
func NewMultiLogger(config MultiLoggerConfig) (*MultiLogger, error) {
	if config.LogsDir == "" {
		return nil, fmt.Errorf("logs_dir must be specified")
	}
	if err := os.MkdirAll(config.LogsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create logs directory: %w", err)
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(config.Level))); err != nil {
		level = slog.LevelInfo
	}

	ml := &MultiLogger{config: config}
	errs := ml.handler(CategoryError, slog.LevelError)
	ml.queue = slog.New(ml.handler(CategoryQueue, level))
	ml.errs = slog.New(errs)
	// The app logger keeps every message at the configured level; errors are
	// also copied to the error log so it stays a focused view of failures.
	ml.app = slog.New(tee{ml.handler(CategoryApp, level), errs})
	return ml, nil
}

func (ml *MultiLogger) handler(category LogCategory, level slog.Level) slog.Handler {
	file := &dailyFile{dir: ml.config.LogsDir, category: category}
	ml.files = append(ml.files, file)
	return slog.NewJSONHandler(file, &slog.HandlerOptions{Level: level})
}

// Nop returns a logger that discards everything, for tests and optional
// collaborators.
func Nop() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError + 1}))
}

// GetLogsDir returns the logs directory path
func (ml *MultiLogger) GetLogsDir() string {
	return ml.config.LogsDir
}

// App returns the general application logger.
func (ml *MultiLogger) App() *slog.Logger { return ml.app }

// Queue returns the queue logger.
func (ml *MultiLogger) Queue() *slog.Logger { return ml.queue }

// Error returns the error logger.
func (ml *MultiLogger) Error() *slog.Logger { return ml.errs }

// LogAppError logs an application-level error (Go errors, panics)
func (ml *MultiLogger) LogAppError(msg string, args ...any) {
	ml.errs.Error(msg, args...)
}

// LogQueueEvent logs a queue lifecycle event with structured data
func (ml *MultiLogger) LogQueueEvent(event string, args ...any) {
	ml.queue.Info(event, args...)
}

// Close closes all log files.
func (ml *MultiLogger) Close() error {
	var errs []error
	for _, f := range ml.files {
		errs = append(errs, f.Close())
	}
	return errors.Join(errs...)
}

// tee sends each record to every handler that accepts its level.
type tee []slog.Handler

func (t tee) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range t {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (t tee) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	for _, h := range t {
		if h.Enabled(ctx, r.Level) {
			errs = append(errs, h.Handle(ctx, r.Clone()))
		}
	}
	return errors.Join(errs...)
}

func (t tee) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make(tee, len(t))
	for i, h := range t {
		out[i] = h.WithAttrs(attrs)
	}
	return out
}

func (t tee) WithGroup(name string) slog.Handler {
	out := make(tee, len(t))
	for i, h := range t {
		out[i] = h.WithGroup(name)
	}
	return out
}

// dailyFile writes to <dir>/<category>-YYYYMMDD.log and switches to a new
// file when the local date changes, so readers that open today's file see
// today's entries.
type dailyFile struct {
	dir      string
	category LogCategory
	mu       sync.Mutex
	date     string
	file     *os.File
	now      func() time.Time // for tests
}

func (f *dailyFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now
	if f.now != nil {
		now = f.now
	}
	if date := now().Format("20060102"); f.file == nil || date != f.date {
		if f.file != nil {
			f.file.Close()
		}
		path := filepath.Join(f.dir, fmt.Sprintf("%s-%s.log", f.category, date))
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			f.file = nil
			return 0, err
		}
		f.file, f.date = file, date
	}
	return f.file.Write(p)
}

func (f *dailyFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}
