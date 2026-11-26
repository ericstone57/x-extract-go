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
)

// FileManifestService resolves completed download files while keeping access scoped.
type FileManifestService struct {
	completedDir     string
	incomingDir      string
	eagleAPIEndpoint string
	eagleHTTPClient  *http.Client
	lookupSlot       chan struct{}
}

// NewFileManifestService creates a completed-file manifest resolver.
func NewFileManifestService(completedDir, incomingDir string) *FileManifestService {
	return &FileManifestService{
		completedDir:    completedDir,
		incomingDir:     incomingDir,
		eagleHTTPClient: &http.Client{Timeout: 10 * time.Second},
		lookupSlot:      make(chan struct{}, 1),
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
		files, err := s.Build(download)
		done <- result{files, err}
	}()
	select {
	case r := <-done:
		return r.files, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SetEagleAPIEndpoint enables Eagle API lookup for files that were imported.
func (s *FileManifestService) SetEagleAPIEndpoint(endpoint string) {
	s.eagleAPIEndpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
}

// Build returns existing files referenced by the download record and metadata.
func (s *FileManifestService) Build(download *domain.Download) ([]domain.DownloadFile, error) {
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
		files = s.downloadFilesFromPaths(download.ID, s.eagleFileCandidates(download), false)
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
	if strings.HasPrefix(rel, "imported"+string(filepath.Separator)) {
		return ""
	}
	return filepath.Join(absCompletedDir, "imported", filepath.Base(path))
}

type eagleManifestItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ItemType   string `json:"type"`
	Ext        string `json:"ext"`
	FilePath   string `json:"filePath"`
	FolderID   string `json:"folderId"`
	Website    string `json:"website"`
	URL        string `json:"url"`
	Annotation string `json:"annotation"`
}

func (s *FileManifestService) eagleFileCandidates(download *domain.Download) []string {
	if s.eagleAPIEndpoint == "" || s.eagleHTTPClient == nil {
		return nil
	}

	sourceURLs := sourceURLsFromDownload(download)
	if len(sourceURLs) == 0 {
		return nil
	}

	seenKeywords := make(map[string]bool)
	seenFiles := make(map[string]bool)
	paths := make([]string, 0)

	for _, keyword := range eagleSearchKeywords(sourceURLs) {
		if keyword == "" || seenKeywords[keyword] {
			continue
		}
		seenKeywords[keyword] = true

		items, err := s.eagleSearchItems(keyword)
		if err != nil {
			continue
		}
		for _, item := range items {
			if !eagleItemMatchesSources(item, sourceURLs) && item.ID != "" {
				if detail, err := s.eagleItemInfo(item.ID); err == nil {
					item = mergeEagleItemInfo(item, detail)
				}
			}
			if !eagleItemMatchesSources(item, sourceURLs) {
				continue
			}
			if item.FilePath == "" && item.ID != "" {
				if detail, err := s.eagleItemInfo(item.ID); err == nil {
					item = mergeEagleItemInfo(item, detail)
				}
			}
			for _, path := range s.eaglePathsForItem(item) {
				if path == "" || seenFiles[path] {
					continue
				}
				seenFiles[path] = true
				paths = append(paths, path)
			}
		}
		if len(paths) > 0 {
			break
		}
	}

	sort.Strings(paths)
	return paths
}

func (s *FileManifestService) eaglePathsForItem(item eagleManifestItem) []string {
	paths := make([]string, 0, 4)
	if item.FilePath != "" {
		paths = append(paths, item.FilePath)
		return paths
	}
	if item.ID == "" {
		return paths
	}

	thumbnailPath, err := s.eagleThumbnailPath(item.ID)
	if err != nil || thumbnailPath == "" {
		return paths
	}
	for _, candidate := range eagleOriginalPathCandidates(thumbnailPath, item.Ext, item.Name) {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return []string{candidate}
		}
	}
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

func (s *FileManifestService) eagleSearchItems(keyword string) ([]eagleManifestItem, error) {
	reqURL, err := url.Parse(s.eagleAPIEndpoint + "/api/item/list")
	if err != nil {
		return nil, err
	}
	values := reqURL.Query()
	values.Set("limit", "100")
	values.Set("offset", "0")
	values.Set("keyword", keyword)
	reqURL.RawQuery = values.Encode()

	resp, err := s.eagleHTTPClient.Get(reqURL.String())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("eagle item list returned %d", resp.StatusCode)
	}

	var rawResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&rawResp); err != nil {
		return nil, err
	}
	status, _ := rawResp["status"].(string)
	if status != "success" {
		return nil, fmt.Errorf("eagle item list status %q", status)
	}
	return parseEagleManifestItems(rawResp["data"]), nil
}

