package threads

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestThreadsSourceValidateAndMatch(t *testing.T) {
	s := New("/tmp/cookies")
	assert.NoError(t, s.Validate("https://www.threads.com/@zuck/post/DPWi9M6kfdo"))
	assert.Error(t, s.Validate("https://www.threads.com/@zuck"))
	for raw, want := range map[string]bool{
		"https://www.threads.com/@zuck/post/DPWi9M6kfdo": true,
		"https://threads.net/@zuck":                      true,
		"https://instagram.com/p/abc123":                 false,
	} {
		u, _ := url.Parse(raw)
		assert.Equal(t, want, s.Match(u), raw)
	}
	assert.Equal(t, domain.PlatformThreads, s.Platform())
	match := s.CompletedMatcher("https://www.threads.com/@zuck/post/DPWi9M6kfdo")
	assert.True(t, match("threads_DPWi9M6kfdo_01.jpg"))
	assert.False(t, match("threads_other_01.jpg"))
}

func TestThreadsCookieHeaderUsesThreadsCookies(t *testing.T) {
	tmpDir := t.TempDir()
	cookiePath := filepath.Join(tmpDir, "threads.com", "default.cookie")
	require.NoError(t, os.MkdirAll(filepath.Dir(cookiePath), 0755))
	require.NoError(t, os.WriteFile(cookiePath, []byte(".threads.net\tTRUE\t/\tTRUE\t1893456000\tsessionid\tabc\n"), 0644))

	req, _ := http.NewRequest(http.MethodGet, "https://www.threads.net/@zuck/post/x", nil)
	New(tmpDir).addCookieHeader(req)
	assert.Equal(t, "sessionid=abc", req.Header.Get("Cookie"))
}

func TestCookiesForHost(t *testing.T) {
	tmpDir := t.TempDir()
	cookiePath := filepath.Join(tmpDir, "default.cookie")
	content := "# Netscape HTTP Cookie File\n" +
		".threads.com\tTRUE\t/\tTRUE\t1893456000\tsessionid\tabc123\n" +
		"#HttpOnly_.threads.com\tTRUE\t/\tTRUE\t1893456000\tds_user_id\t42\n" +
		".instagram.com\tTRUE\t/\tTRUE\t1893456000\tig\tignored\n"
	require.NoError(t, os.WriteFile(cookiePath, []byte(content), 0644))

	assert.Equal(t, "sessionid=abc123; ds_user_id=42", cookiesForHost(cookiePath, "www.threads.com"))
	assert.Equal(t, "sessionid=abc123; ds_user_id=42", cookiesForHost(cookiePath, "threads.com"))
	assert.Equal(t, "", cookiesForHost(cookiePath, "example.com"))
}

func TestExtractThreadsPageMetadata(t *testing.T) {
	page := `<!doctype html>
<html>
<head>
  <meta property="og:title" content="Mark Zuckerberg (@zuck) on Threads">
  <meta property="og:description" content="A post &amp; description">
  <meta property="og:image" content="https://scontent.cdninstagram.com/v/t51.82787-15/photo.jpg?oh=1&amp;oe=2">
  <meta name="twitter:image" content="https://scontent.cdninstagram.com/v/t51.82787-15/photo.jpg?oh=1&amp;oe=2">
  <meta property="og:video" content="https://video.cdninstagram.com/v/t42.1790-2/video.mp4?oh=1&amp;oe=2">
  <link rel="canonical" href="https://www.threads.com/@zuck/post/DPWi9M6kfdo">
</head>
</html>`

	meta, err := extractThreadsPageMetadata(page)

	require.NoError(t, err)
	assert.Equal(t, "Mark Zuckerberg (@zuck) on Threads", meta.Title)
	assert.Equal(t, "A post & description", meta.Description)
	assert.Equal(t, "https://www.threads.com/@zuck/post/DPWi9M6kfdo", meta.Canonical)
	assert.Equal(t, []string{
		"https://video.cdninstagram.com/v/t42.1790-2/video.mp4?oh=1&oe=2",
		"https://scontent.cdninstagram.com/v/t51.82787-15/photo.jpg?oh=1&oe=2",
	}, meta.MediaURLs)
}

func TestExtractThreadsShortcode(t *testing.T) {
	assert.Equal(t, "DPWi9M6kfdo", extractThreadsShortcode("https://www.threads.com/@zuck/post/DPWi9M6kfdo"))
	assert.Equal(t, "DPWi9M6kfdo", extractThreadsShortcode("https://www.threads.com/@zuck/post/DPWi9M6kfdo/slug"))
	assert.Equal(t, "", extractThreadsShortcode("https://www.threads.com/@zuck"))
}
