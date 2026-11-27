package app

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestSourcesRouteEveryEntryPointTheSameWay(t *testing.T) {
	sources := testSources()
	for rawURL, want := range map[string]domain.Platform{
		"https://x.com/user/status/123":                  domain.PlatformX,
		"https://twitter.com/user/status/123":            domain.PlatformX,
		"https://x.com/user":                             domain.PlatformGallery, // timelines go to gallery-dl
		"https://x.com/user/media":                       domain.PlatformGallery,
		"https://t.me/channel/123":                       domain.PlatformTelegram,
		"https://instagram.com/p/abc123":                 domain.PlatformInstagram,
		"https://www.instagram.com/username":             domain.PlatformInstagram,
		"https://www.threads.com/@zuck/post/DPWi9M6kfdo": domain.PlatformThreads,
		"https://pixiv.net/artworks/123456":              domain.PlatformGallery,
		"http://example.com/image.jpg":                   domain.PlatformGallery,
	} {
		src, err := sources.Route(rawURL, "")
		require.NoError(t, err, rawURL)
		assert.Equal(t, want, src.Platform(), rawURL)
	}
	for _, rawURL := range []string{"ftp://example.com/file", "not-a-url", "https://threads.com/@zuck"} {
		_, err := sources.Route(rawURL, "")
		assert.Error(t, err, rawURL)
	}
}

func TestSubmitRejectsBadLinksAsInvalid(t *testing.T) {
	qm := newTestQueueManager(newMockRepo())
	for _, req := range []SubmitRequest{
		{URL: "https://threads.com/@zuck"},
		{URL: "ftp://example.com/file"},
		{URL: "https://x.com/a/status/1", Platform: "nope"},
		{URL: "https://t.me/a/1", Mode: "sideways"},
	} {
		_, err := qm.Submit(req)
		assert.True(t, errors.Is(err, ErrInvalidLink), "%+v: %v", req, err)
	}
	d, err := qm.Submit(SubmitRequest{URL: "  https://x.com/user  "})
	require.NoError(t, err)
	assert.Equal(t, domain.PlatformGallery, d.Platform)
	assert.Equal(t, "https://x.com/user", d.URL)
}
