// Package x downloads X/Twitter posts with yt-dlp.
package x

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

// noVideoMarker is the yt-dlp error for photo-only posts, which are handed
// to the fallback source (gallery-dl) instead.
const noVideoMarker = "No video could be found in this tweet"

var hosts = []string{"x.com", "twitter.com", "mobile.twitter.com", "mobile.x.com"}

// Source downloads single X posts.
type Source struct {
	config   *domain.TwitterConfig
	fallback source.Source
}

// New returns the X source. fallback, if set, downloads photo-only posts
// that yt-dlp cannot handle.
func New(config *domain.TwitterConfig, fallback source.Source) *Source {
	return &Source{config: config, fallback: fallback}
}

func (s *Source) Platform() domain.Platform { return domain.PlatformX }

// Match claims single posts and /i/ pages (broadcasts, spaces), which
// yt-dlp handles. Account and media timelines fall through to the gallery-dl
// source, which handles them better.
func (s *Source) Match(u *url.URL) bool {
	return source.HostIs(u, hosts...) && (strings.Contains(u.Path, "/status/") || strings.HasPrefix(u.Path, "/i/"))
}

// Validate accepts any X link, so a timeline can still be sent here explicitly.
func (s *Source) Validate(rawURL string) error {
	if u, err := url.Parse(rawURL); err != nil || !source.HostIs(u, hosts...) {
		return fmt.Errorf("invalid Twitter/X URL: %s", rawURL)
	}
	return nil
}

func (s *Source) Download(ctx context.Context, job *source.Job) (*source.Result, error) {
	noVideo := false
	err := job.Exec(ctx, func(line string) {
		if strings.Contains(line, noVideoMarker) {
			noVideo = true
		}
	}, s.config.YTDLPBinary, s.args(job)...)
	if err != nil {
		if noVideo && s.fallback != nil && ctx.Err() == nil {
			job.Logf("[twitter] no video in post, falling back to gallery-dl")
			res, fbErr := s.fallback.Download(ctx, job)
			if fbErr != nil {
				return res, fmt.Errorf("gallery-dl fallback failed: %w", fbErr)
			}
			return res, nil
		}
		return nil, fmt.Errorf("yt-dlp failed: %w", err)
	}

	files, err := source.MediaFiles(job.Dir)
	if err != nil {
		return nil, fmt.Errorf("find downloaded files: %w", err)
	}
	meta := minimalMetadata(job.Task.URL)
	for _, file := range files {
		// yt-dlp writes <name>.info.json next to each file; it moves with the file.
		if info, ok := source.ReadJSONMap(source.SidecarPath(file)); ok {
			meta = richMetadata(info, job.Task.URL)
			break
		}
	}
	return &source.Result{Files: files, Meta: meta}, nil
}

func (s *Source) args(job *source.Job) []string {
	args := []string{
		"--write-info-json",
		"--write-playlist-metafiles",
		"--restrict-filenames",
		"-o", "%(uploader_id)s_%(id)s.%(ext)s",
		"-P", job.Dir,
	}
	if s.config.CookieFile != "" && source.FileExists(s.config.CookieFile) {
		args = append(args, "--cookies", s.config.CookieFile)
	}
	return append(args, job.Task.URL)
}

// CompletedMatcher recognises <uploader>_<post id>.<ext> files.
func (s *Source) CompletedMatcher(rawURL string) func(string) bool {
	id := postID(rawURL)
	if id == "" {
		return nil
	}
	return func(name string) bool {
		parts := strings.Split(strings.TrimSuffix(name, filepath.Ext(name)), "_")
		return len(parts) >= 2 && parts[len(parts)-1] == id
	}
}

// postID returns the numeric ID after /status/, or "".
func postID(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "status" {
			return parts[i+1]
		}
	}
	return ""
}

func richMetadata(info map[string]interface{}, rawURL string) *domain.MediaMetadata {
	timestamp, uploadDate := time.Now().Unix(), time.Now().Format("20060102")
	if ts, ok := info["timestamp"].(float64); ok {
		timestamp, uploadDate = int64(ts), time.Unix(int64(ts), 0).Format("20060102")
	}
	var tags []string
	if raw, ok := info["tags"].([]interface{}); ok {
		for _, tag := range raw {
			if s, ok := tag.(string); ok {
				tags = append(tags, s)
			}
		}
	}
	webpageURL := source.GetStringFromMap(info, "webpage_url")
	if webpageURL == "" {
		webpageURL = rawURL
	}
	return &domain.MediaMetadata{
		ID:           source.GetStringFromMap(info, "id"),
		Title:        source.GetStringFromMap(info, "title"),
		Description:  source.GetStringFromMap(info, "description"),
		Uploader:     source.GetStringFromMap(info, "uploader"),
		UploaderID:   source.GetStringFromMap(info, "uploader_id"),
		UploaderURL:  source.GetStringFromMap(info, "uploader_url"),
		WebpageURL:   webpageURL,
		URL:          rawURL,
		Timestamp:    timestamp,
		UploadDate:   uploadDate,
		Tags:         append(tags, "x", "twitter"),
		Platform:     string(domain.PlatformX),
		Extractor:    source.GetStringFromMap(info, "extractor"),
		ExtractorKey: source.GetStringFromMap(info, "extractor_key"),
		Extension:    source.GetStringFromMap(info, "ext"),
	}
}

// minimalMetadata is used when yt-dlp wrote no .info.json.
func minimalMetadata(rawURL string) *domain.MediaMetadata {
	username, id := "", postID(rawURL)
	if u, err := url.Parse(rawURL); err == nil {
		username = strings.Split(strings.Trim(u.Path, "/"), "/")[0]
	}
	return &domain.MediaMetadata{
		ID:           id,
		Title:        username + "_" + id,
		Uploader:     username,
		UploaderID:   username,
		WebpageURL:   rawURL,
		URL:          rawURL,
		Timestamp:    time.Now().Unix(),
		UploadDate:   time.Now().Format("20060102"),
		Tags:         []string{"x", "twitter"},
		Platform:     string(domain.PlatformX),
		Extractor:    "x",
		ExtractorKey: "X",
	}
}
