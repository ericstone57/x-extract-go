package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestSavedEagleIDsSurviveSourceEditsAndAvoidSearch(t *testing.T) {
	eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "one", URL: "https://t.me/example/108"}})
	h, download, fetcher := captionTestManager(t, eagle, "Caption one")
	_, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	saved, err := h.repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Equal(t, "one", saved.Eagle.Items[0].ItemID)
	require.Equal(t, "synced", saved.Eagle.CaptionStatus)
	require.Equal(t, eagle.libraryPath, saved.Eagle.Library.Path)
	initialSearches := eagle.listCalls
	eagle.failList = true
	eagle.items[0].URL = "https://example.com/edited-in-eagle"
	fetcher.caption = "Caption two"
	_, err = h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	require.Equal(t, initialSearches, eagle.listCalls)
	require.Equal(t, "Caption two", eagle.items[0].Annotation)
}

func TestSavedEagleIDsRejectDifferentLibraryAndMissingItems(t *testing.T) {
	for _, scenario := range []string{"different library", "deleted item", "missing item"} {
		t.Run(scenario, func(t *testing.T) {
			eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "one", URL: "https://t.me/example/108"}})
			h, download, _ := captionTestManager(t, eagle, "Caption")
			_, err := h.eagle.LinkEagleItems(context.Background(), download.ID)
			require.NoError(t, err)
			searches := eagle.listCalls
			switch scenario {
			case "different library":
				eagle.libraryPath = "/other.library"
			case "deleted item":
				eagle.items[0].IsDeleted = true
			case "missing item":
				eagle.items = nil
			}
			_, err = h.captions.RefreshCaption(context.Background(), download.ID)
			require.Error(t, err)
			require.Zero(t, eagle.updates)
			require.Equal(t, searches, eagle.listCalls, "must not rediscover a replacement")
			saved, err := h.repo.FindByID(download.ID)
			require.NoError(t, err)
			require.Equal(t, "/test/library.library", saved.Eagle.Library.Path)
			require.Equal(t, "one", saved.Eagle.Items[0].ItemID)
			require.Equal(t, "failed", saved.Eagle.CaptionStatus)
		})
	}
}

func TestEagleLibrarySwitchDuringDiscoveryPreventsUpdates(t *testing.T) {
	eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "one", URL: "https://t.me/example/108"}})
	h, download, _ := captionTestManager(t, eagle, "Caption")
	eagle.switchAfter = 2
	_, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.ErrorContains(t, err, "original Eagle library")
	require.Zero(t, eagle.updates)
	saved, err := h.repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Nil(t, saved.Eagle, "must not save links from a changing library")
}

func TestLegacyEagleLinksRecoverOnlyExplicitTaskFileMappings(t *testing.T) {
	eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "two", URL: "https://t.me/example/108"}, {ID: "one", URL: "https://t.me/example/108"}})
	h, download, _ := captionTestManager(t, eagle, "Caption")
	require.NoError(t, os.MkdirAll(h.eagle.logsDir, 0755))
	log := "[2026-01-01 00:00:00] [auto-" + download.ID + "-20260101-000000] Imported video.mp4 as one\n" +
		"[2026-01-01 00:00:00] [auto-unrelated-20260101-000000] Imported video.mp4 as two\n"
	require.NoError(t, os.WriteFile(filepath.Join(h.eagle.logsDir, "import-20260101.log"), []byte(log), 0600))
	state, err := h.eagle.LinkEagleItems(context.Background(), download.ID)
	require.NoError(t, err)
	require.Equal(t, "linked", state.ImportStatus)
	require.Equal(t, "missing", state.CaptionStatus)
	require.Empty(t, state.Items[0].FilePath, "must not guess from search order")
	require.Equal(t, "video.mp4", filepath.Base(state.Items[1].FilePath))
	require.Nil(t, state.Items[1].ImportedAt, "historical timestamps are unknown")
	require.Zero(t, eagle.updates, "linking is read-only in Eagle")
	// Unrelated later task updates must not clear Eagle state.
	require.NoError(t, h.repo.Update(download))
	saved, err := h.repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Len(t, saved.Eagle.Items, 2)
	require.Equal(t, domain.StatusCompleted, saved.Status)
}
