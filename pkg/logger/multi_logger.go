package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// LogCategory represents different log categories
type LogCategory string

const (
	CategoryApp   LogCategory = "app"   // General application log at the configured level (JSON)
	CategoryQueue LogCategory = "queue" // Queue lifecycle events (JSON)
	CategoryError LogCategory = "error" // Application errors only (JSON)
)

// MultiLogger provides categorized logging with separate, daily files.
// Raw download output (stdout/stderr from yt-dlp/tdl) is written by the
// downloaders directly, not through this logger.
type MultiLogger struct {
	loggers map[LogCategory]*zap.Logger
	files   []*dailyFile
	config  MultiLoggerConfig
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
	level, err := zapcore.ParseLevel(config.Level)
	if err != nil {
		level = zapcore.InfoLevel
	}

	ml := &MultiLogger{loggers: make(map[LogCategory]*zap.Logger), config: config}
	app := ml.core(CategoryApp, level)
	errors := ml.core(CategoryError, zapcore.ErrorLevel)
	ml.loggers[CategoryQueue] = zap.New(ml.core(CategoryQueue, level))
	ml.loggers[CategoryError] = zap.New(errors)
	// The app logger keeps every message at the configured level; errors are
	// also copied to the error log so it stays a focused view of failures.
	ml.loggers[CategoryApp] = zap.New(zapcore.NewTee(app, errors))
	return ml, nil
}

func (ml *MultiLogger) core(category LogCategory, level zapcore.Level) zapcore.Core {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "ts"
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	encoderConfig.MessageKey = "msg"
	encoderConfig.LevelKey = "level"
	encoderConfig.CallerKey = ""
	file := &dailyFile{dir: ml.config.LogsDir, category: category}
	ml.files = append(ml.files, file)
	return zapcore.NewCore(zapcore.NewJSONEncoder(encoderConfig), file, level)
}

// GetLogsDir returns the logs directory path
func (ml *MultiLogger) GetLogsDir() string {
	return ml.config.LogsDir
}

// GetLogger returns the structured logger for a specific category
func (ml *MultiLogger) GetLogger(category LogCategory) *zap.Logger {
	if logger, ok := ml.loggers[category]; ok {
		return logger
	}
	return ml.loggers[CategoryApp]
}

// App returns the general application logger.
func (ml *MultiLogger) App() *zap.Logger { return ml.GetLogger(CategoryApp) }

// Queue returns the queue logger (JSON format)
func (ml *MultiLogger) Queue() *zap.Logger { return ml.GetLogger(CategoryQueue) }

// Error returns the error logger (JSON format)
func (ml *MultiLogger) Error() *zap.Logger { return ml.GetLogger(CategoryError) }

// LogAppError logs an application-level error (Go errors, panics)
func (ml *MultiLogger) LogAppError(msg string, fields ...zap.Field) {
	ml.Error().Error(msg, fields...)
}

// LogQueueEvent logs a queue lifecycle event with structured data
func (ml *MultiLogger) LogQueueEvent(event string, fields ...zap.Field) {
	ml.Queue().Info(event, fields...)
}

// Sync flushes all loggers
func (ml *MultiLogger) Sync() error {
	var lastErr error
	for _, f := range ml.files {
		if err := f.Sync(); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// Close flushes and closes all log files.
func (ml *MultiLogger) Close() error {
	var lastErr error
	for _, f := range ml.files {
		if err := f.Close(); err != nil {
			lastErr = err
		}
	}
	return lastErr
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

func (f *dailyFile) Sync() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	return f.file.Sync()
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
