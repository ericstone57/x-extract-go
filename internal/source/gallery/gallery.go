// Package gallery downloads with gallery-dl. It is the catch-all source for
// any site gallery-dl supports, and also backs site-specific platforms such
// as Instagram.
package gallery

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

// rateLimitMarker ends gallery-dl's "Waiting until ... (rate limit)" lines.
const rateLimitMarker = "(rate limit)"

// Source runs gallery-dl for one platform.
type Source struct {
	platform   domain.Platform
	hosts      []string // nil matches every http(s) URL
	config     *domain.GalleryDLConfig
	cookiesDir string
}

// New returns the catch-all gallery-dl source. Register it last.
func New(config *domain.GalleryDLConfig, cookiesDir string) *Source {
	return &Source{platform: domain.PlatformGallery, config: config, cookiesDir: cookiesDir}
}

// ForSites returns a gallery-dl source registered as its own platform for
// the given hosts, so its tasks are labelled and throttled separately.
func ForSites(platform domain.Platform, config *domain.GalleryDLConfig, cookiesDir string, hosts ...string) *Source {
	return &Source{platform: platform, hosts: hosts, config: config, cookiesDir: cookiesDir}
}

func (s *Source) Platform() domain.Platform { return s.platform }

func (s *Source) Match(u *url.URL) bool {
	return s.hosts == nil || source.HostIs(u, s.hosts...)
}

func (s *Source) Download(ctx context.Context, job *source.Job) (*source.Result, error) {
	runCtx, cancel := context.WithCancel(ctx)
	if s.config.MaxRuntime > 0 {
		runCtx, cancel = context.WithTimeout(ctx, s.config.MaxRuntime)
	}
	defer cancel()

	waits, stopped := 0, false
	err := job.Exec(runCtx, func(line string) {
		if !strings.Contains(line, rateLimitMarker) {
			return
		}
		waits++
		if s.config.MaxRateLimitWaits > 0 && waits >= s.config.MaxRateLimitWaits && !stopped {
			stopped = true
			job.Logf("[x-extract] stopping gallery-dl after %d rate-limit waits; already downloaded files are kept", waits)
			cancel()
		}
	}, s.config.GalleryDLBinary, s.args(job)...)

	files, findErr := source.MediaFiles(job.Dir)
	if findErr != nil {
		return nil, fmt.Errorf("find downloaded files: %w", findErr)
	}
	switch {
	case err == nil:
		return s.result(job, files), nil
	case stopped && len(files) > 0:
		return s.result(job, files), domain.NewNoRetryError(errors.New("gallery-dl stopped after repeated rate-limit waits; partial files preserved"))
	case stopped:
		return nil, domain.NewNoRetryError(fmt.Errorf("gallery-dl stopped after repeated rate-limit waits and no partial files could be preserved: %w", err))
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, domain.NewNoRetryError(fmt.Errorf("gallery-dl timed out after %s: %w", s.config.MaxRuntime, err))
	default:
		return nil, fmt.Errorf("gallery-dl failed: %w", err)
	}
}

func (s *Source) result(job *source.Job, files []string) *source.Result {
	meta := s.minimalMetadata(job.Task.URL)
	for _, file := range files {
		// --write-metadata leaves <file>.<ext>.json; it stays in the staging folder.
		if info, ok := source.ReadJSONMap(file + ".json"); ok {
			meta = s.richMetadata(info, job.Task.URL)
			break
		}
	}
	return &source.Result{Files: files, Meta: meta}
}

func (s *Source) args(job *source.Job) []string {
	// gallery-dl has no --restrict-filenames; path-restrict=auto strips
	// characters unsafe for the local file system.
	args := []string{
		"-o", "path-restrict=auto",
		"--retries", fmt.Sprintf("%d", s.config.Retries),
		"-D", job.Dir,
	}
	if s.config.Sleep != "" {
		args = append(args, "--sleep", s.config.Sleep)
	}
	if s.config.SleepRequest != "" {
		args = append(args, "--sleep-request", s.config.SleepRequest)
	}
	if s.config.Sleep429 != "" {
		args = append(args, "--sleep-429", s.config.Sleep429)
	}
	if s.config.WriteMetadata {
		args = append(args, "--write-metadata")
	}
	if cookie := s.cookieFile(job.Task.URL); cookie != "" {
		args = append(args, "--cookies", cookie)
	}
	args = append(args, strings.Fields(s.config.ExtraParams)...)
	args = append(args, filterArgs(source.TaskOption(job.Task, domain.MetadataKeyGalleryFilters))...)
	return append(args, job.Task.URL)
}

