package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

// mockDownloadManagerRepo implements domain.DownloadRepository for testing
type mockDownloadManagerRepo struct {
	downloads map[string]*domain.Download
}

func newMockDownloadManagerRepo() *mockDownloadManagerRepo {
	return &mockDownloadManagerRepo{downloads: make(map[string]*domain.Download)}
}

func (m *mockDownloadManagerRepo) Create(download *domain.Download) error {
	m.downloads[download.ID] = download
	return nil
}

func (m *mockDownloadManagerRepo) Update(download *domain.Download) error {
	m.downloads[download.ID] = download
	return nil
}

func (m *mockDownloadManagerRepo) Delete(id string) error {
	delete(m.downloads, id)
	return nil
}

func (m *mockDownloadManagerRepo) FindByID(id string) (*domain.Download, error) {
	if d, ok := m.downloads[id]; ok {
		return d, nil
	}
	return nil, nil
}

func (m *mockDownloadManagerRepo) FindByURL(url string, statuses []domain.DownloadStatus) (*domain.Download, error) {
	return nil, nil
}

func (m *mockDownloadManagerRepo) FindByStatus(status domain.DownloadStatus) ([]*domain.Download, error) {
	return nil, nil
}

func (m *mockDownloadManagerRepo) Claim(domain.Platform, string) (*domain.Download, error) {
	return nil, nil
}

func (m *mockDownloadManagerRepo) SaveClaimed(*domain.Download) error {
	return nil
}

func (m *mockDownloadManagerRepo) Cancel(id string) (bool, error) {
	d, ok := m.downloads[id]
	if !ok || d.IsTerminal() {
		return false, nil
	}
	d.Status = domain.StatusCancelled
	return true, nil
}

func (m *mockDownloadManagerRepo) FindAll(filter domain.DownloadFilter) ([]*domain.Download, error) {
	return nil, nil
}

func (m *mockDownloadManagerRepo) Count() (int64, error) {
	return int64(len(m.downloads)), nil
}

func (m *mockDownloadManagerRepo) CountByStatus(status domain.DownloadStatus) (int64, error) {
	return 0, nil
}

func (m *mockDownloadManagerRepo) CountActive() (int64, error) {
	return 0, nil
}

func (m *mockDownloadManagerRepo) ResetOrphanedProcessing() (int64, error) {
	return 0, nil
}

func (m *mockDownloadManagerRepo) GetStats() (*domain.DownloadStats, error) {
	return nil, nil
}

func TestRetryDownload_Failed(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	download := &domain.Download{
		ID:     "test-1",
		URL:    "https://t.me/test/1",
		Status: domain.StatusFailed,
	}
	repo.Create(download)

	err := dm.RetryDownload(nil, "test-1")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusQueued, download.Status)
	assert.Equal(t, 0, download.RetryCount)
	assert.Empty(t, download.ErrorMessage)
}

func TestRetryDownload_ClearsStaleOutput(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	download := &domain.Download{
		ID:           "test-output",
		URL:          "https://x.com/user",
		Status:       domain.StatusFailed,
		ErrorMessage: "rate limited",
		FilePath:     "/tmp/completed/file.jpg",
		Metadata:     `{"files":["/tmp/completed/file.jpg"],"title":"old"}`,
		ProcessLog:   "old output",
	}
	repo.Create(download)

	err := dm.RetryDownload(nil, "test-output")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusQueued, download.Status)
	assert.Empty(t, download.FilePath)
	assert.Empty(t, download.Metadata)
	assert.Empty(t, download.ProcessLog)
	assert.Empty(t, download.ErrorMessage)
}

func TestRetryDownload_PreservesGalleryFilters(t *testing.T) {
	t.Run("column filters preserved and metadata cleared", func(t *testing.T) {
		repo := newMockDownloadManagerRepo()
		dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

		download := &domain.Download{
			ID:       "test-filters",
			URL:      "https://x.com/user",
			Status:   domain.StatusFailed,
			Filters:  "retweets=false|replies=false",
			Metadata: `{"files":["/tmp/old.jpg"]}`,
		}
		repo.Create(download)

		err := dm.RetryDownload(nil, "test-filters")
		require.NoError(t, err)
		assert.Equal(t, "retweets=false|replies=false", download.Filters)
		assert.Empty(t, download.Metadata)
	})

	t.Run("legacy metadata filters migrated to Filters column", func(t *testing.T) {
		repo := newMockDownloadManagerRepo()
		dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

		download := &domain.Download{
			ID:       "test-legacy-filters",
			URL:      "https://x.com/user",
			Status:   domain.StatusFailed,
			Metadata: `{"gallerydl_filters":"retweets=false|replies=false","files":["/tmp/old.jpg"]}`,
		}
		repo.Create(download)

		err := dm.RetryDownload(nil, "test-legacy-filters")
		require.NoError(t, err)
		assert.Equal(t, "retweets=false|replies=false", download.Filters)
		assert.Empty(t, download.Metadata)
	})
}

func TestRetryDownload_Cancelled(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	download := &domain.Download{
		ID:     "test-2",
		URL:    "https://t.me/test/2",
		Status: domain.StatusCancelled,
	}
	repo.Create(download)

	err := dm.RetryDownload(nil, "test-2")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusQueued, download.Status)
	assert.Equal(t, 0, download.RetryCount)
	assert.Empty(t, download.ErrorMessage)
	assert.Nil(t, download.StartedAt)
	assert.Nil(t, download.CompletedAt)
}

func TestRetryDownload_AlreadyQueued(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	download := &domain.Download{
		ID:     "test-3",
		URL:    "https://t.me/test/3",
		Status: domain.StatusQueued,
	}
	repo.Create(download)

	err := dm.RetryDownload(nil, "test-3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already queued")
}

func TestRetryDownload_Processing(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	download := &domain.Download{
		ID:     "test-4",
		URL:    "https://t.me/test/4",
		Status: domain.StatusProcessing,
	}
	repo.Create(download)

	err := dm.RetryDownload(nil, "test-4")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "currently processing")
}

func TestRetryDownload_Completed(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	download := &domain.Download{
		ID:     "test-5",
		URL:    "https://t.me/test/5",
		Status: domain.StatusCompleted,
	}
	repo.Create(download)

	err := dm.RetryDownload(nil, "test-5")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already completed")
}

func TestRetryDownload_NotFound(t *testing.T) {
	repo := newMockDownloadManagerRepo()
	dm := NewDownloadManager(repo, nil, &domain.DownloadConfig{MaxRetries: 3}, nil)

	err := dm.RetryDownload(nil, "nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}
