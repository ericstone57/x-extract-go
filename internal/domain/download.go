package domain

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// DownloadStatus represents the current status of a download
type DownloadStatus string

const (
	StatusQueued     DownloadStatus = "queued"
	StatusProcessing DownloadStatus = "processing"
	StatusCompleted  DownloadStatus = "completed"
	StatusFailed     DownloadStatus = "failed"
	StatusCancelled  DownloadStatus = "cancelled"
)

// Platform represents the source platform for downloads
type Platform string

const (
	PlatformX         Platform = "x"         // X/Twitter
	PlatformTelegram  Platform = "telegram"  // Telegram
	PlatformInstagram Platform = "instagram" // Instagram (posts and account timelines)
	PlatformThreads   Platform = "threads"   // Threads post pages
	PlatformGallery   Platform = "gallery"   // Gallery-dl (catch-all for 100+ sites)
)

// DownloadMode represents the download mode for Telegram
type DownloadMode string

const (
	ModeDefault DownloadMode = "default" // Use config settings
	ModeSingle  DownloadMode = "single"  // Single file download
	ModeGroup   DownloadMode = "group"   // Group download
)

// Download represents a download task
type Download struct {
	Eagle        *EagleTaskState `json:"eagle,omitempty" gorm:"column:eagle_state;serializer:json;type:text"`
	ID           string          `json:"id" gorm:"primaryKey"`
	URL          string          `json:"url" gorm:"not null"`
	Platform     Platform        `json:"platform" gorm:"not null"`
	Status       DownloadStatus  `json:"status" gorm:"not null;index"`
	Mode         DownloadMode    `json:"mode" gorm:"default:default"`
	Priority     int             `json:"priority" gorm:"default:0;index"`
	RetryCount   int             `json:"retry_count" gorm:"default:0"`
	ErrorMessage string          `json:"error_message,omitempty"`
	FilePath     string          `json:"file_path,omitempty"`
	Metadata     string          `json:"metadata,omitempty" gorm:"type:text"`    // JSON metadata
	ProcessLog   string          `json:"process_log,omitempty" gorm:"type:text"` // Process output log (yt-dlp/tdl)
	CreatedAt    time.Time       `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt    time.Time       `json:"updated_at" gorm:"autoUpdateTime"`
	StartedAt    *time.Time      `json:"started_at,omitempty"`
	CompletedAt  *time.Time      `json:"completed_at,omitempty"`
}

// DownloadFile represents a file produced by a completed download.
type DownloadFile struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Path        string    `json:"path"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	Previewable bool      `json:"previewable"`
	PreviewURL  string    `json:"preview_url,omitempty"`
	DownloadURL string    `json:"download_url"`
	ModifiedAt  time.Time `json:"modified_at"`
}

// NewDownload creates a new download task
func NewDownload(url string, platform Platform, mode DownloadMode) *Download {
	return &Download{
		ID:         uuid.NewString(),
		URL:        url,
		Platform:   platform,
		Status:     StatusQueued,
		Mode:       mode,
		Priority:   0,
		RetryCount: 0,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}
}

// MarkProcessing marks the download as processing
func (d *Download) MarkProcessing() {
	d.Status = StatusProcessing
	now := time.Now()
	d.StartedAt = &now
	d.UpdatedAt = now
}

// MarkCompleted marks the download as completed
func (d *Download) MarkCompleted(filePath string) {
	d.Status = StatusCompleted
	d.FilePath = filePath
	now := time.Now()
	d.CompletedAt = &now
	d.UpdatedAt = now
}

// MarkFailed marks the download as failed
func (d *Download) MarkFailed(err error) {
	d.Status = StatusFailed
	d.ErrorMessage = err.Error()
	d.UpdatedAt = time.Now()
}

// IncrementRetry increments the retry count
func (d *Download) IncrementRetry() {
	d.RetryCount++
	d.UpdatedAt = time.Now()
}

// CanRetry checks if the download can be retried
func (d *Download) CanRetry(maxRetries int) bool {
	return d.RetryCount < maxRetries && d.Status == StatusFailed
}

// IsTerminal checks if the download is in a terminal state
func (d *Download) IsTerminal() bool {
	return d.Status == StatusCompleted || d.Status == StatusCancelled
}

// IsPending checks if the download is pending
func (d *Download) IsPending() bool {
	return d.Status == StatusQueued
}

// IsProcessing checks if the download is currently processing
func (d *Download) IsProcessing() bool {
	return d.Status == StatusProcessing
}

// platformDef holds the URL prefixes that identify a platform.
// PlatformGallery has no prefixes — it is the catch-all fallback.
// To add a new platform: define its constant above and add an entry here.
type platformDef struct {
	URLPrefixes []string
}

