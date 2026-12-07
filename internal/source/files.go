package source

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// MediaExtensions is the canonical list of supported media file extensions.
// Used by IsMediaFile and file-finding functions across all downloaders.
var MediaExtensions = map[string]bool{
	".mp4":  true,
	".mkv":  true,
	".avi":  true,
	".mov":  true,
	".webm": true,
	".m4v":  true,
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".gif":  true,
	".webp": true,
}

// IsMediaFile checks if a file is a media file based on its extension.
// Excludes metadata files like .info.json.
func IsMediaFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return MediaExtensions[ext]
}

// FileExists checks if a file or directory exists at the given path.
func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// CopyFile streams src to dst without buffering the full file in memory.
func CopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return nil
}

// MoveFile moves a file from src to dst.
// Tries os.Rename first; if that fails (e.g., cross-device), falls back to copy+delete.
func MoveFile(src, dst string) error {
	if err := os.Rename(src, dst); err != nil {
		// Rename failed (possibly cross-device), try copy and delete
		if err := CopyFile(src, dst); err != nil {
			return fmt.Errorf("failed to move file %s to %s: %w", src, dst, err)
		}
		os.Remove(src)
	}
	return nil
}

// GetStringFromMap safely extracts a string value from a map[string]interface{}.
// Returns empty string if the key doesn't exist or the value is not a string.
func GetStringFromMap(data map[string]interface{}, key string) string {
	if val, ok := data[key].(string); ok {
		return val
	}
	return ""
}

// GetFirstStringFromMap returns the first non-empty string value found in data
// for the given keys, in order. Returns "" if none match.
func GetFirstStringFromMap(data map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v := GetStringFromMap(data, k); v != "" {
			return v
		}
	}
	return ""
}

// WriteInfoJSON writes a MediaMetadata as a yt-dlp compatible .info.json file next to the media file.
// metadataPath is derived from filePath by replacing the extension with .info.json.
func WriteInfoJSON(filePath string, meta *domain.MediaMetadata) error {
	ext := strings.TrimPrefix(filepath.Ext(filePath), ".")
	m := meta.ToFileMap(filePath, ext)

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal info.json: %w", err)
	}

	metadataPath := strings.TrimSuffix(filePath, filepath.Ext(filePath)) + ".info.json"
	return os.WriteFile(metadataPath, data, 0644)
}

// illegalFilenameChars contains characters that are problematic for filesystems.
var illegalFilenameChars = []rune{'<', '>', ':', '"', '/', '\\', '|', '?', '*'}

// SanitizeFilename sanitizes a filename for filesystem compatibility using the same
// rules as the eagle-rename command. It:
//   - Replaces illegal characters (< > : " / \ | ? *) with dashes
//   - Trims leading spaces and trailing dots/spaces
//   - Truncates names exceeding 180 bytes, appending "…" and preserving the extension
//   - Prepends "_" to reserved Windows names (CON, PRN, AUX, NUL, COM1-9, LPT1-9)
//
// The sanitized name is returned unchanged when no modifications are needed.
func SanitizeFilename(name string) string {
	if strings.TrimSpace(name) == "" {
		return "unnamed_item"
	}

	proposed := name

	// Replace illegal characters with dashes.
	for _, c := range illegalFilenameChars {
		proposed = strings.ReplaceAll(proposed, string(c), "-")
	}

	// Trim trailing dots and spaces.
	proposed = strings.TrimRight(proposed, ". ")

	// Trim leading spaces.
	proposed = strings.TrimLeft(proposed, " ")

	// Truncate if exceeding 180 bytes, preserving the file extension.
	const maxLen = 180
	if len(proposed) > maxLen {
		ellipsis := "…" // U+2026, 3 bytes in UTF-8
		ellipsisLen := len(ellipsis)
		ext := filepath.Ext(proposed)
		if ext != "" {
			maxBaseLen := maxLen - len(ext) - ellipsisLen
			if maxBaseLen < 1 {
				maxBaseLen = 1
			}
			baseName := strings.TrimSuffix(proposed, ext)
			if len(baseName) > maxBaseLen {
				truncated := baseName[:maxBaseLen]
				for len(truncated) > 0 && !utf8.ValidString(truncated) {
					truncated = truncated[:len(truncated)-1]
				}
				proposed = truncated + ellipsis + ext
			} else {
				proposed = baseName + ellipsis + ext
			}
		} else {
			truncated := proposed[:maxLen-ellipsisLen]
			for len(truncated) > 0 && !utf8.ValidString(truncated) {
				truncated = truncated[:len(truncated)-1]
			}
			proposed = truncated + ellipsis
		}
	}

	// Prepend "_" to reserved Windows device names.
	reserved := []string{
		"CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
	}
	base := strings.Split(proposed, ".")[0]
	for _, r := range reserved {
		if strings.EqualFold(base, r) {
			proposed = "_" + proposed
			break
		}
	}

	// Final safety: if sanitization emptied the name, use a placeholder.
	if strings.TrimSpace(proposed) == "" {
		return "unnamed_item"
	}

	return proposed
}

// MediaFiles lists the media files under dir, in walk order.
func MediaFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && IsMediaFile(path) {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// ReadJSONMap decodes a JSON object file, reporting whether it succeeded.
func ReadJSONMap(path string) (map[string]interface{}, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var m map[string]interface{}
	if json.Unmarshal(data, &m) != nil {
		return nil, false
	}
	return m, true
}
