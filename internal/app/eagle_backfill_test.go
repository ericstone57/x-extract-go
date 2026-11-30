package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// fakeEagle is an Eagle API that keeps the items added to it.
type fakeEagle struct {
	mu      sync.Mutex
	urls    map[string]string // item ID -> source link
	files   map[string]string // item ID -> "ext/size", as item/get reports them
	batches []int             // size of each item/add call
	failAdd int               // the item/add call (1-based) that fails; 0 = none
}

func newFakeEagle(t *testing.T, existing map[string]string) (*fakeEagle, string) {
	f := &fakeEagle{urls: map[string]string{}, files: map[string]string{}}
	for id, link := range existing {
		f.urls[id] = link
	}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	return f, server.URL
}

func (f *fakeEagle) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(data interface{}) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": data})
	}
	switch r.URL.Path {
	case "/api/v2/app/info":
		reply(map[string]string{"version": "4.0.0"})
	case "/api/v2/library/info":
		reply(map[string]string{"name": "Test", "path": "/test/library.library"})
	case "/api/v2/item/add":
		var body struct {
			Items []struct {
				Website string `json:"website"`
			} `json:"items"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.batches = append(f.batches, len(body.Items))
		if len(f.batches) == f.failAdd {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"error","message":"disk full"}`))
			return
		}
		ids := []string{}
		for _, item := range body.Items {
			id := fmt.Sprintf("new-%d", len(f.urls)+1)
			f.urls[id] = item.Website
			ids = append(ids, id)
		}
		reply(map[string][]string{"ids": ids})
	case "/api/v2/item/get":
		items := []map[string]interface{}{}
		item := func(id string) map[string]interface{} {
			out := map[string]interface{}{"id": id, "url": f.urls[id]}
			var ext string
			var size int64
			if _, err := fmt.Sscanf(strings.Replace(f.files[id], "/", " ", 1), "%s %d", &ext, &size); err == nil {
				out["ext"], out["size"] = ext, size
			}
			return out
		}
		if id := r.URL.Query().Get("id"); id != "" {
			if _, ok := f.urls[id]; ok {
				items = append(items, item(id))
			}
		} else if keyword := strings.ToLower(r.URL.Query().Get("url")); keyword != "" {
			for id, link := range f.urls {
				if strings.Contains(strings.ToLower(link), keyword) {
					items = append(items, item(id))
				}
			}
		}
		reply(map[string]interface{}{"data": items, "total": len(items), "offset": 0, "limit": 100})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeEagle) addCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.batches...)
}

type backfillFixture struct {
	t            *testing.T
	completedDir string
	repo         *infrastructure.SQLiteDownloadRepository
}

func newBackfillFixture(t *testing.T) *backfillFixture {
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { repo.Close() })
	return &backfillFixture{t: t, completedDir: t.TempDir(), repo: repo}
}

// file writes a media file under the completed folder; link, if set, goes
// into its .info.json.
func (f *backfillFixture) file(rel string, link ...string) string {
	path := filepath.Join(f.completedDir, rel)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(f.t, os.WriteFile(path, []byte("jpg"), 0644))
	if len(link) > 0 {
		sidecar, _ := json.Marshal(map[string]string{"title": filepath.Base(rel), "webpage_url": link[0]})
		require.NoError(f.t, os.WriteFile(strings.TrimSuffix(path, filepath.Ext(path))+".info.json", sidecar, 0644))
	}
	return path
}

func (f *backfillFixture) task(link string, files ...string) *domain.Download {
	d := domain.NewDownload(link, domain.PlatformGallery, domain.ModeDefault)
	d.MarkCompleted(files[0])
	if len(files) > 1 {
		meta, _ := json.Marshal(map[string][]string{"files": files})
		d.Metadata = string(meta)
	}
	require.NoError(f.t, f.repo.Create(d))
	return d
}

func (f *backfillFixture) importer(endpoint string, move bool) *EagleImporter {
	config := &domain.EagleConfig{APIEndpoint: endpoint, MaxRetries: 1, ImportedSubdir: "imported", MoveOnSuccess: move, BatchSize: 50}
	return NewEagleImporter(f.repo, config, f.completedDir, f.t.TempDir(), f.t.TempDir(), logger.Nop())
}

