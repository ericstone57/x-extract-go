package infrastructure

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/pkg/logger"
	"go.uber.org/zap"
)

const galleryDLRateLimitMarker = "(rate limit)"

// GalleryDownloader implements Downloader for gallery-dl (catch-all for 100+ sites)
type GalleryDownloader struct {
	DownloadLogger // Embedded shared log file operations
	config         *domain.GalleryDLConfig
	incomingDir    string
	completedDir   string
	cookiesDir     string
	eventLogger    *logger.MultiLogger
}

// parseGalleryDLFilters reads key=value filter pairs from the Download.Metadata
// "gallerydl_filters" JSON field. Returns a map of key->value.
func parseGalleryDLFilters(metadata string) map[string]string {
	result := make(map[string]string)
	if metadata == "" {
		return result
	}
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(metadata), &data); err != nil {
		return result
	}
	if filtersStr, ok := data[domain.MetadataKeyGalleryFilters].(string); ok {
		for _, pair := range strings.Split(filtersStr, "|") {
			if kv := strings.SplitN(pair, "=", 2); len(kv) == 2 {
				result[kv[0]] = kv[1]
			}
		}
	}
	return result
}

// NewGalleryDownloader creates a new gallery-dl downloader.
// cookiesDir is the root cookies directory (typically $baseDir/cookies). When
// config.CookieFile is empty, the downloader auto-resolves a per-site cookie
// file at <cookiesDir>/<hostname>/default.cookie based on the download URL.
func NewGalleryDownloader(config *domain.GalleryDLConfig, incomingDir, completedDir, cookiesDir, logsDir string, eventLogger *logger.MultiLogger) *GalleryDownloader {
	return &GalleryDownloader{
		DownloadLogger: DownloadLogger{LogsDir: logsDir},
		config:         config,
		incomingDir:    incomingDir,
		completedDir:   completedDir,
		cookiesDir:     cookiesDir,
		eventLogger:    eventLogger,
	}
}

// resolveCookieFile returns the cookie file path to pass to gallery-dl for
// the given URL. Priority:
//  1. config.CookieFile (if set and exists) — explicit override wins.
//  2. <cookiesDir>/<hostname>/default.cookie (if it exists) — per-site auto.
//
// Returns "" if no cookie file is applicable.
func (d *GalleryDownloader) resolveCookieFile(rawURL string) string {
	if d.config.CookieFile != "" && FileExists(d.config.CookieFile) {
		return d.config.CookieFile
	}
	if d.cookiesDir == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	// Alias twitter.com → x.com: the app treats them as the same service
	// (see domain.PlatformX URL prefixes) and stores the cookie under x.com.
	if host == "twitter.com" {
		host = "x.com"
	}
	candidate := filepath.Join(d.cookiesDir, host, "default.cookie")
	if FileExists(candidate) {
		return candidate
	}
	return ""
}

// Platform returns the platform this downloader handles
func (d *GalleryDownloader) Platform() domain.Platform {
	return domain.PlatformGallery
}

// Validate validates if the downloader can handle the given URL
func (d *GalleryDownloader) Validate(url string) error {
	// Accept any HTTP/HTTPS URL - gallery-dl will decide if it can handle it
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("invalid URL: %s (must be http:// or https://)", url)
	}
	return nil
}

