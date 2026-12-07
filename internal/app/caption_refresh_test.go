package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/source"
)

type captionTestDownloader struct {
	caption          string
	calls, downloads int
}

func (d *captionTestDownloader) Platform() domain.Platform { return domain.PlatformTelegram }
func (d *captionTestDownloader) Match(*url.URL) bool       { return true }
func (d *captionTestDownloader) Download(context.Context, *source.Job) (*source.Result, error) {
	d.downloads++
	return nil, fmt.Errorf("media download must not run")
}
func (d *captionTestDownloader) FetchCaption(context.Context, string) (string, error) {
	d.calls++
	return d.caption, nil
}

type captionTestEagle struct {
	libraryPath                          string
	listCalls, libraryCalls, switchAfter int
	items                                []eagleCaptionItem
	updates                              int
	failList, failUpdate                 bool
	failAfter                            int
	failSecondPage                       bool
	server                               *httptest.Server
}

func newCaptionTestEagle(t *testing.T, items []eagleCaptionItem) *captionTestEagle {
	t.Helper()
	eagle := &captionTestEagle{items: items, libraryPath: "/test/library.library"}
	// Models Eagle Web API v2: item/get filters by id or by a case-insensitive
	// url substring, pages by item offset, and never returns trashed items.
	eagle.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/info":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": map[string]string{"version": "4.0.0"}})
		case "/api/v2/library/info":
			eagle.libraryCalls++
			path := eagle.libraryPath
			if eagle.switchAfter > 0 && eagle.libraryCalls >= eagle.switchAfter {
				path = "/different/library.library"
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": domain.EagleLibrary{Name: "Test", Path: path}})
		case "/api/v2/item/get":
			require.Equal(t, http.MethodGet, r.Method)
			query := r.URL.Query()
			var matched []eagleCaptionItem
			for _, item := range eagle.items {
				if item.IsDeleted {
					continue
				}
				if id := query.Get("id"); id != "" && item.ID != id {
					continue
				}
				if url := query.Get("url"); url != "" && !strings.Contains(strings.ToLower(item.URL), strings.ToLower(url)) {
					continue
				}
				matched = append(matched, item)
			}
			if query.Get("id") == "" {
				eagle.listCalls++
				if eagle.failList {
					http.Error(w, "unavailable", 500)
					return
				}
			}
			offset, _ := strconv.Atoi(query.Get("offset"))
			limit, _ := strconv.Atoi(query.Get("limit"))
			if limit <= 0 {
				limit = 50
			}
			if eagle.failSecondPage && offset >= 100 {
				http.Error(w, "page failed", 500)
				return
			}
			require.LessOrEqual(t, offset, len(matched))
			end := offset + limit
			if end > len(matched) {
				end = len(matched)
			}
			page := matched[offset:end]
			if page == nil {
				page = []eagleCaptionItem{}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": map[string]interface{}{"data": page, "total": len(matched), "offset": offset, "limit": limit}})
		case "/api/v2/item/update":
			if eagle.failUpdate || (eagle.failAfter > 0 && eagle.updates >= eagle.failAfter) {
				http.Error(w, "unavailable", 500)
				return
			}
			require.Equal(t, http.MethodPost, r.Method)
			var payload map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			require.Len(t, payload, 2, "must only update id and annotation")
			for index := range eagle.items {
				if eagle.items[index].ID == payload["id"] && !eagle.items[index].IsDeleted {
					eagle.items[index].Annotation = payload["annotation"]
					eagle.updates++
					_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": eagle.items[index]})
					return
				}
			}
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "message": "item not found"})
		default:
			t.Errorf("unexpected Eagle request (must never import): %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(eagle.server.Close)
	return eagle
}

type captionTestHarness struct {
	repo     *infrastructure.SQLiteDownloadRepository
	manager  *DownloadManager
	eagle    *EagleImporter
	captions *CaptionService
}

