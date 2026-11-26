package domain

import "time"

// EagleLibrary is the identity exposed by Eagle's library/info API. Eagle does
// not expose a library UUID; the path is deliberately part of the identity.
type EagleLibrary struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// EagleTaskItem records an actual returned or verified item ID, never a guess
// based on array order during legacy discovery.
type EagleTaskItem struct {
	ItemID          string     `json:"item_id"`
	FilePath        string     `json:"file_path,omitempty"`
	ImportStatus    string     `json:"import_status"`
	CaptionStatus   string     `json:"caption_status"`
	CaptionHash     string     `json:"caption_hash,omitempty"`
	ImportedAt      *time.Time `json:"imported_at,omitempty"`
	CaptionSyncedAt *time.Time `json:"caption_synced_at,omitempty"`
}

type EagleTaskState struct {
	Library       EagleLibrary    `json:"library"`
	ImportStatus  string          `json:"import_status"`
	CaptionStatus string          `json:"caption_status"`
	Items         []EagleTaskItem `json:"items"`
	CheckedAt     time.Time       `json:"checked_at"`
	ImportError   string          `json:"import_error,omitempty"`
	CaptionError  string          `json:"caption_error,omitempty"`
}

// EagleStateRepository writes Eagle state independently of task/media metadata.
type EagleStateRepository interface {
	UpdateEagleState(id string, state *EagleTaskState) error
}
