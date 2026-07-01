package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/pkg/logger"
	"go.uber.org/zap"
	htmlparser "golang.org/x/net/html"
)

// ThreadsDownloader downloads media from public Threads post pages.
type ThreadsDownloader struct {
	DownloadLogger
	incomingDir  string
	completedDir string
	cookiesDir   string
	eventLogger  *logger.MultiLogger
	httpClient   *http.Client
}

type threadsPageMetadata struct {
	Title       string
	Description string
	Canonical   string
	MediaURLs   []string
}

// NewThreadsDownloader creates a downloader for Threads post URLs.
func NewThreadsDownloader(incomingDir, completedDir, cookiesDir, logsDir string, eventLogger *logger.MultiLogger) *ThreadsDownloader {
	return &ThreadsDownloader{
		DownloadLogger: DownloadLogger{LogsDir: logsDir},
		incomingDir:    incomingDir,
		completedDir:   completedDir,
		cookiesDir:     cookiesDir,
		eventLogger:    eventLogger,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

func (d *ThreadsDownloader) Platform() domain.Platform {
	return domain.PlatformThreads
}

func (d *ThreadsDownloader) Validate(rawURL string) error {
	if domain.DetectThreadsURLType(rawURL) != domain.ThreadsURLTypePost {
		return fmt.Errorf("unsupported Threads URL: %s (expected /@user/post/{shortcode})", rawURL)
	}
	return nil
}

func (d *ThreadsDownloader) Download(ctx context.Context, download *domain.Download, progressCallback domain.DownloadProgressCallback) error {
	if err := d.Validate(download.URL); err != nil {
		return err
	}
	if progressCallback == nil {
		progressCallback = func(output string, percent float64) {}
	}

	downloadDir := filepath.Join(d.incomingDir, "threads-"+download.ID)
	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		return fmt.Errorf("failed to create download directory: %w", err)
	}
	defer os.RemoveAll(downloadDir)

	downloadLog, err := d.OpenDownloadLogFile(download.ID)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	defer downloadLog.Close()

	d.WriteLogHeader(downloadLog, download.ID, fmt.Sprintf("threads-native %s", download.URL))
	fmt.Fprintln(downloadLog, "[threads] fetching page metadata")
	progressCallback("fetching Threads page", 5)

	pageHTML, err := d.fetchPage(ctx, download.URL)
	if err != nil {
		d.WriteLogFooter(downloadLog, false, err.Error())
		progressCallback("", -1)
		return err
	}

	meta, err := extractThreadsPageMetadata(pageHTML)
	if err != nil {
		d.WriteLogFooter(downloadLog, false, err.Error())
		progressCallback("", -1)
		return err
	}
	if meta.Canonical == "" {
		meta.Canonical = download.URL
	}
	if len(meta.MediaURLs) == 0 {
		err := fmt.Errorf("no downloadable media found on Threads page")
		d.WriteLogFooter(downloadLog, false, err.Error())
		progressCallback("", -1)
		return err
	}

	completedFiles := make([]string, 0, len(meta.MediaURLs))
	for i, mediaURL := range meta.MediaURLs {
		percent := 10 + float64(i)*80/float64(len(meta.MediaURLs))
		progressCallback(fmt.Sprintf("downloading media %d/%d", i+1, len(meta.MediaURLs)), percent)
		fmt.Fprintf(downloadLog, "[threads] downloading %s\n", mediaURL)

		filePath, err := d.downloadMedia(ctx, mediaURL, downloadDir, download.URL, i)
		if err != nil {
			d.WriteLogFooter(downloadLog, false, err.Error())
			progressCallback("", -1)
			return err
		}

		completedPath, err := d.moveMediaToCompleted(filePath)
		if err != nil {
			d.WriteLogFooter(downloadLog, false, err.Error())
			progressCallback("", -1)
			return err
		}
		completedFiles = append(completedFiles, completedPath)
	}

	mediaMeta := buildThreadsMediaMetadata(download.URL, meta, completedFiles)
	data, err := json.Marshal(mediaMeta.ToMap())
	if err != nil {
		d.WriteLogFooter(downloadLog, false, fmt.Sprintf("failed to marshal metadata: %v", err))
		progressCallback("", -1)
		return err
	}
	download.Metadata = string(data)
	download.FilePath = completedFiles[0]

	for _, file := range completedFiles {
		if err := WriteInfoJSON(file, mediaMeta); err != nil && d.eventLogger != nil {
			d.eventLogger.LogAppError("Failed to write Threads metadata", zap.Error(err))
		}
	}

	d.WriteLogFooter(downloadLog, true, fmt.Sprintf("Downloaded: %s", download.FilePath))
	progressCallback("", 100)
	return nil
}

func (d *ThreadsDownloader) fetchPage(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("create Threads request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	d.addCookieHeader(req)

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch Threads page: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("fetch Threads page: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 25*1024*1024))
	if err != nil {
		return "", fmt.Errorf("read Threads page: %w", err)
	}
	return string(body), nil
}

func (d *ThreadsDownloader) downloadMedia(ctx context.Context, mediaURL, downloadDir, pageURL string, index int) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return "", fmt.Errorf("create media request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36")
	req.Header.Set("Referer", pageURL)

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download Threads media: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("download Threads media: HTTP %d", resp.StatusCode)
	}

	ext := mediaExtension(mediaURL, resp.Header.Get("Content-Type"))
	shortcode := extractThreadsShortcode(pageURL)
	if shortcode == "" {
		shortcode = "post"
	}
	filename := SanitizeFilename(fmt.Sprintf("threads_%s_%02d%s", shortcode, index+1, ext))
	filePath := filepath.Join(downloadDir, filename)

	out, err := os.Create(filePath)
	if err != nil {
		return "", fmt.Errorf("create media file: %w", err)
	}
	defer out.Close()

	if _, err := io.Copy(out, resp.Body); err != nil {
		return "", fmt.Errorf("write media file: %w", err)
	}
	return filePath, nil
}

func (d *ThreadsDownloader) moveMediaToCompleted(filePath string) (string, error) {
	if err := os.MkdirAll(d.completedDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create completed directory: %w", err)
	}

	destPath := filepath.Join(d.completedDir, filepath.Base(filePath))
	if err := MoveFile(filePath, destPath); err != nil {
		return "", err
	}
	return destPath, nil
}

func (d *ThreadsDownloader) resolveCookieFile() string {
	if d.cookiesDir == "" {
		return ""
	}
	candidate := filepath.Join(d.cookiesDir, "threads.com", "default.cookie")
	if FileExists(candidate) {
		return candidate
	}
	return ""
}

func (d *ThreadsDownloader) addCookieHeader(req *http.Request) {
	cookieFile := d.resolveCookieFile()
	if cookieFile == "" || req.URL == nil {
		return
	}

	cookieHeader := cookiesForHost(cookieFile, req.URL.Hostname())
	if cookieHeader != "" {
		req.Header.Set("Cookie", cookieHeader)
	}
}

func cookiesForHost(cookieFile, host string) string {
	data, err := os.ReadFile(cookieFile)
	if err != nil {
		return ""
	}

	host = strings.ToLower(strings.TrimPrefix(host, "."))
	var pairs []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "# ") {
			continue
		}
		line = strings.TrimPrefix(line, "#HttpOnly_")
		fields := strings.Split(line, "\t")
		if len(fields) < 7 {
			continue
		}

		domain := strings.ToLower(strings.TrimPrefix(fields[0], "."))
		if domain == "" || (host != domain && !strings.HasSuffix(host, "."+domain)) {
			continue
		}
		name, value := fields[5], fields[6]
		if name != "" {
			pairs = append(pairs, name+"="+value)
		}
	}

	return strings.Join(pairs, "; ")
}