func captionTestManager(t *testing.T, eagle *captionTestEagle, caption string) (*captionTestHarness, *domain.Download, *captionTestDownloader) {
	t.Helper()
	dir := t.TempDir()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(dir, "queue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, repo.Close()) })
	download := domain.NewDownload("https://t.me/example/108", domain.PlatformTelegram, domain.ModeGroup)
	download.MarkCompleted(filepath.Join(dir, "completed", "video.mp4"))
	download.Metadata = `{"description":"","files":["video.mp4"],"custom_field":{"keep":true}}`
	require.NoError(t, repo.Create(download))
	fetcher := &captionTestDownloader{caption: caption}
	config := domain.DefaultConfig()
	config.Download.BaseDir = dir
	sources := source.NewRegistry(fetcher)
	manager := NewDownloadManager(repo, sources, &config.Download, nil)
	importer := NewEagleImporter(repo, &domain.EagleConfig{APIEndpoint: eagle.server.URL, ImportedSubdir: "imported"}, filepath.Join(dir, "completed"), filepath.Join(dir, "incoming"), filepath.Join(dir, "logs"), nil)
	captions := NewCaptionService(repo, repo, sources, manager, importer, filepath.Join(dir, "completed"))
	return &captionTestHarness{repo: repo, manager: manager, eagle: importer, captions: captions}, download, fetcher
}

func TestRefreshCaptionUpdatesExistingEagleAndLocalMetadata(t *testing.T) {
	caption := "Album caption\nFull text #example"
	source := "https://t.me/example/108"
	eagle := newCaptionTestEagle(t, []eagleCaptionItem{
		{ID: "empty", URL: source},
		{ID: "partial", URL: source, Annotation: "Album caption"},
		{ID: "current", URL: source, Annotation: caption},
		{ID: "notes", URL: source, Annotation: "My personal notes"},
		{ID: "different", URL: "https://t.me/another/108"},
		{ID: "deleted", URL: source, IsDeleted: true},
	})
	h, download, fetcher := captionTestManager(t, eagle, caption)
	imported := filepath.Join(h.eagle.completedDir, "imported")
	require.NoError(t, os.MkdirAll(imported, 0755))
	sidecar := filepath.Join(imported, "video.info.json")
	require.NoError(t, os.WriteFile(sidecar, []byte(`{"description":"","title":"Keep title","extra":42}`), 0600))
	// Original video has already been removed; caption repair still works.
	result, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	require.Equal(t, 2, result.Updated)
	require.Equal(t, 1, result.Unchanged)
	require.Equal(t, 1, result.Skipped)
	require.Equal(t, 0, fetcher.downloads)
	require.Equal(t, "My personal notes", eagle.items[3].Annotation)
	require.Empty(t, eagle.items[4].Annotation)
	require.Empty(t, eagle.items[5].Annotation)
	stored, err := h.repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusCompleted, stored.Status)
	require.Equal(t, download.FilePath, stored.FilePath)
	var metadata map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stored.Metadata), &metadata))
	require.Equal(t, caption, metadata["description"])
	require.Equal(t, map[string]interface{}{"keep": true}, metadata["custom_field"])
	data, err := os.ReadFile(sidecar)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &metadata))
	require.Equal(t, caption, metadata["description"])
	require.Equal(t, "Keep title", metadata["title"])
	require.Equal(t, float64(42), metadata["extra"])
	again, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	require.Zero(t, again.Updated)
	require.Equal(t, 3, again.Unchanged)
	require.Equal(t, 1, again.Skipped)
	require.Equal(t, 2, eagle.updates)
	require.Equal(t, 2, fetcher.calls, "manual refresh must fetch fresh text every time")
}

