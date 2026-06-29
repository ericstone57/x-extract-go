package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestExtractURLsTrimsPunctuationAndDedupes(t *testing.T) {
	urls := extractURLs("Look https://x.com/a/status/1, and https://x.com/a/status/1. plus https://example.com/path)")

	require.Equal(t, []string{
		"https://x.com/a/status/1",
		"https://example.com/path",
	}, urls)
}

func TestSelectDownloadFiles(t *testing.T) {
	files := []domain.DownloadFile{
		{ID: "0", Name: "a.mp4"},
		{ID: "1", Name: "b.jpg"},
	}

	require.Equal(t, files, selectDownloadFiles(files, nil))
	require.Equal(t, []domain.DownloadFile{{ID: "1", Name: "b.jpg"}}, selectDownloadFiles(files, []string{"1"}))
	require.Empty(t, selectDownloadFiles(files, []string{"3"}))
}
