package domain

import "time"

type CatalogTask struct {
	ID             string         `json:"id" gorm:"primaryKey;index:catalog_order,priority:3;index:catalog_source_order,priority:4;index:catalog_status_order,priority:4"`
	URL            string         `json:"url"`
	Platform       Platform       `json:"platform" gorm:"index:catalog_source_order,priority:2"`
	Title          string         `json:"title"`
	Status         DownloadStatus `json:"status" gorm:"index:catalog_status_order,priority:2"`
	FileCount      int64          `json:"file_count"`
	Destination    string         `json:"destination"`
	CaptionStatus  string         `json:"caption_status"`
	ImportStatus   string         `json:"import_status"`
	NeedsAttention bool           `json:"needs_attention" gorm:"index"`
	Archived       bool           `json:"archived" gorm:"index:catalog_order,priority:1;index:catalog_source_order,priority:1;index:catalog_status_order,priority:1"`
	SearchText     string         `json:"-" gorm:"type:text"`
	CreatedAt      time.Time      `json:"created_at" gorm:"index:catalog_order,priority:2;index:catalog_source_order,priority:3;index:catalog_status_order,priority:3"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// FileRecord preserves history independently of the local file's availability.
type FileRecord struct {
	ID           string            `json:"id" gorm:"primaryKey;index:file_order,priority:2"`
	TaskID       string            `json:"task_id" gorm:"index"`
	Name         string            `json:"name"`
	OriginalPath string            `json:"original_path"`
	Size         *int64            `json:"size"`
	ContentType  string            `json:"content_type"`
	SourceURL    string            `json:"source_url"`
	Platform     Platform          `json:"platform" gorm:"index"`
	RecordedAt   time.Time         `json:"recorded_at" gorm:"index:file_order,priority:1"`
	Evidence     string            `json:"evidence"`
	Destinations []FileDestination `json:"destinations" gorm:"foreignKey:FileID"`
}

type FileDestination struct {
	ID         string     `json:"id" gorm:"primaryKey"`
	FileID     string     `json:"file_id" gorm:"index"`
	Kind       string     `json:"kind" gorm:"index"`
	Name       string     `json:"name"`
	Location   string     `json:"location"`
	ExternalID string     `json:"external_id,omitempty"`
	Status     string     `json:"status"`
	ImportedAt *time.Time `json:"imported_at,omitempty"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
}

type CatalogQuery struct {
	Search, Platform, View, Cursor, TaskID, FileID string
	Limit                                          int
}
type CatalogPage[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	Total      int64  `json:"total"`
}
type CatalogRepository interface {
	QueryTasks(CatalogQuery) (*CatalogPage[CatalogTask], error)
	QueryFiles(CatalogQuery) (*CatalogPage[FileRecord], error)
	SetArchived(string, bool) error
	AddFileDestination(string, FileDestination) error
}
