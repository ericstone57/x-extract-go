package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeSubmitURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://twitter.com/user/status/123?s=20&t=abc", "https://x.com/user/status/123"},
		{"https://mobile.twitter.com/user/status/123/", "https://x.com/user/status/123"},
		{"https://www.x.com/user/status/123#top", "https://x.com/user/status/123"},
		{"https://www.threads.net/@u/post/ABC/?xmt=1", "https://threads.com/@u/post/ABC"},
		{"https://www.instagram.com/p/XYZ/?igsh=abc", "https://instagram.com/p/XYZ"},
		{"https://t.me/c/123/456?single", "https://t.me/c/123/456?single"},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ&utm_source=share", "https://youtube.com/watch?v=dQw4w9WgXcQ"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, NormalizeSubmitURL(tc.in), tc.in)
	}
}

func TestEquivalentURLsIncludesLegacyAliases(t *testing.T) {
	eq := EquivalentURLs("https://x.com/user/status/123?s=20")
	assert.Contains(t, eq, "https://x.com/user/status/123")
	assert.Contains(t, eq, "https://twitter.com/user/status/123")
}
