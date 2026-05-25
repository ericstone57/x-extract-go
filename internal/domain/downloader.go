package domain

import (
	"context"
	"errors"
)

// DownloadProgressCallback is called with progress updates during download
type DownloadProgressCallback func(output string, percent float64)

// NoRetryError marks downloader failures that should not be retried immediately.
// This is useful for temporary upstream blocks where another instant attempt
// would just repeat a long wait.
type NoRetryError struct {
	Err error
}

func (e *NoRetryError) Error() string {
	if e.Err == nil {
		return "download failed without retry"
	}
	return e.Err.Error()
}

func (e *NoRetryError) Unwrap() error {
	return e.Err
}

func NewNoRetryError(err error) error {
	if err == nil {
		err = errors.New("download failed without retry")
	}
	return &NoRetryError{Err: err}
}

func IsNoRetryError(err error) bool {
	var noRetry *NoRetryError
	return errors.As(err, &noRetry)
}

// Downloader defines the interface for platform-specific downloaders
type Downloader interface {
	// Download downloads media from the given URL.
	// ctx is cancelled when the download is cancelled; the implementation must
	// use exec.CommandContext so the subprocess is killed immediately.
	Download(ctx context.Context, download *Download, progressCallback DownloadProgressCallback) error

	// Platform returns the platform this downloader handles
	Platform() Platform

	// Validate validates if the downloader can handle the given URL
	Validate(url string) error
}

// DownloadResult represents the result of a download operation
type DownloadResult struct {
	FilePath string
	Metadata map[string]interface{}
	Error    error
}
