package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yourusername/x-extract-go/internal/domain"
)

const thumbnailLimit = 8 << 20
const thumbnailCacheLimit = 256 << 20
const thumbnailCacheFiles = 4096

var eagleThumbnailID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// ThumbnailHandler resolves only persisted Eagle destinations. No client-supplied
// paths or directory scans are used to find media. Cache scans are local only.
type ThumbnailHandler struct {
	repo               domain.CatalogRepository
	endpoint, cacheDir string
	client             *http.Client
	slots              chan struct{}
	cacheMu            sync.Mutex
}

func NewThumbnailHandler(repo domain.CatalogRepository, endpoint, cacheDir string) *ThumbnailHandler {
	return &ThumbnailHandler{repo: repo, endpoint: strings.TrimRight(endpoint, "/"), cacheDir: cacheDir, client: &http.Client{Timeout: 5 * time.Second}, slots: make(chan struct{}, 2)}
}

func (h *ThumbnailHandler) Thumbnail(c *gin.Context) {
	c.Header("Cache-Control", "private, max-age=300")
	c.Header("X-Content-Type-Options", "nosniff")
	if h.repo == nil || len(c.Param("id")) > 128 {
		c.Status(http.StatusNotFound)
		return
	}
	page, err := h.repo.QueryFiles(domain.CatalogQuery{FileID: c.Param("id"), Limit: 1})
	if err != nil || len(page.Items) != 1 {
		c.Status(http.StatusNotFound)
		return
	}
	var destinations []domain.FileDestination
	for _, d := range page.Items[0].Destinations {
		if d.Kind == "eagle" && eagleThumbnailID.MatchString(d.ExternalID) && filepath.IsAbs(d.Location) && (d.Status == "linked" || d.Status == "imported") {
			destinations = append(destinations, d)
		}
	}
	// Cached images remain available even when Eagle is closed or another library is open.
	for _, d := range destinations {
		if data, err := readThumbnail(h.cachePath(d)); err == nil {
			h.respond(c, data)
			return
		}
	}
	if len(destinations) == 0 {
		c.Status(http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	select {
	case h.slots <- struct{}{}:
	case <-ctx.Done():
		c.Status(http.StatusGatewayTimeout)
		return
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-h.slots }()
		var data []byte
		var err error
		for _, d := range destinations {
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
			data, err = h.fetch(ctx, d)
			if err == nil {
				h.cache(ctx, d, data)
				break
			}
		}
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			c.Header("Cache-Control", "no-store")
			if errors.Is(r.err, os.ErrPermission) {
				c.JSON(http.StatusForbidden, gin.H{"code": "thumbnail_access_denied", "error": "macOS blocked access to the Eagle thumbnail. Allow the download service to read the library's volume, then retry."})
			} else {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Preview unavailable. Open the original Eagle library and check its storage."})
			}
			return
		}
		h.respond(c, r.data)
	case <-ctx.Done():
		c.Header("Cache-Control", "no-store")
		c.Status(http.StatusGatewayTimeout)
	}
}

func (h *ThumbnailHandler) respond(c *gin.Context, data []byte) {
	c.Header("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	if c.GetHeader("If-None-Match") == c.Writer.Header().Get("ETag") {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, http.DetectContentType(data), data)
}
func (h *ThumbnailHandler) cachePath(d domain.FileDestination) string {
	return filepath.Join(h.cacheDir, fmt.Sprintf("%x.thumb", sha256.Sum256([]byte(filepath.Clean(d.Location)+"\x00"+d.ExternalID))))
}
func (h *ThumbnailHandler) request(ctx context.Context, path string, output interface{}) error {
	if h.endpoint == "" {
		return errors.New("Eagle unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.endpoint+path, nil)
	if err != nil {
		return err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("Eagle unavailable")
	}
	var result struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result); err != nil {
		return err
	}
	if result.Status != "success" {
		return errors.New("Eagle unavailable")
	}
	return json.Unmarshal(result.Data, output)
}
func (h *ThumbnailHandler) fetch(ctx context.Context, d domain.FileDestination) ([]byte, error) {
	var library struct {
		Library domain.EagleLibrary `json:"library"`
	}
	if err := h.request(ctx, "/api/library/info", &library); err != nil {
		return nil, err
	}
	if filepath.Clean(library.Library.Path) != filepath.Clean(d.Location) {
		return nil, errors.New("original Eagle library is not open")
	}
	var item struct {
		ID      string `json:"id"`
		Deleted bool   `json:"isDeleted"`
	}
	if err := h.request(ctx, "/api/item/info?id="+url.QueryEscape(d.ExternalID), &item); err != nil {
		return nil, err
	}
	if item.ID != d.ExternalID || item.Deleted {
		return nil, errors.New("Eagle item unavailable")
	}
	var path string
	if err := h.request(ctx, "/api/item/thumbnail?id="+url.QueryEscape(d.ExternalID), &path); err != nil {
		return nil, err
	}
	// Trust only a thumbnail returned for this exact item in its recorded library.
	itemDir := filepath.Join(d.Location, "images", d.ExternalID+".info")
	var lastErr error
	paths := []string{path}
	if decoded, err := url.PathUnescape(path); err == nil && decoded != path {
		paths = append(paths, decoded)
	}
	for _, candidate := range paths {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !filepath.IsAbs(candidate) || filepath.Clean(filepath.Dir(candidate)) != filepath.Clean(itemDir) {
			continue
		}
		real, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			lastErr = err
			continue
		}
		realDir, err := filepath.EvalSymlinks(itemDir)
		if err != nil {
			lastErr = err
			continue
		}
		realLibrary, err := filepath.EvalSymlinks(d.Location)
		if err != nil {
			return nil, err
		}
		if realDir != filepath.Join(realLibrary, "images", d.ExternalID+".info") || filepath.Dir(real) != realDir {
			return nil, errors.New("thumbnail escapes Eagle item")
		}
		data, err := readThumbnail(real)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("Eagle thumbnail path unavailable")
	}
	return nil, lastErr
}
func readThumbnail(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > thumbnailLimit {
		return nil, errors.New("thumbnail too large or not a file")
	}
	data, err := io.ReadAll(io.LimitReader(f, thumbnailLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > thumbnailLimit {
		return nil, errors.New("thumbnail too large")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("thumbnail is not a supported image")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 40000000 {
		return nil, errors.New("thumbnail dimensions too large")
	}
	return data, nil
}
func (h *ThumbnailHandler) cache(ctx context.Context, d domain.FileDestination, data []byte) {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if os.MkdirAll(h.cacheDir, 0700) != nil {
		return
	}
	tmp, err := os.CreateTemp(h.cacheDir, ".thumbnail-")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return
	}
	if tmp.Close() != nil {
		return
	}
	if os.Rename(tmp.Name(), h.cachePath(d)) != nil {
		return
	}
	// Bound cache growth. Only our cache directory is enumerated, never Eagle storage.
	entries, err := os.ReadDir(h.cacheDir)
	if err != nil {
		return
	}
	var files []os.FileInfo
	var total int64
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".thumb") {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			files = append(files, info)
			total += info.Size()
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	remaining := len(files)
	for _, f := range files {
		if total <= thumbnailCacheLimit && remaining <= thumbnailCacheFiles {
			break
		}
		if os.Remove(filepath.Join(h.cacheDir, f.Name())) == nil {
			total -= f.Size()
			remaining--
		}
	}
}
