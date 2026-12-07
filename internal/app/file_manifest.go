package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
)

// FileManifestService resolves completed download files while keeping access scoped.
type FileManifestService struct {
	completedDir string
	incomingDir  string
	// ImportedSubdir is the Eagle import folder under completedDir
	// (config eagle.imported_subdir); empty means the default.
	ImportedSubdir string
	eagleAPI       *eagle.Client
	lookupSlot     chan struct{}
}

// NewFileManifestService creates a completed-file manifest resolver.
func NewFileManifestService(completedDir, incomingDir string) *FileManifestService {
	return &FileManifestService{
		completedDir: completedDir,
		incomingDir:  incomingDir,
		lookupSlot:   make(chan struct{}, 1),
	}
}

// BuildContext bounds the caller's wait even when a mounted volume stops answering.
// A blocked filesystem call keeps the single slot until it returns, preventing
// repeated clicks from accumulating stuck filesystem workers.
func (s *FileManifestService) BuildContext(ctx context.Context, download *domain.Download) ([]domain.DownloadFile, error) {
	select {
	case s.lookupSlot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	type result struct {
		files []domain.DownloadFile
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-s.lookupSlot }()
		files, err := s.build(ctx, download)
		done <- result{files, err}
	}()
	select {
	case r := <-done:
		return r.files, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SetEagleAPI enables Eagle API lookup for files that were imported.
func (s *FileManifestService) SetEagleAPI(endpoint, token string) {
	s.SetEagleClient(eagle.NewClient(endpoint, token, &http.Client{Timeout: 10 * time.Second}))
}

// SetEagleClient enables Eagle API lookup through an existing client.
func (s *FileManifestService) SetEagleClient(client *eagle.Client) {
	s.eagleAPI = client
}

// Build returns existing files referenced by the download record and metadata.
func (s *FileManifestService) Build(download *domain.Download) ([]domain.DownloadFile, error) {
	return s.build(context.Background(), download)
}

func (s *FileManifestService) build(ctx context.Context, download *domain.Download) ([]domain.DownloadFile, error) {
	candidates := s.fileCandidates(download)
	seen := make(map[string]bool)
	paths := make([]string, 0, len(candidates))

	for _, candidate := range candidates {
		for _, path := range s.expandCandidate(candidate) {
			absPath, err := filepath.Abs(path)
			if err != nil {
				continue
			}
			if seen[absPath] || !s.isAllowedFile(absPath) {
				continue
			}
			info, err := os.Stat(absPath)
			if err != nil || info.IsDir() {
				continue
			}
			seen[absPath] = true
			paths = append(paths, absPath)
		}
	}

	sort.Strings(paths)
	files := s.downloadFilesFromPaths(download.ID, paths, true)
	if len(files) == 0 {
		files = s.downloadFilesFromPaths(download.ID, s.eagleFileCandidates(ctx, download), false)
	}

	return files, nil
}

func (s *FileManifestService) downloadFilesFromPaths(downloadID string, paths []string, enforceRoots bool) []domain.DownloadFile {
	seen := make(map[string]bool, len(paths))
	files := make([]domain.DownloadFile, 0, len(paths))
	for _, path := range paths {
		absPath, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		if seen[absPath] || (enforceRoots && !s.isAllowedFile(absPath)) {
			continue
		}
		info, err := os.Stat(absPath)
		if err != nil {
			continue
		}
		if info.IsDir() {
			continue
		}
		seen[absPath] = true
		id := strconv.Itoa(len(files))
		contentType := DetectContentType(absPath)
		files = append(files, domain.DownloadFile{
			ID:          id,
			Name:        filepath.Base(absPath),
			Path:        absPath,
			Size:        info.Size(),
			ContentType: contentType,
			Previewable: IsPreviewableContentType(contentType),
			PreviewURL:  fmt.Sprintf("/api/v1/downloads/%s/files/%s/preview", downloadID, id),
			DownloadURL: fmt.Sprintf("/api/v1/downloads/%s/files/%s/download", downloadID, id),
			ModifiedAt:  info.ModTime(),
		})
	}
	return files
}

func (s *FileManifestService) fileCandidates(download *domain.Download) []string {
	candidates := make([]string, 0, 8)
	if download.FilePath != "" {
		candidates = append(candidates, download.FilePath)
	}

	if download.Metadata == "" {
		return candidates
	}

	var metadata struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(download.Metadata), &metadata); err != nil {
		return candidates
	}
	candidates = append(candidates, metadata.Files...)
	return candidates
}

func (s *FileManifestService) expandCandidate(candidate string) []string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return nil
	}

	paths := []string{candidate}
	if !filepath.IsAbs(candidate) {
		paths = []string{
			filepath.Join(s.completedDir, candidate),
			filepath.Join(s.incomingDir, candidate),
		}
	}

	var expanded []string
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			if importedPath := s.importedCandidate(path); importedPath != "" {
				if importedInfo, importedErr := os.Stat(importedPath); importedErr == nil && !importedInfo.IsDir() {
					expanded = append(expanded, importedPath)
				}
			}
			continue
		}
		if !info.IsDir() {
			expanded = append(expanded, path)
			continue
		}

		_ = filepath.WalkDir(path, func(childPath string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			if IsMetadataSidecar(childPath) {
				return nil
			}
			expanded = append(expanded, childPath)
			return nil
		})
	}
	return expanded
}

