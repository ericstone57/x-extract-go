package app

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// FileManifestService resolves completed download files while keeping access scoped.
type FileManifestService struct {
	completedDir string
	incomingDir  string
}

// NewFileManifestService creates a completed-file manifest resolver.
func NewFileManifestService(completedDir, incomingDir string) *FileManifestService {
	return &FileManifestService{
		completedDir: completedDir,
		incomingDir:  incomingDir,
	}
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
	files := make([]domain.DownloadFile, 0, len(paths))
	for i, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		contentType := DetectContentType(path)
		id := strconv.Itoa(i)
		files = append(files, domain.DownloadFile{
			ID:          id,
			Name:        filepath.Base(path),
			Path:        path,
			Size:        info.Size(),
			ContentType: contentType,
			Previewable: IsPreviewableContentType(contentType),
			PreviewURL:  fmt.Sprintf("/api/v1/downloads/%s/files/%s/preview", download.ID, id),
			DownloadURL: fmt.Sprintf("/api/v1/downloads/%s/files/%s/download", download.ID, id),
			ModifiedAt:  info.ModTime(),
		})
	}

	return files, nil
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