func (d *GalleryDownloader) buildArgs(download *domain.Download, downloadDir string) []string {
	// gallery-dl has no --restrict-filenames flag; use -o path-restrict=auto
	// for the equivalent behavior (strips characters unsafe for the local FS).
	args := []string{
		"-o", "path-restrict=auto",
		"--retries", fmt.Sprintf("%d", d.config.Retries),
		"-D", downloadDir,
	}

	if d.config.Sleep != "" {
		args = append(args, "--sleep", d.config.Sleep)
	}
	if d.config.SleepRequest != "" {
		args = append(args, "--sleep-request", d.config.SleepRequest)
	}
	if d.config.Sleep429 != "" {
		args = append(args, "--sleep-429", d.config.Sleep429)
	}

	// Write metadata if configured
	if d.config.WriteMetadata {
		args = append(args, "--write-metadata")
	}

	// Add cookie file — explicit config wins, else auto-resolve per-site.
	if cookieFile := d.resolveCookieFile(download.URL); cookieFile != "" {
		args = append(args, "--cookies", cookieFile)
	}

	// Add extra params if configured
	if d.config.ExtraParams != "" {
		for _, param := range strings.Fields(d.config.ExtraParams) {
			args = append(args, param)
		}
	}

	// For Twitter timeline URLs, inject gallery-dl -o key=value options
	if domain.DetectXURLType(download.URL) == domain.XURLTypeTimeline {
		filters := parseGalleryDLFilters(download.Metadata)

		// Emit known Twitter extractor keys first (declared order), then any
		// extra keys (sorted for determinism). The known list mirrors options
		// defined in gallery-dl's extractor/twitter.py (videos, previews,
		// replies, retweets, quoted, unique). Unknown keys are still forwarded
		// verbatim — gallery-dl ignores unrecognized -o options, so this is a
		// safe forward-compat path (e.g. date-min/date-max are accepted by
		// gallery-dl globally but the Twitter extractor does not honor them,
		// so they act as a no-op filter for Twitter timelines).
		knownOrder := []string{"videos", "previews", "replies", "retweets", "quoted", "unique"}
		known := make(map[string]bool, len(knownOrder))
		for _, k := range knownOrder {
			known[k] = true
		}
		for _, key := range knownOrder {
			if val, ok := filters[key]; ok {
				args = append(args, "-o", key+"="+val)
			}
		}
		var extraKeys []string
		for k := range filters {
			if !known[k] {
				extraKeys = append(extraKeys, k)
			}
		}
		sort.Strings(extraKeys)
		for _, key := range extraKeys {
			args = append(args, "-o", key+"="+filters[key])
		}
	}

	args = append(args, download.URL)

	return args
}

func isGalleryDLRateLimitLine(line string) bool {
	return strings.Contains(line, galleryDLRateLimitMarker)
}

func scanCommandOutput(r io.Reader, lines chan<- string, wg *sync.WaitGroup) {
	defer wg.Done()

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		lines <- scanner.Text()
	}
	if err := scanner.Err(); err != nil {
		lines <- fmt.Sprintf("[x-extract] failed to read gallery-dl output: %v", err)
	}
}

func (d *GalleryDownloader) runCommand(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd, output io.Writer) (bool, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, fmt.Errorf("open stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return false, fmt.Errorf("open stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return false, err
	}

	lines := make(chan string)
	var scanWG sync.WaitGroup
	scanWG.Add(2)
	go scanCommandOutput(stdout, lines, &scanWG)
	go scanCommandOutput(stderr, lines, &scanWG)

	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		scanWG.Wait()
		close(lines)
		done <- err
	}()

	rateLimitWaits := 0
	rateLimitStopped := false
	for line := range lines {
		fmt.Fprintln(output, line)
		if !isGalleryDLRateLimitLine(line) {
			continue
		}

		rateLimitWaits++
		if d.config.MaxRateLimitWaits > 0 && rateLimitWaits >= d.config.MaxRateLimitWaits && !rateLimitStopped {
			rateLimitStopped = true
			fmt.Fprintf(output, "[x-extract] stopping gallery-dl after %d rate-limit waits; already downloaded files will be preserved if possible\n", rateLimitWaits)
			cancel()
		}
	}

	return rateLimitStopped, <-done
}

func (d *GalleryDownloader) completeDownload(download *domain.Download, downloadDir string, downloadLog *os.File, progressCallback domain.DownloadProgressCallback, footerMessage string, success bool) error {
	// Find downloaded files in the download directory
	files, err := d.findDownloadedFiles(downloadDir)
	if err != nil {
		d.WriteLogFooter(downloadLog, false, fmt.Sprintf("Failed to find files: %v", err))
		return err
	}

	if len(files) == 0 {
		d.WriteLogFooter(downloadLog, false, "No files downloaded")
		return fmt.Errorf("no files downloaded")
	}

	// Move files from download dir to completed directory
	completedFiles, err := d.moveToCompleted(files, downloadDir)
	if err != nil {
		d.WriteLogFooter(downloadLog, false, fmt.Sprintf("Failed to move files: %v", err))
		return fmt.Errorf("failed to move files to completed: %w", err)
	}

	// Store metadata
	if d.config.WriteMetadata {
		if err := d.storeMetadata(download, completedFiles, downloadDir); err != nil {
			if d.eventLogger != nil {
				d.eventLogger.LogAppError("Failed to store gallery-dl metadata", zap.Error(err))
			}
		}
	}

	// Update download with file path (use first file if multiple)
	download.FilePath = completedFiles[0]

	if footerMessage == "" {
		footerMessage = fmt.Sprintf("Downloaded: %s", download.FilePath)
	}
	d.WriteLogFooter(downloadLog, success, footerMessage)
	if success {
		progressCallback("", 100)
	} else {
		progressCallback("", -1)
	}

	return nil
}

