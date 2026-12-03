// Package source defines the platform plugin contract.
//
// A Source turns a URL into media files and metadata. Everything that is the
// same for every platform (staging folders, the per-task log, moving files
// into the library, writing .info.json sidecars and recording the result) is
// done by Run, so adding a platform means writing one Source and registering
// it in cmd/server.
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// Source downloads media for one platform.
type Source interface {
	// Platform names the source. It is stored on each task and selects the
	// source again when the task runs.
	Platform() domain.Platform
	// Match reports whether this source should handle the URL when the
	// caller did not name a platform.
	Match(u *url.URL) bool
	// Download fetches the task's media into job.Dir. Files it returns from
	// job.Dir are moved into the library; files outside it are kept in place.
	// A Result returned together with an error keeps those files (a partial
	// download) while still failing the task.
	Download(ctx context.Context, job *Job) (*Result, error)
}

// Validator is implemented by sources that cannot download every URL they
// match. The error explains why to the person who submitted the link.
type Validator interface {
	Validate(rawURL string) error
}

// CompletedMatcher is implemented by sources whose file names carry the
// post ID, so a link is not downloaded again when its files are already in
// the completed folder but its task record is gone. It returns nil when the
// URL has no recognisable ID.
type CompletedMatcher interface {
	CompletedMatcher(rawURL string) func(fileName string) bool
}

// Job is one download attempt.
type Job struct {
	// Task is the task being downloaded. Sources read it but must not change it.
	Task *domain.Download
	// Dir is an empty staging folder for this attempt, removed afterwards.
	Dir string
	// Log receives the tools' output and progress notes for this task.
	Log io.Writer
	// env is the environment Exec runs tools with; nil inherits the server's.
	env []string
}

// Result is what a source produced.
type Result struct {
	// Files are the media files, normally inside Job.Dir.
	Files []string
	// Meta describes the post. Run fills Files, URL and Platform; nil means
	// only those are known.
	Meta *domain.MediaMetadata
}

// ErrUnsupportedURL means no registered source accepts the URL.
var ErrUnsupportedURL = errors.New("unsupported URL")

// Registry holds the configured sources in match order.
type Registry struct {
	sources []Source
}

// NewRegistry returns a registry that tries sources in the given order, so a
// catch-all source belongs last.
func NewRegistry(sources ...Source) *Registry {
	return &Registry{sources: sources}
}

// Get returns the source for a platform, or nil. A nil registry has no sources.
func (r *Registry) Get(platform domain.Platform) Source {
	if r == nil {
		return nil
	}
	for _, s := range r.sources {
		if s.Platform() == platform {
			return s
		}
	}
	return nil
}

// Platforms lists the registered platforms in match order.
func (r *Registry) Platforms() []domain.Platform {
	if r == nil {
		return nil
	}
	platforms := make([]domain.Platform, len(r.sources))
	for i, s := range r.sources {
		platforms[i] = s.Platform()
	}
	return platforms
}

// Route picks the source for rawURL: the named platform when given, else the
// first source that matches. The source's Validate, if any, also applies.
func (r *Registry) Route(rawURL string, platform domain.Platform) (Source, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: %s (must be an http or https link)", ErrUnsupportedURL, rawURL)
	}
	var src Source
	if platform != "" {
		if src = r.Get(platform); src == nil {
			return nil, fmt.Errorf("invalid platform: %s", platform)
		}
	} else if r != nil {
		for _, s := range r.sources {
			if s.Match(u) {
				src = s
				break
			}
		}
	}
	if src == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedURL, rawURL)
	}
	if v, ok := src.(Validator); ok {
		if err := v.Validate(rawURL); err != nil {
			return nil, err
		}
	}
	return src, nil
}

// HostIs reports whether u's host is one of hosts, ignoring case, a "www."
// prefix and the port.
func HostIs(u *url.URL, hosts ...string) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	for _, h := range hosts {
		if host == h {
			return true
		}
	}
	return false
}