func TestImportPendingSkipsTasksAlreadyInEagleOrTheImportedFolder(t *testing.T) {
	f := newBackfillFixture(t)
	eagle, endpoint := newFakeEagle(t, map[string]string{"old-1": "https://example.com/legacy.jpg"})

	fresh := f.task("https://example.com/fresh.jpg", f.file("fresh.jpg"))
	f.task("https://example.com/old.jpg", f.file("imported/old.jpg")) // imported before, maybe without a record
	tracked := f.task("https://example.com/tracked.jpg", f.file("tracked.jpg"))
	require.NoError(t, f.repo.UpdateEagleState(tracked.ID, &domain.EagleTaskState{ImportStatus: "imported", Items: []domain.EagleTaskItem{{ItemID: "x"}}}))
	f.task("https://example.com/gone.jpg", filepath.Join(f.completedDir, "gone.jpg")) // file deleted
	legacy := f.task("https://example.com/legacy.jpg", f.file("legacy.jpg"))          // imported by the old CLI without a record
	twin := f.task("https://example.com/fresh.jpg?s=20", fresh.FilePath)              // same file, other link
	require.NoError(t, f.repo.Create(domain.NewDownload("https://example.com/q", domain.PlatformGallery, domain.ModeDefault)))

	importer := f.importer(endpoint, false)
	dry, err := importer.ImportPending(context.Background(), EagleBackfillOptions{DryRun: true})
	require.NoError(t, err)
	require.Len(t, dry.Pending, 3) // fresh, legacy, twin
	assert.Empty(t, eagle.addCalls(), "a dry run sends nothing to Eagle")

	run, err := importer.ImportPending(context.Background(), EagleBackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Imported, run.Errors)
	assert.Equal(t, 2, run.Linked, "legacy is found in Eagle; the second task for the shared file gets the first one's item")
	assert.Equal(t, []int{1}, eagle.addCalls(), "only one file goes to Eagle")

	saved, _ := f.repo.FindByID(legacy.ID)
	require.NotNil(t, saved.Eagle)
	assert.Equal(t, "old-1", saved.Eagle.Items[0].ItemID)
	a, _ := f.repo.FindByID(fresh.ID)
	b, _ := f.repo.FindByID(twin.ID)
	require.NotNil(t, a.Eagle)
	require.NotNil(t, b.Eagle)
	require.Len(t, a.Eagle.Items, 1)
	require.Len(t, b.Eagle.Items, 1)
	assert.Equal(t, a.Eagle.Items[0].ItemID, b.Eagle.Items[0].ItemID)

	again, err := importer.ImportPending(context.Background(), EagleBackfillOptions{DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, again.Pending, "nothing is listed again once both tasks are recorded")
}

func TestImportPendingImportsFilesNoTaskRefersTo(t *testing.T) {
	f := newBackfillFixture(t)
	eagle, endpoint := newFakeEagle(t, map[string]string{"old-b": "https://example.com/post/b", "old-e": "https://example.com/post/e"})
	eagle.files["old-b"] = "jpg/3" // the same type and size as b.jpg
	eagle.files["old-e"] = "jpg/9" // another file from that post
	for _, name := range []string{"a1.jpg", "a2.jpg", "a3.jpg"} {
		f.file(name, "https://example.com/post/a")
	}
	f.file("b.jpg", "https://example.com/post/b") // the old importer sent it and left it in place
	f.file("e.jpg", "https://example.com/post/e") // Eagle has the link, but not this file
	f.file("c.jpg", "")                           // no link to check against Eagle
	f.file("d.jpg")                               // no .info.json: ignored, as before
	tracked := f.task("https://example.com/t", f.file("t.jpg", "https://example.com/t"))
	require.NoError(t, f.repo.UpdateEagleState(tracked.ID, &domain.EagleTaskState{ImportStatus: "imported", Items: []domain.EagleTaskItem{{ItemID: "x"}}}))

	importer := f.importer(endpoint, true)
	dry, err := importer.ImportPending(context.Background(), EagleBackfillOptions{DryRun: true})
	require.NoError(t, err)
	require.Len(t, dry.Pending, 4)
	for _, p := range dry.Pending {
		assert.Equal(t, PendingFiles, p.Kind)
		assert.Empty(t, p.ID)
	}
	assert.Equal(t, "", dry.Pending[0].URL)
	assert.Equal(t, "https://example.com/post/a", dry.Pending[1].URL)
	assert.Len(t, dry.Pending[1].Files, 3)

	run, err := importer.ImportPending(context.Background(), EagleBackfillOptions{BatchSize: 2})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Imported, run.Errors)
	assert.Equal(t, 2, run.InEagle)
	assert.Equal(t, 1, run.Skipped)
	assert.Zero(t, run.Failed)
	assert.Equal(t, []int{2, 1}, eagle.addCalls(), "three files in batches of two")
	for _, name := range []string{"a1.jpg", "a1.info.json", "a3.jpg"} {
		assert.FileExists(t, filepath.Join(f.completedDir, "imported", name))
	}
	assert.FileExists(t, filepath.Join(f.completedDir, "imported", "b.jpg"), "a file Eagle already has is moved, not sent again")
	assert.FileExists(t, filepath.Join(f.completedDir, "imported", "b.info.json"))
	assert.FileExists(t, filepath.Join(f.completedDir, "e.jpg"), "a file no Eagle item accounts for stays")
	assert.Contains(t, strings.Join(run.Errors, "\n"), "none the same size as e.jpg")

	again, err := importer.ImportPending(context.Background(), EagleBackfillOptions{})
	require.NoError(t, err)
	assert.Zero(t, again.Imported)
	assert.Equal(t, []int{2, 1}, eagle.addCalls(), "nothing is sent twice")
}