// cookieFile prefers the configured file, then <cookies>/<site>/default.cookie.
func (s *Source) cookieFile(rawURL string) string {
	if s.config.CookieFile != "" && source.FileExists(s.config.CookieFile) {
		return s.config.CookieFile
	}
	return source.CookieFile(s.cookiesDir, rawURL)
}

// knownFilters mirrors gallery-dl's Twitter extractor options; they are
// emitted first, in this order, then any other keys sorted. gallery-dl
// ignores options an extractor does not know.
var knownFilters = []string{"videos", "previews", "replies", "retweets", "quoted", "unique"}

// filterArgs turns "key=value|key=value" (the dashboard's timeline filters)
// into gallery-dl -o options.
func filterArgs(filters string) []string {
	values := map[string]string{}
	for _, pair := range strings.Split(filters, "|") {
		if kv := strings.SplitN(pair, "=", 2); len(kv) == 2 && kv[0] != "" {
			values[kv[0]] = kv[1]
		}
	}
	var args []string
	for _, key := range knownFilters {
		if v, ok := values[key]; ok {
			args = append(args, "-o", key+"="+v)
			delete(values, key)
		}
	}
	extra := make([]string, 0, len(values))
	for key := range values {
		extra = append(extra, key)
	}
	sort.Strings(extra)
	for _, key := range extra {
		args = append(args, "-o", key+"="+values[key])
	}
	return args
}

func (s *Source) richMetadata(info map[string]interface{}, rawURL string) *domain.MediaMetadata {
	category := source.GetStringFromMap(info, "category")
	title := source.GetFirstStringFromMap(info, "title", "filename")
	if title == "" {
		title = category + "_" + source.GetStringFromMap(info, "subcategory")
	}
	webpageURL := source.GetStringFromMap(info, "url")
	if webpageURL == "" {
		webpageURL = rawURL
	}
	// Only the post's own tags; the site and tool are in Extractor/Platform.
	var tags []string
	if raw, ok := info["tags"].([]interface{}); ok {
		for _, tag := range raw {
			if t, ok := tag.(string); ok {
				tags = append(tags, t)
			}
		}
	}
	timestamp, uploadDate := time.Now().Unix(), time.Now().Format("20060102")
	if date := source.GetStringFromMap(info, "date"); date != "" {
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", time.RFC3339} {
			if t, err := time.Parse(layout, date); err == nil {
				timestamp, uploadDate = t.Unix(), t.Format("20060102")
				break
			}
		}
	}
	return &domain.MediaMetadata{
		ID:           source.GetStringFromMap(info, "id"),
		Title:        title,
		Description:  source.GetFirstStringFromMap(info, "description", "content"),
		Uploader:     source.GetFirstStringFromMap(info, "author", "user", "username"),
		UploaderID:   source.GetFirstStringFromMap(info, "author_id", "user_id"),
		WebpageURL:   webpageURL,
		URL:          rawURL,
		Timestamp:    timestamp,
		UploadDate:   uploadDate,
		Tags:         tags,
		Platform:     string(s.platform),
		Extractor:    category,
		ExtractorKey: category,
		Extension:    source.GetStringFromMap(info, "extension"),
	}
}

// minimalMetadata is used when gallery-dl wrote no metadata.
func (s *Source) minimalMetadata(rawURL string) *domain.MediaMetadata {
	site, title := "", rawURL
	if u, err := url.Parse(rawURL); err == nil {
		site, title = u.Host, filepath.Base(u.Host+u.Path)
	}
	return &domain.MediaMetadata{
		Title:        title,
		WebpageURL:   rawURL,
		URL:          rawURL,
		Timestamp:    time.Now().Unix(),
		UploadDate:   time.Now().Format("20060102"),
		Platform:     string(s.platform),
		Extractor:    site,
		ExtractorKey: site,
	}
}
