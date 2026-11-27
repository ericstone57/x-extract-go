// Package threads downloads media from Threads post pages.
package threads

import (
	"context"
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
	"github.com/yourusername/x-extract-go/internal/source"
	htmlparser "golang.org/x/net/html"
)

// Source downloads media from public Threads post pages without external tools.
type Source struct {
	cookiesDir string
	httpClient *http.Client
}

type threadsPageMetadata struct {
	Title       string
	Description string
	Canonical   string
	MediaURLs   []string
}

// New returns the Threads source.
func New(cookiesDir string) *Source {
	return &Source{cookiesDir: cookiesDir, httpClient: &http.Client{Timeout: 60 * time.Second}}
}

func (s *Source) Platform() domain.Platform { return domain.PlatformThreads }

func (s *Source) Match(u *url.URL) bool {
	return source.HostIs(u, "threads.com", "threads.net")
}

// Validate accepts post pages only; profiles have no single post to save.
func (s *Source) Validate(rawURL string) error {
	if extractThreadsShortcode(rawURL) == "" {
		return fmt.Errorf("Threads support currently expects a post URL (/@user/post/{shortcode}): %s", rawURL)
	}
	return nil
}

func (s *Source) Download(ctx context.Context, job *source.Job) (*source.Result, error) {
	job.Logf("$ threads-native %s", job.Task.URL)
	job.Logf("[threads] fetching page metadata")
	pageHTML, err := s.fetchPage(ctx, job.Task.URL)
	if err != nil {
		return nil, err
	}
	page, err := extractThreadsPageMetadata(pageHTML)
	if err != nil {
		return nil, err
	}
	if page.Canonical == "" {
		page.Canonical = job.Task.URL
	}
	if len(page.MediaURLs) == 0 {
		return nil, fmt.Errorf("no downloadable media found on Threads page")
	}
	files := make([]string, 0, len(page.MediaURLs))
	for i, mediaURL := range page.MediaURLs {
		job.Logf("[threads] downloading %s", mediaURL)
		file, err := s.downloadMedia(ctx, mediaURL, job.Dir, job.Task.URL, i)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return &source.Result{Files: files, Meta: buildThreadsMediaMetadata(job.Task.URL, page, files)}, nil
}

// CompletedMatcher recognises threads_<shortcode>_<n>.<ext> files.
func (s *Source) CompletedMatcher(rawURL string) func(string) bool {
	code := extractThreadsShortcode(rawURL)
	if code == "" {
		return nil
	}
	return func(name string) bool {
		parts := strings.Split(strings.TrimSuffix(name, filepath.Ext(name)), "_")
		return len(parts) >= 3 && parts[0] == "threads" && parts[1] == code
	}
}

func (s *Source) fetchPage(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("create Threads request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	s.addCookieHeader(req)

	resp, err := s.httpClient.Do(req)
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

func (s *Source) downloadMedia(ctx context.Context, mediaURL, downloadDir, pageURL string, index int) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return "", fmt.Errorf("create media request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36")
	req.Header.Set("Referer", pageURL)

	resp, err := s.httpClient.Do(req)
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
	filename := source.SanitizeFilename(fmt.Sprintf("threads_%s_%02d%s", shortcode, index+1, ext))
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

func (s *Source) addCookieHeader(req *http.Request) {
	cookieFile := source.CookieFile(s.cookiesDir, req.URL.String())
	if cookieFile == "" {
		return
	}
	if header := cookiesForHost(cookieFile, req.URL.Hostname()); header != "" {
		req.Header.Set("Cookie", header)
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
		if source.MediaExtensions[ext] {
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
