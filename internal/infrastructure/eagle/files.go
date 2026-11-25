package eagle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Web API v2 has no endpoint that returns an item's file or thumbnail path
// (v1 had item/thumbnail). Eagle stores every item in
// <library>/images/<id>.info/ as "<name>.<ext>", plus "<name>_thumbnail.png"
// when it generated a preview, plus metadata.json. The helpers below find those
// files by listing that one folder. Listing (rather than joining name+ext) is
// needed because file names on some volumes (e.g. SMB shares) are stored in a
// different Unicode normalization than the name Eagle reports.

const thumbnailSuffix = "_thumbnail.png"

// ErrFileNotFound means the item folder has no matching file.
var ErrFileNotFound = errors.New("eagle item file not found")

// ItemDir returns the folder holding an item's files.
func ItemDir(libraryPath, id string) string {
	return filepath.Join(libraryPath, "images", id+".info")
}

// OriginalPath returns the path of the item's original file.
func OriginalPath(libraryPath string, item Item) (string, error) {
	return findItemFile(libraryPath, item, false)
}

// ThumbnailPath returns what v1 item/thumbnail returned: the generated
// "<name>_thumbnail.png" when Eagle made one, otherwise the original file.
func ThumbnailPath(libraryPath string, item Item) (string, error) {
	if path, err := findItemFile(libraryPath, item, true); err == nil {
		return path, nil
	}
	return findItemFile(libraryPath, item, false)
}

func findItemFile(libraryPath string, item Item, thumbnail bool) (string, error) {
	ext := strings.TrimPrefix(strings.TrimSpace(item.Ext), ".")
	if libraryPath == "" || item.ID == "" || strings.ContainsAny(item.ID, `/\`) || strings.Contains(item.ID, "..") {
		return "", ErrFileNotFound
	}
	if !thumbnail && (ext == "" || strings.ContainsAny(ext, `/\`)) {
		return "", ErrFileNotFound
	}
	dir := ItemDir(libraryPath, item.ID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	wantName := norm.NFC.String(item.Name)
	var matches []string
	var exact string
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		fileName := entry.Name()
		isThumb := strings.HasSuffix(fileName, thumbnailSuffix)
		path := filepath.Join(dir, fileName)
		if thumbnail {
			if !isThumb {
				continue
			}
			matches = append(matches, path)
			if norm.NFC.String(strings.TrimSuffix(fileName, thumbnailSuffix)) == wantName {
				exact = path
			}
			continue
		}
		if !strings.EqualFold(filepath.Ext(fileName), "."+ext) {
			continue
		}
		// An original may itself be named "x_thumbnail.png"; only an exact
		// name match can tell it apart from a generated preview.
		if norm.NFC.String(strings.TrimSuffix(fileName, filepath.Ext(fileName))) == wantName {
			exact = path
		} else if !isThumb {
			matches = append(matches, path)
		}
	}
	switch {
	case exact != "":
		return exact, nil
	case len(matches) == 1:
		return matches[0], nil
	default:
		return "", ErrFileNotFound
	}
}