func extractThreadsPageMetadata(pageHTML string) (*threadsPageMetadata, error) {
	doc, err := htmlparser.Parse(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse Threads page: %w", err)
	}

	values := make(map[string][]string)
	var canonical string
	var walk func(*htmlparser.Node)
	walk = func(n *htmlparser.Node) {
		if n.Type == htmlparser.ElementNode {
			switch n.Data {
			case "meta":
				key, content := metaKeyAndContent(n)
				if key != "" && content != "" {
					values[key] = append(values[key], html.UnescapeString(content))
				}
			case "link":
				rel, href := attrValue(n, "rel"), attrValue(n, "href")
				if rel == "canonical" && href != "" {
					canonical = html.UnescapeString(href)
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	mediaURLs := make([]string, 0)
	for _, key := range []string{"og:video", "og:video:url", "og:video:secure_url", "twitter:player:stream", "og:image", "twitter:image"} {
		mediaURLs = append(mediaURLs, values[key]...)
	}
	mediaURLs = append(mediaURLs, extractThreadsMediaURLsFromText(pageHTML)...)

	meta := &threadsPageMetadata{
		Title:       firstNonEmpty(values["og:title"], values["twitter:title"]),
		Description: firstNonEmpty(values["og:description"], values["description"], values["twitter:description"]),
		Canonical:   canonical,
		MediaURLs:   dedupeHTTPURLs(mediaURLs),
	}
	return meta, nil
}

func metaKeyAndContent(n *htmlparser.Node) (string, string) {
	content := attrValue(n, "content")
	if content == "" {
		return "", ""
	}
	if property := attrValue(n, "property"); property != "" {
		return property, content
	}
	if name := attrValue(n, "name"); name != "" {
		return name, content
	}
	return "", ""
}

func attrValue(n *htmlparser.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func firstNonEmpty(groups ...[]string) string {
	for _, group := range groups {
		for _, value := range group {
			if strings.TrimSpace(value) != "" {
				return value
			}
		}
	}
	return ""
}

var threadsMediaURLPattern = regexp.MustCompile(`https?(?::\\?/\\?/|://)[^"'<>\s]+`)

func extractThreadsMediaURLsFromText(text string) []string {
	matches := threadsMediaURLPattern.FindAllString(text, -1)
	urls := make([]string, 0, len(matches))
	for _, match := range matches {
		candidate := normalizeEscapedURL(match)
		u, err := url.Parse(candidate)
		if err != nil || u.Scheme == "" || u.Host == "" {
			continue
		}
		host := strings.ToLower(u.Host)
		if !strings.Contains(host, "cdninstagram.com") && !strings.Contains(host, "fbcdn.net") {
			continue
		}
		if strings.Contains(u.Path, "/v/t") && mediaExtension(candidate, "") != ".bin" {
			urls = append(urls, candidate)
		}
	}
	return urls
}

func normalizeEscapedURL(raw string) string {
	replacer := strings.NewReplacer(
		`\/`, `/`,
		`\u0026`, "&",
		`\u0025`, "%",
		`\u003d`, "=",
	)
	return html.UnescapeString(replacer.Replace(raw))
}

func dedupeHTTPURLs(values []string) []string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(values))
	for _, value := range values {
		normalized := normalizeEscapedURL(strings.TrimSpace(value))
		u, err := url.Parse(normalized)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		result = append(result, normalized)
	}
	return result
}

func mediaExtension(rawURL, contentType string) string {
	if u, err := url.Parse(rawURL); err == nil {
		ext := strings.ToLower(filepath.Ext(u.Path))
		if MediaExtensions[ext] {
			return ext
		}
	}

	contentType = strings.ToLower(strings.Split(contentType, ";")[0])
	switch contentType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "video/quicktime":
		return ".mov"
	default:
		return ".bin"
	}
}

func extractThreadsShortcode(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "post" {
			return parts[i+1]
		}
	}
	return ""
}

func buildThreadsMediaMetadata(rawURL string, meta *threadsPageMetadata, files []string) *domain.MediaMetadata {
	title := meta.Title
	if title == "" {
		title = meta.Description
	}
	if title == "" {
		title = extractThreadsShortcode(rawURL)
	}

	ext := ""
	if len(files) > 0 {
		ext = strings.TrimPrefix(filepath.Ext(files[0]), ".")
	}

	return &domain.MediaMetadata{
		ID:           extractThreadsShortcode(rawURL),
		Title:        title,
		Description:  meta.Description,
		WebpageURL:   meta.Canonical,
		URL:          rawURL,
		Timestamp:    time.Now().Unix(),
		UploadDate:   time.Now().Format("20060102"),
		Tags:         []string{"threads"},
		Platform:     string(domain.PlatformThreads),
		Extractor:    "threads",
		ExtractorKey: "Threads",
		Extension:    ext,
		Files:        files,
	}
}
