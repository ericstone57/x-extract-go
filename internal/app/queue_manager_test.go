package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

// mockRepo implements domain.DownloadRepository for testing
type mockRepo struct {
	downloads []*domain.Download
}

func newMockRepo() *mockRepo {
	return &mockRepo{downloads: make([]*domain.Download, 0)}
}

func (m *mockRepo) Create(download *domain.Download) error {
	m.downloads = append(m.downloads, download)
	return nil
}

func (m *mockRepo) Update(download *domain.Download) error {
	for i, d := range m.downloads {
		if d.ID == download.ID {
			m.downloads[i] = download
			return nil
		}
	}
	return nil
}

func (m *mockRepo) Delete(id string) error { return nil }

func (m *mockRepo) FindByID(id string) (*domain.Download, error) {
	for _, d := range m.downloads {
		if d.ID == id {
			return d, nil
		}
	}
	return nil, nil
}

func (m *mockRepo) FindByURL(url string, statuses []domain.DownloadStatus) (*domain.Download, error) {
	for i := len(m.downloads) - 1; i >= 0; i-- {
		d := m.downloads[i]
		if d.URL == url {
			for _, s := range statuses {
				if d.Status == s {
					return d, nil
				}
			}
		}
	}
	return nil, nil
}

func (m *mockRepo) FindByStatus(status domain.DownloadStatus) ([]*domain.Download, error) {
	var downloads []*domain.Download
	for _, d := range m.downloads {
		if d.Status == status {
			downloads = append(downloads, d)
		}
	}
	return downloads, nil
}
func (m *mockRepo) Claim(domain.Platform, string) (*domain.Download, error) { return nil, nil }
func (m *mockRepo) SaveClaimed(*domain.Download) error                      { return nil }
func (m *mockRepo) Cancel(string) (bool, error)                             { return false, nil }
func (m *mockRepo) FindAll(filter domain.DownloadFilter) ([]*domain.Download, error) {
	return m.downloads, nil
}
func (m *mockRepo) Count() (int64, error) { return int64(len(m.downloads)), nil }
func (m *mockRepo) CountByStatus(status domain.DownloadStatus) (int64, error) {
	var count int64
	for _, d := range m.downloads {
		if d.Status == status {
			count++
		}
	}
	return count, nil
}
func (m *mockRepo) CountActive() (int64, error) {
	var count int64
	for _, d := range m.downloads {
		if d.Status == domain.StatusQueued || d.Status == domain.StatusProcessing {
			count++
		}
	}
	return count, nil
}
func (m *mockRepo) ResetOrphanedProcessing() (int64, error) { return 0, nil }
func (m *mockRepo) GetStats() (*domain.DownloadStats, error) {
	stats := &domain.DownloadStats{Total: int64(len(m.downloads))}
	for _, d := range m.downloads {
		switch d.Status {
		case domain.StatusQueued:
			stats.Queued++
		case domain.StatusProcessing:
			stats.Processing++
		case domain.StatusCompleted:
			stats.Completed++
		case domain.StatusFailed:
			stats.Failed++
		case domain.StatusCancelled:
			stats.Cancelled++
		}
	}
	return stats, nil
}

// testSources is the production routing with default settings.
func testSources() *source.Registry { return NewSources(domain.DefaultConfig(), nil, nil) }

func newTestQueueManager(repo domain.DownloadRepository) *QueueManager {
	config := &domain.QueueConfig{
		CheckInterval:   10 * time.Second,
		AutoExitOnEmpty: false,
		EmptyWaitTime:   30 * time.Second,
	}
	return NewQueueManager(repo, nil, testSources(), config, nil, "", nil)
}

func TestAddDownload_NewURL(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	dl, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/123", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	require.NotNil(t, dl)
	assert.Equal(t, "https://t.me/channel/123", dl.URL)
	assert.Equal(t, domain.StatusQueued, dl.Status)
	assert.Len(t, repo.downloads, 1)
}

func TestAddDownload_DuplicateQueued(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	// Add first download
	first, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/123", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)

	// Try to add same URL again - should return existing
	second, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/123", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID, "should return existing download, not create new one")
	assert.Len(t, repo.downloads, 1, "should not create a second entry")
}