func TestRefreshCaptionFailuresPreserveTask(t *testing.T) {
	for _, scenario := range []string{"empty caption", "no matches", "Eagle offline", "list failure", "update failure", "ineligible", "busy", "missing task"} {
		t.Run(scenario, func(t *testing.T) {
			eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "one", URL: "https://t.me/example/108"}})
			h, download, fetcher := captionTestManager(t, eagle, "Caption")
			id := download.ID
			switch scenario {
			case "empty caption":
				fetcher.caption = ""
			case "no matches":
				eagle.items[0].URL = "https://t.me/other/108"
			case "Eagle offline":
				eagle.server.Close()
			case "list failure":
				eagle.failList = true
			case "update failure":
				eagle.failUpdate = true
			case "ineligible":
				download.Status = domain.StatusProcessing
				require.NoError(t, h.repo.Update(download))
			case "busy":
				h.manager.platformLock(domain.PlatformTelegram).Lock()
			case "missing task":
				id = "missing"
			}
			_, err := h.captions.RefreshCaption(context.Background(), id)
			require.Error(t, err)
			require.Zero(t, eagle.updates)
			require.Zero(t, fetcher.downloads)
			stored, err := h.repo.FindByID(download.ID)
			require.NoError(t, err)
			require.Equal(t, download.Metadata, stored.Metadata)
			require.Equal(t, download.Status, stored.Status)
		})
	}
}

func TestEagleCaptionSearchPaginatesAndUsesExactSource(t *testing.T) {
	items := make([]eagleCaptionItem, 101)
	for index := range items {
		items[index] = eagleCaptionItem{ID: fmt.Sprint(index), URL: "https://t.me/other/108"}
	}
	items[100].URL = "https://t.me/example/108"
	eagle := newCaptionTestEagle(t, items)
	h, download, _ := captionTestManager(t, eagle, "Caption")
	result, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Updated)
	require.Equal(t, "Caption", eagle.items[100].Annotation)
	require.Empty(t, eagle.items[0].Annotation)
}

func TestRefreshCaptionCanResumeAfterPartialEagleFailure(t *testing.T) {
	source := "https://t.me/example/108"
	eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "one", URL: source}, {ID: "two", URL: source}})
	eagle.failAfter = 1
	h, download, _ := captionTestManager(t, eagle, "Caption")
	partial, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.Error(t, err)
	require.Equal(t, 1, partial.Updated)
	require.Contains(t, err.Error(), "Retry")
	stored, err := h.repo.FindByID(download.ID)
	require.NoError(t, err)
	require.Equal(t, download.Metadata, stored.Metadata)
	eagle.failAfter = 0
	result, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Updated)
	require.Equal(t, 1, result.Unchanged)
	require.Equal(t, 2, eagle.updates)
}

func TestRefreshCaptionStopsBeforeMutationOnIncompleteSearch(t *testing.T) {
	items := make([]eagleCaptionItem, 101)
	for index := range items {
		items[index] = eagleCaptionItem{ID: fmt.Sprint(index), URL: "https://t.me/example/108"}
	}
	eagle := newCaptionTestEagle(t, items)
	eagle.failSecondPage = true
	h, download, _ := captionTestManager(t, eagle, "Caption")
	_, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.Error(t, err)
	require.Zero(t, eagle.updates)
}

func TestRefreshCaptionDoesNotWriteOutsideDownloadDirectories(t *testing.T) {
	eagle := newCaptionTestEagle(t, []eagleCaptionItem{{ID: "one", URL: "https://t.me/example/108"}})
	h, download, _ := captionTestManager(t, eagle, "Caption")
	outside := filepath.Join(t.TempDir(), "outside.info.json")
	original := `{"description":"Personal content"}`
	require.NoError(t, os.WriteFile(outside, []byte(original), 0600))
	require.NoError(t, os.MkdirAll(h.eagle.completedDir, 0755))
	require.NoError(t, os.Symlink(outside, filepath.Join(h.eagle.completedDir, "video.info.json")))
	_, err := h.captions.RefreshCaption(context.Background(), download.ID)
	require.NoError(t, err)
	data, err := os.ReadFile(outside)
	require.NoError(t, err)
	require.Equal(t, original, string(data))
}