func TestImportKeepsTheBatchesEagleAcceptedBeforeAnError(t *testing.T) {
	f := newBackfillFixture(t)
	eagle, endpoint := newFakeEagle(t, nil)
	eagle.failAdd = 2
	files := []string{f.file("p1.jpg"), f.file("p2.jpg"), f.file("p3.jpg")}
	task := f.task("https://example.com/post/p", files...)

	importer := f.importer(endpoint, true)
	run, err := importer.ImportPending(context.Background(), EagleBackfillOptions{BatchSize: 2})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Failed)
	assert.Equal(t, []int{2, 1}, eagle.addCalls())

	saved, _ := f.repo.FindByID(task.ID)
	require.NotNil(t, saved.Eagle)
	assert.Equal(t, "partial", saved.Eagle.ImportStatus)
	require.Len(t, saved.Eagle.Items, 2)
	assert.Equal(t, files[0], saved.Eagle.Items[0].FilePath)
	assert.Equal(t, files[1], saved.Eagle.Items[1].FilePath)
	assert.FileExists(t, filepath.Join(f.completedDir, "imported", "p1.jpg"))
	assert.FileExists(t, files[2], "the file Eagle refused stays")

	again, err := importer.ImportPending(context.Background(), EagleBackfillOptions{DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, again.Pending, "a partial import is left for a person, not sent again")
}

func TestFilesWithOnlyAURLAreFoundAgainNextRun(t *testing.T) {
	f := newBackfillFixture(t)
	eagle, endpoint := newFakeEagle(t, nil)
	path := f.file("o.jpg")
	require.NoError(t, os.WriteFile(strings.TrimSuffix(path, ".jpg")+".info.json", []byte(`{"title":"o","url":"https://example.com/post/o"}`), 0644))

	importer := f.importer(endpoint, false) // the file stays in completed/
	for run := 0; run < 3; run++ {
		_, err := importer.ImportPending(context.Background(), EagleBackfillOptions{})
		require.NoError(t, err)
	}
	assert.Equal(t, []int{1}, eagle.addCalls(), "Eagle got the link, so later runs find the item")
}

func TestASameNamedDifferentFileIsNotLinkedToAnotherTasksItem(t *testing.T) {
	f := newBackfillFixture(t)
	eagle, endpoint := newFakeEagle(t, nil)
	importer := f.importer(endpoint, true)

	first := f.task("https://site-a.example/p/1", f.file("image.jpg"))
	require.NoError(t, importer.ImportDownload(context.Background(), first))
	require.FileExists(t, filepath.Join(f.completedDir, "imported", "image.jpg"))

	// Another site's download saves a different image.jpg; its auto-import failed.
	path := filepath.Join(f.completedDir, "image.jpg")
	require.NoError(t, os.WriteFile(path, []byte("other picture"), 0644))
	other := f.task("https://site-b.example/p/2", path)
	require.NoError(t, f.repo.UpdateEagleState(other.ID, &domain.EagleTaskState{ImportStatus: "failed", Items: []domain.EagleTaskItem{}}))

	dry, err := importer.ImportPending(context.Background(), EagleBackfillOptions{DryRun: true})
	require.NoError(t, err)
	require.Len(t, dry.Pending, 1)
	assert.Equal(t, PendingTask, dry.Pending[0].Kind, "same name, different content: imported, not linked")

	run, err := importer.ImportPending(context.Background(), EagleBackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Imported, run.Errors)
	assert.Zero(t, run.Linked)
	assert.Equal(t, []int{1, 1}, eagle.addCalls())
	a, _ := f.repo.FindByID(first.ID)
	b, _ := f.repo.FindByID(other.ID)
	assert.NotEqual(t, a.Eagle.Items[0].ItemID, b.Eagle.Items[0].ItemID)
}

func TestIdenticalFileIsLinkedAfterTheFirstTaskMovedIt(t *testing.T) {
	f := newBackfillFixture(t)
	eagle, endpoint := newFakeEagle(t, nil)
	importer := f.importer(endpoint, true)

	first := f.task("https://example.com/p/1", f.file("image.jpg"))
	require.NoError(t, importer.ImportDownload(context.Background(), first))
	// The same picture downloaded again under another link (say ?s=20).
	again := f.task("https://example.com/p/1?s=20", f.file("image.jpg"))

	run, err := importer.ImportPending(context.Background(), EagleBackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Linked, run.Errors)
	assert.Equal(t, []int{1}, eagle.addCalls(), "not sent a second time")
	a, _ := f.repo.FindByID(first.ID)
	b, _ := f.repo.FindByID(again.ID)
	assert.Equal(t, a.Eagle.Items[0].ItemID, b.Eagle.Items[0].ItemID)
}