func TestAddDownload_DuplicateCompleted_FileExists(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	// Create a temp file to simulate existing completed file
	tmpFile, err := os.CreateTemp("", "test_download_*.mp4")
	require.NoError(t, err)
	tmpFilePath := tmpFile.Name()
	tmpFile.Close()
	defer os.Remove(tmpFilePath)

	// Add and complete a download
	first, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/exists", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	first.MarkCompleted(tmpFilePath)

	// Try to add same URL again - should return existing completed since file exists
	second, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/exists", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID, "should return existing completed download")
	assert.Equal(t, domain.StatusCompleted, second.Status)
	assert.Len(t, repo.downloads, 1, "should not create a second entry")
}

func TestAddDownload_DuplicateCompleted_FileMissing(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	// Add and complete a download with a file path that doesn't exist
	first, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/missing", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	first.MarkCompleted("/path/to/nonexistent/file.mp4")

	// Try to add same URL again - should create NEW download since file is missing
	second, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/missing", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, second.ID, "should create new download when file is missing")
	assert.Equal(t, domain.StatusQueued, second.Status)
	assert.Len(t, repo.downloads, 2, "should create a second entry for re-download")
}

func TestAddDownload_AllowsRetryAfterFailure(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	// Add and fail a download
	first, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/789", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	first.MarkFailed(assert.AnError)

	// Try to add same URL again - should create NEW download since previous one failed
	second, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/789", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, second.ID, "should create new download after failure")
	assert.Equal(t, domain.StatusQueued, second.Status)
	assert.Len(t, repo.downloads, 2, "should have two entries")
}

