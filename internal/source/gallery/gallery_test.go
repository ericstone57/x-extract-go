package gallery

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

func fakeTool(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gallery-dl")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0755))
	return path
}

func newJob(t *testing.T, rawURL, filters string) *source.Job {
	task := domain.NewDownload(rawURL, domain.PlatformGallery, domain.ModeDefault)
	task.Filters = filters
	return &source.Job{Task: task, Dir: t.TempDir(), Log: &bytes.Buffer{}}
}

func TestArgsPacingRetriesAndFilters(t *testing.T) {
	s := New(&domain.GalleryDLConfig{
		WriteMetadata: true, Retries: 2, Sleep: "2.0-5.0", SleepRequest: "0.5-1.5", Sleep429: "60",
		MaxRuntime: 90 * time.Minute, MaxRateLimitWaits: 1,
	}, "")
	j := newJob(t, "https://x.com/ojthick", "retweets=false|videos=true|date-min=2024")

	args := s.args(j)
	for _, want := range []string{"--retries", "2", "--sleep", "2.0-5.0", "--sleep-request", "0.5-1.5", "--sleep-429", "60", "--write-metadata"} {
		assert.Contains(t, args, want)
	}
	// Known Twitter options first in declared order, then others sorted.
	assert.Equal(t, []string{"-o", "videos=true", "-o", "retweets=false", "-o", "date-min=2024", "https://x.com/ojthick"}, args[len(args)-7:])

	// Legacy tasks that stored filters in Metadata JSON still work.
	legacyTask := domain.NewDownload("https://x.com/ojthick", domain.PlatformGallery, domain.ModeDefault)
	data, _ := json.Marshal(map[string]string{domain.MetadataKeyGalleryFilters: "videos=true"})
	legacyTask.Metadata = string(data)
	legacyArgs := s.args(&source.Job{Task: legacyTask, Dir: t.TempDir(), Log: &bytes.Buffer{}})
	assert.Equal(t, []string{"-o", "videos=true", "https://x.com/ojthick"}, legacyArgs[len(legacyArgs)-3:])
}

func TestArgsOptionalPacingCanBeDisabled(t *testing.T) {
	args := New(&domain.GalleryDLConfig{Retries: 1}, "").args(newJob(t, "https://example.com/image/1", ""))
	assert.Contains(t, args, "1")
	assert.NotContains(t, args, "--sleep")
	assert.NotContains(t, args, "--sleep-request")
	assert.NotContains(t, args, "--sleep-429")
}

func TestCookieFilePerSite(t *testing.T) {
	cookies := t.TempDir()
	path := filepath.Join(cookies, "x.com", "default.cookie")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, nil, 0644))
	s := New(&domain.GalleryDLConfig{}, cookies)
	assert.Equal(t, path, s.cookieFile("https://twitter.com/user"))
	assert.Empty(t, s.cookieFile("https://example.com/a"))
}

func TestMatch(t *testing.T) {
	ig := ForSites(domain.PlatformInstagram, &domain.GalleryDLConfig{}, "", "instagram.com")
	u, _ := url.Parse("https://www.instagram.com/p/abc/")
	other, _ := url.Parse("https://example.com/a")
	assert.True(t, ig.Match(u))
	assert.False(t, ig.Match(other))
	assert.True(t, New(&domain.GalleryDLConfig{}, "").Match(other))
	assert.Equal(t, domain.PlatformInstagram, ig.Platform())
}

func TestDownloadReadsGalleryDLMetadata(t *testing.T) {
	bin := fakeTool(t, `while [ "$1" != "-D" ]; do shift; done; dir="$2"
echo jpg > "$dir/a.jpg"
echo '{"category":"instagram","description":"caption","username":"someone","date":"2024-01-02 03:04:05"}' > "$dir/a.jpg.json"
`)
	s := ForSites(domain.PlatformInstagram, &domain.GalleryDLConfig{GalleryDLBinary: bin}, "", "instagram.com")
	res, err := s.Download(context.Background(), newJob(t, "https://instagram.com/p/abc", ""))
	require.NoError(t, err)
	require.Len(t, res.Files, 1)
	assert.Equal(t, "caption", res.Meta.Description)
	assert.Equal(t, "someone", res.Meta.Uploader)
	assert.Equal(t, "instagram", res.Meta.Platform)
	assert.Equal(t, "20240102", res.Meta.UploadDate)
}

func TestRateLimitStopKeepsPartialFiles(t *testing.T) {
	bin := fakeTool(t, `while [ "$1" != "-D" ]; do shift; done
echo jpg > "$2/a.jpg"
echo "[twitter][info] Waiting until 14:12:13 (rate limit)"
sleep 5`)
	s := New(&domain.GalleryDLConfig{GalleryDLBinary: bin, MaxRateLimitWaits: 1}, "")
	res, err := s.Download(context.Background(), newJob(t, "https://x.com/someone", ""))
	require.Error(t, err)
	assert.True(t, domain.IsNoRetryError(err))
	require.NotNil(t, res)
	assert.Len(t, res.Files, 1)
}