func (s *FileManifestService) eagleItemInfo(id string) (eagleManifestItem, error) {
	reqURL, err := url.Parse(s.eagleAPIEndpoint + "/api/item/info")
	if err != nil {
		return eagleManifestItem{}, err
	}
	values := reqURL.Query()
	values.Set("id", id)
	reqURL.RawQuery = values.Encode()

	resp, err := s.eagleHTTPClient.Get(reqURL.String())
	if err != nil {
		return eagleManifestItem{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return eagleManifestItem{}, fmt.Errorf("eagle item info returned %d", resp.StatusCode)
	}

	var rawResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&rawResp); err != nil {
		return eagleManifestItem{}, err
	}
	status, _ := rawResp["status"].(string)
	if status != "success" {
		return eagleManifestItem{}, fmt.Errorf("eagle item info status %q", status)
	}
	items := parseEagleManifestItems(rawResp["data"])
	if len(items) == 0 {
		return eagleManifestItem{}, fmt.Errorf("eagle item info missing data")
	}
	return items[0], nil
}

func parseEagleManifestItems(data interface{}) []eagleManifestItem {
	var rawItems []interface{}

	switch v := data.(type) {
	case []interface{}:
		rawItems = v
	case map[string]interface{}:
		if items, ok := v["items"].([]interface{}); ok {
			rawItems = items
		} else {
			rawItems = []interface{}{v}
		}
	}

	items := make([]eagleManifestItem, 0, len(rawItems))
	for _, rawItem := range rawItems {
		itemMap, ok := rawItem.(map[string]interface{})
		if !ok {
			continue
		}
		items = append(items, eagleManifestItem{
			ID:         stringField(itemMap, "id"),
			Name:       stringField(itemMap, "name"),
			ItemType:   stringField(itemMap, "type"),
			Ext:        stringField(itemMap, "ext"),
			FilePath:   stringField(itemMap, "filePath"),
			FolderID:   stringField(itemMap, "folderId"),
			Website:    stringField(itemMap, "website"),
			URL:        stringField(itemMap, "url"),
			Annotation: stringField(itemMap, "annotation"),
		})
	}
	return items
}

func stringField(values map[string]interface{}, key string) string {
	value, _ := values[key].(string)
	return value
}

func mergeEagleItemInfo(base, detail eagleManifestItem) eagleManifestItem {
	if base.ID == "" {
		base.ID = detail.ID
	}
	if base.Name == "" {
		base.Name = detail.Name
	}
	if base.ItemType == "" {
		base.ItemType = detail.ItemType
	}
	if base.Ext == "" {
		base.Ext = detail.Ext
	}
	if base.FilePath == "" {
		base.FilePath = detail.FilePath
	}
	if base.FolderID == "" {
		base.FolderID = detail.FolderID
	}
	if base.Website == "" {
		base.Website = detail.Website
	}
	if base.URL == "" {
		base.URL = detail.URL
	}
	if base.Annotation == "" {
		base.Annotation = detail.Annotation
	}
	return base
}

func (s *FileManifestService) eagleThumbnailPath(id string) (string, error) {
	reqURL, err := url.Parse(s.eagleAPIEndpoint + "/api/item/thumbnail")
	if err != nil {
		return "", err
	}
	values := reqURL.Query()
	values.Set("id", id)
	reqURL.RawQuery = values.Encode()

	resp, err := s.eagleHTTPClient.Get(reqURL.String())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("eagle item thumbnail returned %d", resp.StatusCode)
	}

	var rawResp struct {
		Status string `json:"status"`
		Data   string `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rawResp); err != nil {
		return "", err
	}
	if rawResp.Status != "success" {
		return "", fmt.Errorf("eagle item thumbnail status %q", rawResp.Status)
	}
	return rawResp.Data, nil
}

func eagleOriginalPathCandidates(thumbnailPath, ext, name string) []string {
	ext = strings.TrimPrefix(strings.TrimSpace(ext), ".")
	if ext == "" || strings.ContainsAny(ext, `/\\`) {
		return nil
	}
	rawPaths := []string{thumbnailPath}
	if decoded, err := url.PathUnescape(thumbnailPath); err == nil && decoded != thumbnailPath {
		rawPaths = append(rawPaths, decoded)
	}

	seen := make(map[string]bool)
	paths := make([]string, 0, len(rawPaths)*2)
	for _, path := range rawPaths {
		if path == "" {
			continue
		}
		// The thumbnail endpoint can return either the original image or a
		// generated <name>_thumbnail.png. Never offer the generated preview.
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		base = strings.TrimSuffix(base, "_thumbnail")
		candidates := []string{filepath.Join(filepath.Dir(path), base+"."+ext)}
		if name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\\`) {
			candidates = append([]string{filepath.Join(filepath.Dir(path), name+"."+ext)}, candidates...)
		}
		for _, candidate := range candidates {
			if !seen[candidate] {
				seen[candidate] = true
				paths = append(paths, candidate)
			}
		}
	}
	return paths
}

func eagleItemMatchesSources(item eagleManifestItem, sourceURLs []string) bool {
	itemURLs := []string{item.Website, item.URL}
	for _, itemURL := range itemURLs {
		for _, sourceURL := range sourceURLs {
			if sameSourceURL(itemURL, sourceURL) {
				return true
			}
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