func (s *FileManifestService) importedCandidate(path string) string {
	if s.completedDir == "" {
		return ""
	}
	absCompletedDir, err := filepath.Abs(s.completedDir)
	if err != nil {
		return ""
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(absCompletedDir, absPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return ""
	}
	imported := s.ImportedSubdir
	if imported == "" {
		imported = domain.DefaultImportedSubdir
	}
	if strings.HasPrefix(rel, imported+string(filepath.Separator)) {
		return ""
	}
	return filepath.Join(absCompletedDir, imported, filepath.Base(path))
}

type eagleManifestItem struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// eagleFileCandidates finds the original files of Eagle items whose source URL
// matches the download. Web API v2 returns no file paths, so the file is read
// from the item's folder in the open library (see eagle.OriginalPath).
func (s *FileManifestService) eagleFileCandidates(ctx context.Context, download *domain.Download) []string {
	if !s.eagleAPI.Configured() {
		return nil
	}

	sourceURLs := sourceURLsFromDownload(download)
	if len(sourceURLs) == 0 {
		return nil
	}

	libraryPath := ""
	seenKeywords := make(map[string]bool)
	seenFiles := make(map[string]bool)
	paths := make([]string, 0)

	for _, keyword := range eagleSearchKeywords(sourceURLs) {
		if keyword == "" || seenKeywords[keyword] {
			continue
		}
		seenKeywords[keyword] = true

		page, err := s.eagleAPI.GetItems(ctx, eagle.ItemQuery{URL: keyword, Limit: 100})
		if err != nil {
			continue
		}
		for _, item := range page.Items {
			if item.ID == "" || !eagleItemMatchesSources(eagleManifestItem{ID: item.ID, URL: item.URL}, sourceURLs) {
				continue
			}
			if libraryPath == "" {
				library, err := s.eagleAPI.LibraryInfo(ctx)
				if err != nil || library.Path == "" {
					return nil
				}
				libraryPath = library.Path
			}
			// Only the original file is offered, never the generated preview.
			path, err := eagle.OriginalPath(libraryPath, item)
			if err != nil || seenFiles[path] {
				continue
			}
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				continue
			}
			seenFiles[path] = true
			paths = append(paths, path)
		}
		if len(paths) > 0 {
			break
		}
	}

	sort.Strings(paths)
	return paths
}

func sourceURLsFromDownload(download *domain.Download) []string {
	if download == nil {
		return nil
	}

	candidates := []string{download.URL}
	if download.Metadata != "" {
		var metadata struct {
			URL        string `json:"url"`
			WebpageURL string `json:"webpage_url"`
			WebpageUrl string `json:"webpageUrl"`
		}
		if err := json.Unmarshal([]byte(download.Metadata), &metadata); err == nil {
			candidates = append(candidates, metadata.WebpageURL, metadata.WebpageUrl, metadata.URL)
		}
	}

	seen := make(map[string]bool)
	urls := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		urls = append(urls, candidate)
	}
	return urls
}

func eagleSearchKeywords(sourceURLs []string) []string {
	keywords := make([]string, 0, len(sourceURLs)*3)
	for _, source := range sourceURLs {
		keywords = append(keywords, source)
		if canonical := canonicalSourceURL(source, true); canonical != "" && canonical != source {
			keywords = append(keywords, canonical)
		}
		if token := lastURLPathToken(source); token != "" {
			keywords = append(keywords, token)
		}
	}
	return keywords
}

func eagleItemMatchesSources(item eagleManifestItem, sourceURLs []string) bool {
	for _, sourceURL := range sourceURLs {
		if sameSourceURL(item.URL, sourceURL) {
			return true
		}
	}
	return false
}

func sameSourceURL(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if left == "" || right == "" {
		return false
	}
	if strings.TrimRight(left, "/") == strings.TrimRight(right, "/") {
		return true
	}
	return canonicalSourceURL(left, false) == canonicalSourceURL(right, false) ||
		canonicalSourceURL(left, true) == canonicalSourceURL(right, true)
}

func canonicalSourceURL(raw string, stripQuery bool) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = canonicalSourceHost(parsed.Host)
	parsed.Fragment = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if stripQuery {
		parsed.RawQuery = ""
	}
	return parsed.String()
}

func canonicalSourceHost(host string) string {
	host = strings.ToLower(host)
	host = strings.TrimPrefix(host, "www.")
	if host == "twitter.com" {
		return "x.com"
	}
	return host
}

func lastURLPathToken(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	path := strings.Trim(parsed.Path, "/")
	if path == "" {
		return ""
	}
	parts := strings.Split(path, "/")
	return parts[len(parts)-1]
}

func (s *FileManifestService) isAllowedFile(absPath string) bool {
	for _, root := range []string{s.completedDir, s.incomingDir} {
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, absPath)
		if err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
			return true
		}
	}
	return false
}

// DetectContentType detects a file's content type from extension or file bytes.
func DetectContentType(path string) string {
	if contentType := mime.TypeByExtension(filepath.Ext(path)); contentType != "" {
		return contentType
	}

	file, err := os.Open(path)
	if err != nil {
		return "application/octet-stream"
	}
	defer file.Close()

	buf := make([]byte, 512)
	n, err := file.Read(buf)
	if err != nil && err != io.EOF {
		return "application/octet-stream"
	}
	return http.DetectContentType(buf[:n])
}

// IsPreviewableContentType returns whether a file can be shown inline.
func IsPreviewableContentType(contentType string) bool {
	return strings.HasPrefix(contentType, "image/") ||
		strings.HasPrefix(contentType, "video/") ||
		strings.HasPrefix(contentType, "audio/") ||
		strings.HasPrefix(contentType, "text/") ||
		contentType == "application/json"
}

// IsMetadataSidecar returns whether a path is an internal sidecar/partial file.
func IsMetadataSidecar(path string) bool {
	name := filepath.Base(path)
	return strings.HasSuffix(name, ".info.json") ||
		strings.HasSuffix(name, ".eagle.json") ||
		strings.HasSuffix(name, ".part") ||
		strings.HasSuffix(name, ".ytdl")
}