// Download downloads media using gallery-dl
func (d *GalleryDownloader) Download(ctx context.Context, download *domain.Download, progressCallback domain.DownloadProgressCallback) error {
	if err := d.Validate(download.URL); err != nil {
		return err
	}

	// Create a per-download temp directory inside incoming to isolate files
	downloadDir := filepath.Join(d.incomingDir, "gallery-dl-"+download.ID)
	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		return fmt.Errorf("failed to create download directory: %w", err)
	}
	defer os.RemoveAll(downloadDir) // Clean up temp dir after move

	args := d.buildArgs(download, downloadDir)

	// Create default callback if nil
	if progressCallback == nil {
		progressCallback = func(output string, percent float64) {}
	}

	// Open per-download log file so parallel downloads don't interleave.
	downloadLog, err := d.OpenDownloadLogFile(download.ID)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	defer downloadLog.Close()

	// Write command header to download log
	cmdLine := ShellEscapeCommand(d.config.GalleryDLBinary, args...)
	d.WriteLogHeader(downloadLog, download.ID, cmdLine)

	runCtx := ctx
	runCancel := func() {}
	if d.config.MaxRuntime > 0 {
		runCtx, runCancel = context.WithTimeout(ctx, d.config.MaxRuntime)
	}
	defer runCancel()

	// Execute gallery-dl. CommandContext ensures the process is killed if ctx is cancelled.
	cmd := exec.CommandContext(runCtx, d.config.GalleryDLBinary, args...)
	rateLimitStopped, err := d.runCommand(runCtx, runCancel, cmd, downloadLog)
	if err != nil {
		if rateLimitStopped {
			message := fmt.Sprintf("Partially downloaded: stopped after %d rate-limit waits", d.config.MaxRateLimitWaits)
			if completeErr := d.completeDownload(download, downloadDir, downloadLog, progressCallback, message, false); completeErr != nil {
				err = fmt.Errorf("gallery-dl stopped after repeated rate-limit waits and no partial files could be preserved: %w", err)
				return domain.NewNoRetryError(err)
			}
			return domain.NewNoRetryError(fmt.Errorf("gallery-dl stopped after repeated rate-limit waits; partial files preserved"))
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("gallery-dl timed out after %s: %w", d.config.MaxRuntime, err)
			d.WriteLogFooter(downloadLog, false, err.Error())
			progressCallback("", -1)
			return domain.NewNoRetryError(err)
		}
		d.WriteLogFooter(downloadLog, false, fmt.Sprintf("gallery-dl failed: %v", err))
		progressCallback("", -1)
		return fmt.Errorf("gallery-dl failed: %w", err)
	}

	return d.completeDownload(download, downloadDir, downloadLog, progressCallback, "", true)
}

