package x

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

// fakeTool writes an executable shell script and returns its path.
func fakeTool(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0755))
	return path
}

func job(t *testing.T, rawURL string) *source.Job {
	return &source.Job{Task: domain.NewDownload(rawURL, domain.PlatformX, domain.ModeDefault), Dir: t.TempDir(), Log: &bytes.Buffer{}}
}

func TestMatchClaimsPostsAndLeavesTimelines(t *testing.T) {
	s := New(&domain.TwitterConfig{}, nil)
	for raw, want := range map[string]bool{
		"https://x.com/user/status/123":         true,
		"https://twitter.com/user/status/1?s=2": true,
		"https://www.x.com/user/status/123":     true,
		"https://x.com/i/broadcasts/1abc":       true,
		"https://x.com/i/spaces/1abc":           true,
		"https://x.com/user":                    false,
		"https://x.com/user/media":              false,
		"https://x.company.com/a/status/1":      false,
		"https://t.me/c/1/2":                    false,
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		require.Equal(t, want, s.Match(u), raw)
	}
	require.NoError(t, s.Validate("https://x.com/user"))
	require.Error(t, s.Validate("https://example.com/user/status/1"))
}

func TestDownloadUsesStagingDirAndInfoJSON(t *testing.T) {
	// The fake yt-dlp writes into the -P folder like the real one.
	bin := fakeTool(t, `while [ "$1" != "-P" ]; do shift; done; dir="$2"
echo video > "$dir/user_123.mp4"
echo '{"id":"123","title":"Hello","uploader":"User","timestamp":1700000000,"webpage_url":"https://x.com/user/status/123"}' > "$dir/user_123.info.json"
`)
	cookie := filepath.Join(t.TempDir(), "cookies.txt")
	require.NoError(t, os.WriteFile(cookie, nil, 0644))
	s := New(&domain.TwitterConfig{YTDLPBinary: bin, CookieFile: cookie}, nil)
	j := job(t, "https://x.com/user/status/123?s=20")

	res, err := s.Download(context.Background(), j)
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(j.Dir, "user_123.mp4")}, res.Files)
	require.Equal(t, "Hello", res.Meta.Title)
	require.Equal(t, int64(1700000000), res.Meta.Timestamp)
	require.Contains(t, res.Meta.Tags, "twitter")
	require.Contains(t, j.Log.(*bytes.Buffer).String(), "--cookies")
}

type stubSource struct{ called bool }

func (s *stubSource) Platform() domain.Platform { return domain.PlatformGallery }
func (s *stubSource) Match(*url.URL) bool       { return false }
func (s *stubSource) Download(_ context.Context, job *source.Job) (*source.Result, error) {
	s.called = true
	path := filepath.Join(job.Dir, "photo.jpg")
	return &source.Result{Files: []string{path}}, os.WriteFile(path, []byte("jpg"), 0644)
}

func TestPhotoOnlyPostFallsBack(t *testing.T) {
	bin := fakeTool(t, `echo "ERROR: [twitter] 123: No video could be found in this tweet" >&2; exit 1`)
	fallback := &stubSource{}
	s := New(&domain.TwitterConfig{YTDLPBinary: bin}, fallback)

	res, err := s.Download(context.Background(), job(t, "https://x.com/user/status/123"))
	require.NoError(t, err)
	require.True(t, fallback.called)
	require.Len(t, res.Files, 1)
}

func TestOtherFailuresDoNotFallBack(t *testing.T) {
	fallback := &stubSource{}
	s := New(&domain.TwitterConfig{YTDLPBinary: fakeTool(t, `exit 1`)}, fallback)
	_, err := s.Download(context.Background(), job(t, "https://x.com/user/status/123"))
	require.Error(t, err)
	require.False(t, fallback.called)
}

func TestCompletedMatcher(t *testing.T) {
	match := New(&domain.TwitterConfig{}, nil).CompletedMatcher("https://x.com/User/status/2071762698824741032?s=52")
	require.True(t, match("Chase_Me2theGym_2071762698824741032.mp4"))
	require.False(t, match("other_2071762613856620545.mp4"))
	require.Nil(t, New(&domain.TwitterConfig{}, nil).CompletedMatcher("https://x.com/user"))
}
