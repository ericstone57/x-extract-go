package domain

import "errors"

// ErrNotClaimed means a task is no longer processing under the caller's
// claim: it was cancelled, retried, deleted or reset since it was claimed.
var ErrNotClaimed = errors.New("task is no longer claimed by this run")

// ErrNotFound means no task has the requested ID.
var ErrNotFound = errors.New("download not found")

// ErrInvalidState means an action is not allowed for the task's current status.
var ErrInvalidState = errors.New("invalid download state")

// DownloadFilter specifies typed predicates for DownloadRepository.FindAll.
// Zero fields are ignored.
type DownloadFilter struct {
	Status   DownloadStatus
	Platform Platform
	URL      string
}

// DownloadRepository defines the interface for download persistence
type DownloadRepository interface {
	// Create creates a new download
	Create(download *Download) error

	// Update updates an existing download
	Update(download *Download) error

	// Delete deletes a download by ID
	Delete(id string) error

	// FindByID finds a download by ID
	FindByID(id string) (*Download, error)

	// FindByURL finds downloads by URL with specific statuses
	// Returns nil if no matching download is found
	FindByURL(url string, statuses []DownloadStatus) (*Download, error)

	// FindByStatus finds downloads by status
	FindByStatus(status DownloadStatus) ([]*Download, error)

	// Claim marks the next queued task of platform (highest priority, then
	// oldest) as processing under claimID and returns it, or nil when none is
	// queued. Two callers never claim the same task.
	Claim(platform Platform, claimID string) (*Download, error)

	// SaveClaimed writes a claimed task's progress or result, but only while
	// it is still processing under its ClaimID; otherwise it returns
	// ErrNotClaimed and changes nothing.
	SaveClaimed(download *Download) error

	// Cancel marks a task cancelled unless it is completed or cancelled
	// already, in one conditional write, and reports whether it changed.
	Cancel(id string) (bool, error)

	// FindAll finds all downloads matching filter.
	FindAll(filter DownloadFilter) ([]*Download, error)

	// Count returns the total number of downloads
	Count() (int64, error)

	// CountByStatus returns the number of downloads by status
	CountByStatus(status DownloadStatus) (int64, error)

	// CountActive returns the number of active downloads (queued + processing)
	CountActive() (int64, error)

	// ResetOrphanedProcessing resets downloads that are stuck in processing state
	// This handles cases where the server was killed during download
	ResetOrphanedProcessing() (int64, error)

	// GetStats returns download statistics
	GetStats() (*DownloadStats, error)
}

// DownloadStats represents download statistics
type DownloadStats struct {
	Total      int64 `json:"total"`
	Queued     int64 `json:"queued"`
	Processing int64 `json:"processing"`
	Completed  int64 `json:"completed"`
	Failed     int64 `json:"failed"`
	Cancelled  int64 `json:"cancelled"`
}

// DownloadMetadataRepository allows a metadata-only repair without overwriting
// concurrent task changes or recreating a deleted task.
type DownloadMetadataRepository interface {
	UpdateMetadataIfUnchanged(id, previous, metadata string) (bool, error)
}
