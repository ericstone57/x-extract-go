package logger

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
var safeDownloadIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

var ErrInvalidDownloadID = errors.New("invalid download id")

// ParsedProgress holds the key fields extracted from a downloader progress line.
type ParsedProgress struct {
	Percent    string `json:"percent,omitempty"`    // e.g. "31.7"
	Downloaded string `json:"downloaded,omitempty"` // e.g. "196.00 MB"
	Speed      string `json:"speed,omitempty"`      // e.g. "5.00 MB/s"
	ETA        string `json:"eta,omitempty"`        // e.g. "1m27s"
	Elapsed    string `json:"elapsed,omitempty"`    // e.g. "39s"
	Files      int    `json:"files,omitempty"`      // gallery-dl file count
	Message    string `json:"message,omitempty"`    // latest non-percent progress message
}

var (
	progressPercentRe    = regexp.MustCompile(`([\d.]+)%`)
	progressDownloadedRe = regexp.MustCompile(`\[([\d.]+\s*[KMGT]?B)\s+in`)
	progressSpeedRe      = regexp.MustCompile(`([\d.]+\s*[KMGT]?B/s)`)
	progressETARe        = regexp.MustCompile(`~ETA:\s*([\w:]+)`)
	progressElapsedRe    = regexp.MustCompile(`in\s+([\d.]+\w+)`)
	galleryDLMediaLineRe = regexp.MustCompile(`^/.+\.(?i:mp4|mkv|avi|mov|webm|m4v|jpg|jpeg|png|gif|webp)$`)
)

// parseProgressLine extracts structured progress from a single stripped log line.
// Returns nil if the line does not look like a progress update.
func parseProgressLine(line string) *ParsedProgress {
	// Must contain a percentage to be a progress line.
	pm := progressPercentRe.FindStringSubmatch(line)
	if pm == nil {
		return nil
	}
	p := &ParsedProgress{Percent: pm[1]}
	if m := progressDownloadedRe.FindStringSubmatch(line); m != nil {
		p.Downloaded = strings.TrimSpace(m[1])
	}
	if m := progressSpeedRe.FindStringSubmatch(line); m != nil {
		p.Speed = strings.TrimSpace(m[1])
	}
	if m := progressETARe.FindStringSubmatch(line); m != nil {
		p.ETA = strings.TrimSpace(m[1])
	}
	if m := progressElapsedRe.FindStringSubmatch(line); m != nil {
		p.Elapsed = strings.TrimSpace(m[1])
	}
	return p
}

func parseGalleryDLProgressLine(line string, fileCount int) (*ParsedProgress, int) {
	if galleryDLMediaLineRe.MatchString(line) {
		fileCount++
		return &ParsedProgress{
			Downloaded: fmt.Sprintf("%d files", fileCount),
			Files:      fileCount,
			Message:    fmt.Sprintf("Downloaded %s", filepath.Base(line)),
		}, fileCount
	}

	if strings.Contains(line, "(rate limit)") ||
		strings.Contains(line, "stopping gallery-dl") ||
		strings.Contains(line, "Partially downloaded") {
		message := line
		if fileCount > 0 {
			message = fmt.Sprintf("%s (%d files saved)", line, fileCount)
		}
		return &ParsedProgress{
			Downloaded: fmt.Sprintf("%d files", fileCount),
			Files:      fileCount,
			Message:    message,
		}, fileCount
	}

	return nil, fileCount
}

// LogEntry represents a parsed log entry
type LogEntry struct {
	Timestamp string                 `json:"timestamp"`
	Level     string                 `json:"level"`
	Message   string                 `json:"message"`
	Category  string                 `json:"category"`
	Fields    map[string]interface{} `json:"fields,omitempty"`
	Raw       bool                   `json:"raw,omitempty"` // True if this is raw text (not JSON)
}

// LogReader provides functionality to read and stream log files
type LogReader struct {
	logsDir string
}

// NewLogReader creates a new log reader
func NewLogReader(logsDir string) *LogReader {
	return &LogReader{
		logsDir: logsDir,
	}
}

// GetLogPath returns the path to a category log file for a specific date
func (lr *LogReader) GetLogPath(category LogCategory, date time.Time) string {
	dateStr := date.Format("20060102")
	filename := fmt.Sprintf("%s-%s.log", category, dateStr)
	return filepath.Join(lr.logsDir, filename)
}

// GetTodayLogPath returns the path to today's log file for a category
func (lr *LogReader) GetTodayLogPath(category LogCategory) string {
	return lr.GetLogPath(category, time.Now())
}

// GetDownloadLogPath returns the isolated per-download log file path.
func (lr *LogReader) GetDownloadLogPath(downloadID string) (string, error) {
	if downloadID == "" || !safeDownloadIDRe.MatchString(downloadID) {
		return "", ErrInvalidDownloadID
	}
	return filepath.Join(lr.logsDir, "dl-"+downloadID+".log"), nil
}

// isRawTextCategory returns true if the category uses raw text format
// Note: "download" and "stderr" are raw text logs written directly by downloaders
func isRawTextCategory(category LogCategory) bool {
	return category == "download" || category == "stderr"
}