var platformRegistry = map[Platform]platformDef{
	PlatformX:         {URLPrefixes: []string{"https://x.com", "https://twitter.com"}},
	PlatformTelegram:  {URLPrefixes: []string{"https://t.me"}},
	PlatformInstagram: {URLPrefixes: []string{"https://www.instagram.com", "https://instagram.com"}},
	PlatformThreads:   {URLPrefixes: []string{"https://www.threads.com", "https://threads.com", "https://www.threads.net", "https://threads.net"}},
	PlatformGallery:   {}, // fallback — matches any http/https URL not claimed above
}

// PlatformURLPrefixes is derived from platformRegistry for backward compatibility.
var PlatformURLPrefixes = func() map[string]Platform {
	m := make(map[string]Platform)
	for p, def := range platformRegistry {
		for _, prefix := range def.URLPrefixes {
			m[prefix] = p
		}
	}
	return m
}()

// ValidPlatforms is derived from platformRegistry for backward compatibility.
var ValidPlatforms = func() map[Platform]bool {
	m := make(map[Platform]bool)
	for p := range platformRegistry {
		m[p] = true
	}
	return m
}()

// DetectPlatform detects the platform from a URL using platformRegistry.
// Any HTTP/HTTPS URL not matched by a specific prefix falls back to gallery-dl.
func DetectPlatform(url string) Platform {
	for p, def := range platformRegistry {
		for _, prefix := range def.URLPrefixes {
			if strings.HasPrefix(url, prefix) {
				return p
			}
		}
	}
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		return PlatformGallery
	}
	return ""
}

// ValidatePlatform checks if a platform is valid using platformRegistry.
func ValidatePlatform(platform Platform) bool {
	_, ok := platformRegistry[platform]
	return ok
}

// ValidateMode checks if a download mode is valid
func ValidateMode(mode DownloadMode) bool {
	return mode == ModeDefault || mode == ModeSingle || mode == ModeGroup
}

// MetadataKeyGalleryFilters is the JSON key used to store gallery-dl filter options
// in Download.Metadata. Both queue_manager (writer) and GalleryDownloader (reader) use this.
const MetadataKeyGalleryFilters = "gallerydl_filters"

// XURLType represents the type of X/Twitter URL
type XURLType string

const (
	XURLTypeSingle   XURLType = "single"
	XURLTypeTimeline XURLType = "timeline"
)

// InstagramURLType represents the type of Instagram URL
type InstagramURLType string

const (
	InstagramURLTypePost    InstagramURLType = "post"    // Single post, reel, or IGTV (/p/, /reel/, /reels/, /tv/)
	InstagramURLTypeAccount InstagramURLType = "account" // User profile / account timeline
)

// ThreadsURLType represents the type of Threads URL.
type ThreadsURLType string

const (
	ThreadsURLTypePost    ThreadsURLType = "post"    // Single Threads post (/@user/post/{shortcode})
	ThreadsURLTypeAccount ThreadsURLType = "account" // User profile / account page
)

// DetectInstagramURLType returns InstagramURLTypePost for individual content URLs
// (/p/, /reel/, /reels/, /tv/) and InstagramURLTypeAccount for profile/account URLs.
// Returns "" for non-Instagram URLs.
func DetectInstagramURLType(url string) InstagramURLType {
	if !strings.HasPrefix(url, "https://www.instagram.com/") &&
		!strings.HasPrefix(url, "https://instagram.com/") {
		return ""
	}
	path := url
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	for _, segment := range []string{"/p/", "/reel/", "/reels/", "/tv/"} {
		if strings.Contains(path, segment) {
			return InstagramURLTypePost
		}
	}
	return InstagramURLTypeAccount
}

// DetectThreadsURLType returns ThreadsURLTypePost for individual post URLs
// (/@user/post/{shortcode}) and ThreadsURLTypeAccount for profile/account URLs.
// Returns "" for non-Threads URLs.
func DetectThreadsURLType(url string) ThreadsURLType {
	if !strings.HasPrefix(url, "https://www.threads.com/") &&
		!strings.HasPrefix(url, "https://threads.com/") &&
		!strings.HasPrefix(url, "https://www.threads.net/") &&
		!strings.HasPrefix(url, "https://threads.net/") {
		return ""
	}
	path := url
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	if strings.Contains(path, "/post/") {
		return ThreadsURLTypePost
	}
	return ThreadsURLTypeAccount
}

// DetectXURLType returns XURLTypeSingle for tweet URLs, XURLTypeTimeline for
// account/profile URLs, and "" for non-X URLs.
// Strips query string before checking path to avoid /status/ false positives.
func DetectXURLType(url string) XURLType {
	if !strings.HasPrefix(url, "https://x.com/") &&
		!strings.HasPrefix(url, "https://twitter.com/") {
		return ""
	}
	// Strip query string before checking path
	path := url
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	if strings.Contains(path, "/status/") {
		return XURLTypeSingle
	}
	return XURLTypeTimeline
}
