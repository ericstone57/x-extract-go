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

	metadataPath := SidecarPath(filePath)
	return os.WriteFile(metadataPath, data, 0644)
}

// illegalFilenameChars contains characters that are problematic for filesystems.
var illegalFilenameChars = []rune{'<', '>', ':', '"', '/', '\\', '|', '?', '*'}

var reservedWindowsNames = []string{
	"CON", "PRN", "AUX", "NUL",
	"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
}

// AnalyzeFilename checks name against filesystem compatibility rules and
// returns the detected issues along with a sanitized name (at most maxLen bytes).
// When no changes are needed, issues is nil and name is returned unchanged.
func AnalyzeFilename(name string, maxLen int) ([]string, string) {
	if strings.TrimSpace(name) == "" {
		return []string{"empty name"}, "unnamed_item"
	}

	var issues []string
	proposed := name

	// Replace illegal characters with dashes.
	for _, c := range illegalFilenameChars {
		if strings.ContainsRune(proposed, c) {
			issues = append(issues, fmt.Sprintf("illegal char '%c'", c))
			proposed = strings.ReplaceAll(proposed, string(c), "-")
		}
	}

	// Trim trailing dots and spaces.
	if strings.HasSuffix(proposed, ".") || strings.HasSuffix(proposed, " ") {
		issues = append(issues, "trailing dot/space")
		proposed = strings.TrimRight(proposed, ". ")
	}

	// Trim leading spaces.
	if strings.HasPrefix(proposed, " ") {
		issues = append(issues, "leading space")
		proposed = strings.TrimLeft(proposed, " ")
	}

	// Truncate if exceeding maxLen bytes, preserving the file extension and valid UTF-8.
	if maxLen > 0 && len(proposed) > maxLen {
		issues = append(issues, fmt.Sprintf("too long (%d bytes)", len(proposed)))
		const ellipsis = "…" // U+2026, 3 bytes in UTF-8
		ext := filepath.Ext(proposed)
		if ext != "" {
			maxBaseLen := maxLen - len(ext) - len(ellipsis)
			if maxBaseLen < 1 {
				maxBaseLen = 1
			}
			baseName := strings.TrimSuffix(proposed, ext)
			if len(baseName) > maxBaseLen {
				proposed = trimToValidUTF8(baseName[:maxBaseLen]) + ellipsis + ext
			} else {
				proposed = baseName + ellipsis + ext
			}
		} else {
			cut := maxLen - len(ellipsis)
			if cut < 0 {
				cut = 0
			}
			proposed = trimToValidUTF8(proposed[:cut]) + ellipsis
		}
	}

	// Prepend "_" to reserved Windows device names.
	base := strings.Split(proposed, ".")[0]
	for _, r := range reservedWindowsNames {
		if strings.EqualFold(base, r) {
			issues = append(issues, fmt.Sprintf("reserved Windows name '%s'", r))
			proposed = "_" + proposed
			break
		}
	}

	// Final safety: if sanitization emptied the name, use a placeholder.
	if strings.TrimSpace(proposed) == "" {
		return []string{"name became empty after sanitization"}, "unnamed_item"
	}

	if proposed == name {
		return nil, name
	}
	return issues, proposed
}

func trimToValidUTF8(s string) string {
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// SanitizeFilename sanitizes a filename for filesystem compatibility using
// AnalyzeFilename with the default 180-byte limit.
func SanitizeFilename(name string) string {
	_, proposed := AnalyzeFilename(name, 180)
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
