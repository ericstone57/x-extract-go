package domain

import "errors"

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
