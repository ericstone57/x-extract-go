package domain

import (
	"encoding/json"
	"net/url"
	"regexp"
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
	URL          string          `json:"url" gorm:"not null;index"`
	Platform     Platform        `json:"platform" gorm:"not null"`
	Status       DownloadStatus  `json:"status" gorm:"not null;index"`
	Mode         DownloadMode    `json:"mode" gorm:"default:default"`
	Filters      string          `json:"filters,omitempty" gorm:"type:text"` // Optional source filter options (e.g. gallery-dl "key=value|key=value")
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
	// ClaimID identifies the run that claimed the task (see DownloadRepository.Claim).
	ClaimID string `json:"-" gorm:"index"`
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

// ValidateMode checks if a download mode is valid
func ValidateMode(mode DownloadMode) bool {
	return mode == ModeDefault || mode == ModeSingle || mode == ModeGroup
}

// MetadataKeyGalleryFilters is the legacy JSON key previously used to store
// gallery-dl filter options in Download.Metadata. New tasks store Filters on
// Download.Filters; EffectiveFilters falls back to this key for legacy rows.
const MetadataKeyGalleryFilters = "gallerydl_filters"

// EffectiveFilters returns Download.Filters, falling back to the legacy
// Metadata[MetadataKeyGalleryFilters] value for rows created before the
// dedicated column existed.
func (d *Download) EffectiveFilters() string {
	if d == nil {
		return ""
	}
	if d.Filters != "" {
		return d.Filters
	}
	if strings.TrimSpace(d.Metadata) == "" {
		return ""
	}
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(d.Metadata), &data); err != nil {
		return ""
	}
	filters, _ := data[MetadataKeyGalleryFilters].(string)
	return filters
}

// ParseMetadata decodes Download.Metadata into a MediaMetadata struct,
// returning a zero value when empty or malformed.
func (d *Download) ParseMetadata() MediaMetadata {
	if d == nil || strings.TrimSpace(d.Metadata) == "" {
		return MediaMetadata{}
	}
	var meta MediaMetadata
	_ = json.Unmarshal([]byte(d.Metadata), &meta)
	return meta
}

// SelectFiles filters files to those whose ID is in ids. An empty ids slice
// returns all files unchanged.
func SelectFiles(files []DownloadFile, ids []string) []DownloadFile {
	if len(ids) == 0 {
		return files
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	selected := make([]DownloadFile, 0, len(ids))
	for _, file := range files {
		if wanted[file.ID] {
			selected = append(selected, file)
		}
	}
	return selected
}

var displayURLPattern = regexp.MustCompile(`(?i)https?://[^\s]+`)

func shortDisplayText(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

func captionExcerpt(text string) string {
	for _, line := range strings.Split(text, "\n") {
		clean := strings.TrimSpace(displayURLPattern.ReplaceAllString(line, ""))
		if clean != "" {
			return shortDisplayText(clean, 120)
		}
	}
	return ""
}

// DisplayTitle derives a human-readable title for a task, preferring post
// caption content on titleless social posts while retaining raw metadata.
func DisplayTitle(d *Download) string {
	meta := d.ParseMetadata()
	title, description := strings.TrimSpace(meta.Title), strings.TrimSpace(meta.Description)
	social := d.Platform == PlatformTelegram || d.Platform == PlatformX || d.Platform == PlatformThreads || d.Platform == PlatformInstagram
	if social {
		if excerpt := captionExcerpt(description); excerpt != "" {
			return excerpt
		}
	}
	generated := d.Platform == PlatformTelegram && strings.Count(title, "_") >= 2
	if d.Platform == PlatformInstagram && len(title) > 60 && !strings.ContainsAny(title, " \n") {
		generated = true
	}
	if title != "" && !generated {
		if excerpt := captionExcerpt(title); excerpt != "" {
			return excerpt
		}
	}
	u, err := url.Parse(d.URL)
	if err == nil && u.Hostname() != "" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		post := parts[len(parts)-1]
		source := meta.Uploader
		if source == "" {
			source = u.Hostname()
			if len(parts) > 1 && parts[0] != "c" {
				source = parts[0]
			}
		}
		return shortDisplayText(source+" · "+post, 160)
	}
	return "Download " + d.ID
}