// findDownloadedFiles finds all media files in the download directory (recursive)
func (d *GalleryDownloader) findDownloadedFiles(downloadDir string) ([]string, error) {
	var files []string

	err := filepath.Walk(downloadDir, func(path string, info os.FileInfo, err error) error {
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

// moveToCompleted moves media files from download dir to completed directory.
// Also moves corresponding .json metadata files created by gallery-dl.
func (d *GalleryDownloader) moveToCompleted(files []string, downloadDir string) ([]string, error) {
	var completedFiles []string

	if err := os.MkdirAll(d.completedDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create completed directory: %w", err)
	}

	for _, file := range files {
		filename := filepath.Base(file)
		destPath := filepath.Join(d.completedDir, filename)

		if err := MoveFile(file, destPath); err != nil {
			return nil, err
		}

		completedFiles = append(completedFiles, destPath)

		// Also move corresponding gallery-dl metadata .json file if it exists
		metaPath := file + ".json"
		if FileExists(metaPath) {
			metaDest := filepath.Join(d.completedDir, filepath.Base(metaPath))
			_ = MoveFile(metaPath, metaDest) // Best effort
		}
	}

	return completedFiles, nil
}

// storeMetadata reads gallery-dl's native metadata .json files, converts them
// to the unified MediaMetadata format, writes a single .info.json per media
// file, and deletes gallery-dl's native .json so only one metadata sidecar
// remains on disk — matching the convention used by the yt-dlp and Telegram
// downloaders.
func (d *GalleryDownloader) storeMetadata(download *domain.Download, completedFiles []string, downloadDir string) error {
	var meta *domain.MediaMetadata

	// Try to read gallery-dl's metadata .json file (one per media file,
	// named "<media>.<ext>.json"). Take the first successfully parsed one
	// as the source of rich metadata.
	for _, file := range completedFiles {
		metaPath := file + ".json"
		if data, err := os.ReadFile(metaPath); err == nil {
			var infoData map[string]interface{}
			if json.Unmarshal(data, &infoData) == nil {
				meta = d.buildRichMetadata(infoData, download.URL, completedFiles)
				break
			}
		}
	}

	// If no metadata file found, build minimal metadata
	if meta == nil {
		meta = d.buildMinimalMetadata(download.URL, completedFiles)
	}

	data, err := json.Marshal(meta.ToMap())
	if err != nil {
		return err
	}

	download.Metadata = string(data)

	// Write the unified .info.json sidecar and remove gallery-dl's native
	// .json (it has been consumed). Best-effort deletion — leftover files
	// are harmless but pollute the completed directory.
	for _, file := range completedFiles {
		WriteInfoJSON(file, meta)
		_ = os.Remove(file + ".json")
	}

	return nil
}

// buildRichMetadata extracts metadata from gallery-dl's .json metadata
func (d *GalleryDownloader) buildRichMetadata(infoData map[string]interface{}, url string, files []string) *domain.MediaMetadata {
	// gallery-dl metadata has different field names than yt-dlp
	// Common fields: category, subcategory, filename, extension, date
	category := GetStringFromMap(infoData, "category")
	subcategory := GetStringFromMap(infoData, "subcategory")

	title := GetFirstStringFromMap(infoData, "title", "filename")
	if title == "" {
		title = fmt.Sprintf("%s_%s", category, subcategory)
	}

	description := GetFirstStringFromMap(infoData, "description", "content")
	uploader := GetFirstStringFromMap(infoData, "author", "user", "username")
	uploaderID := GetFirstStringFromMap(infoData, "author_id", "user_id")
	webpageURL := GetFirstStringFromMap(infoData, "url")
	if webpageURL == "" {
		webpageURL = url
	}

	// Handle tags. Only content tags from the source are kept; the extractor
	// category (e.g. "instagram") and the downloader name ("gallery-dl") are
	// already captured in MediaMetadata.Extractor / Platform and would only
	// pollute user-facing tag lists.
	var tags []string
	if tagsRaw, ok := infoData["tags"].([]interface{}); ok {
		for _, tag := range tagsRaw {
			if tagStr, ok := tag.(string); ok {
				tags = append(tags, tagStr)
			}
		}
	}

	// Handle timestamp
	timestamp := time.Now().Unix()
	uploadDate := time.Now().Format("20060102")
	if dateStr := GetStringFromMap(infoData, "date"); dateStr != "" {
		if t, err := time.Parse("2006-01-02T15:04:05", dateStr); err == nil {
			timestamp = t.Unix()
			uploadDate = t.Format("20060102")
		} else if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
			timestamp = t.Unix()
			uploadDate = t.Format("20060102")
		}
	}

	return &domain.MediaMetadata{
		ID:           GetStringFromMap(infoData, "id"),
		Title:        title,
		Description:  description,
		Uploader:     uploader,
		UploaderID:   uploaderID,
		UploaderURL:  "",
		WebpageURL:   webpageURL,
		URL:          url,
		Timestamp:    timestamp,
		UploadDate:   uploadDate,
		Tags:         tags,
		Platform:     "gallery",
		Extractor:    category,
		ExtractorKey: category,
		Extension:    GetStringFromMap(infoData, "extension"),
		Files:        files,
	}
}

// buildMinimalMetadata creates basic metadata when gallery-dl metadata is not available
func (d *GalleryDownloader) buildMinimalMetadata(url string, files []string) *domain.MediaMetadata {
	// Try to extract something useful from the URL
	urlWithoutProtocol := strings.TrimPrefix(url, "https://")
	urlWithoutProtocol = strings.TrimPrefix(urlWithoutProtocol, "http://")

	parts := strings.SplitN(urlWithoutProtocol, "/", 3)
	site := ""
	if len(parts) > 0 {
		site = parts[0]
	}

	return &domain.MediaMetadata{
		ID:           "",
		Title:        filepath.Base(urlWithoutProtocol),
		Uploader:     "",
		UploaderID:   "",
		URL:          url,
		Timestamp:    time.Now().Unix(),
		UploadDate:   time.Now().Format("20060102"),
		Tags:         nil,
		Platform:     "gallery",
		Extractor:    site,
		ExtractorKey: site,
		Files:        files,
	}
}