func TestAddDownload_AllowsRetryAfterCancellation(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	// Add and cancel a download
	first, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/cancel", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	first.Status = domain.StatusCancelled

	// Try to add same URL again - should create NEW download since previous was cancelled
	second, err := qm.Submit(SubmitRequest{URL: "https://t.me/channel/cancel", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, second.ID, "should create new download after cancellation")
	assert.Len(t, repo.downloads, 2)
}

func TestFindCompletedFileUsesEachSourcesNaming(t *testing.T) {
	completedDir := t.TempDir()
	write := func(name string) string {
		path := filepath.Join(completedDir, name)
		require.NoError(t, os.WriteFile(path, []byte("fake"), 0644))
		return path
	}
	twitterFile := write("elonmusk_1234567890.mp4")
	telegramFile := write("3464638440_2685_6086895199301864978.jpg")
	threadsFile := write("threads_DPWi9M6kfdo_01.jpg")
	write("someone_555.info.json") // sidecars never count
	require.NoError(t, os.Mkdir(filepath.Join(completedDir, "subdir"), 0755))

	qm := NewQueueManager(newMockRepo(), nil, testSources(), &domain.QueueConfig{}, nil, completedDir, nil)
	for rawURL, want := range map[string]string{
		"https://x.com/elonmusk/status/1234567890":       twitterFile,
		"http://twitter.com/x/status/1234567890/?s=20":   twitterFile,
		"https://t.me/somechannel/2685":                  telegramFile,
		"https://t.me/c/1/2685?single":                   telegramFile,
		"https://www.threads.com/@zuck/post/DPWi9M6kfdo": threadsFile,
		"https://x.com/user/status/9999999999":           "",
		"https://x.com/someone/status/555":               "",
		"https://t.me/channel/9999":                      "",
		"https://t.me/":                                  "",
		"https://www.threads.com/@zuck/post/DQEmdfkkSNE": "",
		"https://example.com/elonmusk/status/1234567890": "", // gallery-dl names files its own way
	} {
		src, err := qm.sources.Route(rawURL, "")
		if err != nil {
			require.Empty(t, want, rawURL)
			continue
		}
		assert.Equal(t, want, qm.findCompletedFile(src, rawURL), rawURL)
	}

	src, _ := qm.sources.Route("https://x.com/elonmusk/status/1234567890", "")
	assert.Empty(t, (&QueueManager{}).findCompletedFile(src, "https://x.com/elonmusk/status/1234567890"))
	assert.Empty(t, (&QueueManager{completedDir: "/nonexistent"}).findCompletedFile(src, "https://x.com/elonmusk/status/1234567890"))
}

func TestAddDownload_FileScanDedup(t *testing.T) {
	// Create a temp directory to simulate completed dir with an existing file
	completedDir, err := os.MkdirTemp("", "test_completed_dedup_*")
	require.NoError(t, err)
	defer os.RemoveAll(completedDir)

	// Create a completed telegram file: 123456_789_999.mp4
	telegramFile := filepath.Join(completedDir, "123456_789_999.mp4")
	require.NoError(t, os.WriteFile(telegramFile, []byte("fake"), 0644))

	repo := newMockRepo()
	config := &domain.QueueConfig{
		CheckInterval:   10 * time.Second,
		AutoExitOnEmpty: false,
		EmptyWaitTime:   30 * time.Second,
	}
	qm := NewQueueManager(repo, nil, testSources(), config, nil, completedDir, nil)

	// Add a download for the same content — should be found on disk and returned as completed
	dl, err := qm.Submit(SubmitRequest{URL: "https://t.me/somechannel/789", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	require.NotNil(t, dl)
	assert.Equal(t, domain.StatusCompleted, dl.Status, "should be auto-completed from file scan")
	assert.Equal(t, telegramFile, dl.FilePath, "should have the found file path")
	assert.Len(t, repo.downloads, 1, "should create one completed record")

	// Adding the same URL again should now hit the DB-level completed check
	dl2, err := qm.Submit(SubmitRequest{URL: "https://t.me/somechannel/789", Platform: domain.PlatformTelegram, Mode: domain.ModeDefault})
	require.NoError(t, err)
	assert.Equal(t, dl.ID, dl2.ID, "should return same completed download from DB")
	assert.Len(t, repo.downloads, 1, "should not create another record")
}

func TestSubmitReturnsCompletedTaskWhoseFilesMovedToEagle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user_1.mp4")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "imported"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "imported", "user_1.mp4"), []byte("v"), 0644))

	repo := newMockRepo()
	qm := newTestQueueManager(repo)
	moved := domain.NewDownload("https://x.com/user/status/1", domain.PlatformX, domain.ModeDefault)
	moved.MarkCompleted(path) // the file now lives in imported/
	inEagle := domain.NewDownload("https://x.com/user/status/2", domain.PlatformX, domain.ModeDefault)
	inEagle.MarkCompleted(filepath.Join(dir, "gone.mp4"))
	inEagle.Eagle = &domain.EagleTaskState{Items: []domain.EagleTaskItem{{ItemID: "e1"}}}
	require.NoError(t, repo.Create(moved))
	require.NoError(t, repo.Create(inEagle))

	for _, want := range []*domain.Download{moved, inEagle} {
		got, err := qm.Submit(SubmitRequest{URL: want.URL})
		require.NoError(t, err)
		assert.Equal(t, want.ID, got.ID, "no second download of a link already in Eagle")
	}
}

func TestSubmitDeduplicatesCanonicalEquivalentURLs(t *testing.T) {
	repo := newMockRepo()
	qm := newTestQueueManager(repo)

	first, err := qm.Submit(SubmitRequest{URL: "https://twitter.com/user/status/999?s=20&t=abc"})
	require.NoError(t, err)
	assert.Equal(t, "https://x.com/user/status/999", first.URL)

	second, err := qm.Submit(SubmitRequest{URL: "https://www.x.com/user/status/999/"})
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.Len(t, repo.downloads, 1)

	// Also matches a legacy record already stored under twitter.com.
	legacy := domain.NewDownload("https://twitter.com/user/status/888", domain.PlatformX, domain.ModeDefault)
	require.NoError(t, repo.Create(legacy))
	got, err := qm.Submit(SubmitRequest{URL: "https://x.com/user/status/888?s=20"})
	require.NoError(t, err)
	assert.Equal(t, legacy.ID, got.ID)
	assert.Len(t, repo.downloads, 2)
}
