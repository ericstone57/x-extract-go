package eagle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeItemFiles(t *testing.T, id string, names ...string) (string, string) {
	t.Helper()
	library := t.TempDir()
	dir := ItemDir(library, id)
	require.NoError(t, os.MkdirAll(dir, 0755))
	for _, name := range names {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0644))
	}
	return library, dir
}

func TestOriginalAndThumbnailPaths(t *testing.T) {
	library, dir := writeItemFiles(t, "ID1", "Post.png", "Post_thumbnail.png", "metadata.json")
	item := Item{ID: "ID1", Name: "Post", Ext: "png"}

	original, err := OriginalPath(library, item)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "Post.png"), original)

	thumbnail, err := ThumbnailPath(library, item)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "Post_thumbnail.png"), thumbnail)
}

func TestThumbnailFallsBackToOriginalAndOriginalNeverToThumbnail(t *testing.T) {
	library, dir := writeItemFiles(t, "ID1", "Small.jpg", "metadata.json")
	thumbnail, err := ThumbnailPath(library, Item{ID: "ID1", Name: "Small", Ext: "jpg"})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "Small.jpg"), thumbnail)

	library, _ = writeItemFiles(t, "ID2", "Clip_thumbnail.png", "metadata.json")
	_, err = OriginalPath(library, Item{ID: "ID2", Name: "Clip", Ext: "png"})
	require.ErrorIs(t, err, ErrFileNotFound)
}

func TestOriginalPathMatchesNamesAcrossUnicodeForms(t *testing.T) {
	// Stored decomposed (as on some SMB volumes); Eagle reports the composed form.
	library, dir := writeItemFiles(t, "ID1", "YūKi.jpg", "Other.jpg", "YūKi_thumbnail.png")
	original, err := OriginalPath(library, Item{ID: "ID1", Name: "YūKi", Ext: "JPG"})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "YūKi.jpg"), original)
}

func TestOriginalPathEdgeCases(t *testing.T) {
	// An original whose own name ends in _thumbnail is found by exact name.
	library, dir := writeItemFiles(t, "ID1", "cover_thumbnail.png", "cover_thumbnail_thumbnail.png")
	original, err := OriginalPath(library, Item{ID: "ID1", Name: "cover_thumbnail", Ext: "png"})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "cover_thumbnail.png"), original)

	// Ambiguous: two candidates and neither matches the name.
	library, _ = writeItemFiles(t, "ID2", "a.jpg", "b.jpg")
	_, err = OriginalPath(library, Item{ID: "ID2", Name: "c", Ext: "jpg"})
	require.ErrorIs(t, err, ErrFileNotFound)

	// Unsafe or missing identifiers never touch the filesystem.
	for _, item := range []Item{{ID: "../ID1", Name: "a", Ext: "jpg"}, {ID: "ID1", Name: "a", Ext: "../x"}, {ID: "", Name: "a", Ext: "jpg"}} {
		_, err = OriginalPath(library, item)
		require.ErrorIs(t, err, ErrFileNotFound)
	}
	_, err = OriginalPath("", Item{ID: "ID1", Name: "a", Ext: "jpg"})
	require.ErrorIs(t, err, ErrFileNotFound)
}