// ReadLogs reads log entries from a category log file
func (lr *LogReader) ReadLogs(category LogCategory, date time.Time, limit int) ([]LogEntry, error) {
	logPath := lr.GetLogPath(category, date)

	file, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return []LogEntry{}, nil // Return empty slice if file doesn't exist
		}
		return nil, err
	}
	defer file.Close()

	var entries []LogEntry
	scanner := bufio.NewScanner(file)

	// Read all lines first
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	// Get last N lines if limit is specified
	startIdx := 0
	if limit > 0 && len(lines) > limit {
		startIdx = len(lines) - limit
	}

	// Parse log entries based on category format
	isRaw := isRawTextCategory(category)

	for i := startIdx; i < len(lines); i++ {
		line := lines[i]
		if line == "" {
			continue
		}

		var entry LogEntry

		if isRaw {
			// Raw text format (download logs)
			entry = lr.parseRawLogLine(line, category)
		} else {
			entry = parseJSONLogLine(line, category)
		}

		entries = append(entries, entry)
	}

	return entries, nil
}

// parseJSONLogLine reads one structured log line. It accepts slog's keys
// (time, level, msg) and those of files written before the switch to slog
// (ts, msg); every other key becomes a field. A line that is not JSON is
// kept as the message.
func parseJSONLogLine(line string, category LogCategory) LogEntry {
	entry := LogEntry{Level: "info", Message: line, Category: string(category)}
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return entry
	}
	take := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := raw[key].(string); ok {
				delete(raw, key)
				return value
			}
		}
		return ""
	}
	entry.Timestamp = take("time", "ts", "timestamp")
	if level := take("level"); level != "" {
		entry.Level = strings.ToLower(level)
	}
	entry.Message = take("msg", "message")
	if len(raw) > 0 {
		entry.Fields = raw
	}
	return entry
}

// parseRawLogLine parses a raw text log line into a LogEntry
func (lr *LogReader) parseRawLogLine(line string, category LogCategory) LogEntry {
	entry := LogEntry{
		Message:  line,
		Category: string(category),
		Raw:      true,
		Level:    "info",
	}

	// Try to extract timestamp from formatted lines like "[2006-01-02 15:04:05]"
	if strings.HasPrefix(line, "[") {
		if idx := strings.Index(line, "]"); idx > 0 {
			possibleTs := line[1:idx]
			if _, err := time.Parse("2006-01-02 15:04:05", possibleTs); err == nil {
				entry.Timestamp = possibleTs
				entry.Message = strings.TrimSpace(line[idx+1:])
			}
		}
	}

	// Detect log level from content
	if strings.Contains(line, "[STDERR]") || strings.Contains(line, "ERROR") || strings.Contains(line, "FAILED") {
		entry.Level = "error"
	} else if strings.Contains(line, "WARNING") || strings.Contains(line, "WARN") {
		entry.Level = "warn"
	} else if strings.HasPrefix(line, "===") {
		entry.Level = "debug" // Section markers
	}

	return entry
}

// ReadTodayLogs reads today's log entries for a category
func (lr *LogReader) ReadTodayLogs(category LogCategory, limit int) ([]LogEntry, error) {
	return lr.ReadLogs(category, time.Now(), limit)
}

// SearchLogs searches for log entries matching a query
func (lr *LogReader) SearchLogs(category LogCategory, date time.Time, query string, limit int) ([]LogEntry, error) {
	entries, err := lr.ReadLogs(category, date, 0) // Read all
	if err != nil {
		return nil, err
	}

	var filtered []LogEntry
	query = strings.ToLower(query)

	for _, entry := range entries {
		// Search in message and level
		if strings.Contains(strings.ToLower(entry.Message), query) ||
			strings.Contains(strings.ToLower(entry.Level), query) {
			filtered = append(filtered, entry)
		}
	}

	// Apply limit
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}

	return filtered, nil
}

// StripANSI removes ANSI escape sequences from a string.
func StripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

// GetDownloadProgress reads the tail of the per-download log file (dl-{id}.log),
// strips ANSI codes, and returns the most recent parsed progress fields.
// Each download has its own file so parallel downloads never interleave.
func (lr *LogReader) GetDownloadProgress(downloadID string) (*ParsedProgress, error) {
	logPath, err := lr.GetDownloadLogPath(downloadID)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var lastPercentProgress *ParsedProgress
	var lastGalleryProgress *ParsedProgress
	fileCount := 0

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		cleaned := strings.TrimSpace(StripANSI(scanner.Text()))
		if cleaned == "" {
			continue
		}
		if p := parseProgressLine(cleaned); p != nil {
			lastPercentProgress = p
		}
		if p, count := parseGalleryDLProgressLine(cleaned, fileCount); p != nil {
			fileCount = count
			lastGalleryProgress = p
		} else {
			fileCount = count
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	if lastPercentProgress != nil {
		return lastPercentProgress, nil
	}
	if lastGalleryProgress != nil {
		return lastGalleryProgress, nil
	}

	return nil, nil
}
