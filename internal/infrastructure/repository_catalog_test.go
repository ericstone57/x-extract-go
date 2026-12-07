package infrastructure

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestCatalogHistorySurvivesFileAndTaskRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	r, err := NewSQLiteDownloadRepository(path)
	require.NoError(t, err)
	media := filepath.Join(t.TempDir(), "sample.mp4")
	require.NoError(t, os.WriteFile(media, []byte("media content"), 0600))
	d := domain.NewDownload("https://t.me/channel/123", domain.PlatformTelegram, domain.ModeDefault)
	d.MarkCompleted(media)
	d.Metadata = `{"description":"A caption without a title"}`
	require.NoError(t, r.Create(d))
	page, err := r.QueryFiles(domain.CatalogQuery{TaskID: d.ID})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	file := page.Items[0]
	require.NotNil(t, file.Size)
	require.EqualValues(t, 13, *file.Size)
	now := time.Now()
	require.NoError(t, r.AddFileDestination(file.ID, domain.FileDestination{Name: "Archive", Location: "/offline/archive", Kind: "eagle", Status: "verified", CheckedAt: &now}))
	require.NoError(t, os.Remove(media))
	require.NoError(t, r.Update(d))
	require.NoError(t, r.SetArchived(d.ID, true))
	tasks, err := r.QueryTasks(domain.CatalogQuery{})
	require.NoError(t, err)
	require.Empty(t, tasks.Items)
	require.NoError(t, r.Delete(d.ID))
	require.NoError(t, r.Close())
	r, err = NewSQLiteDownloadRepository(path)
	require.NoError(t, err)
	defer r.Close()
	page, err = r.QueryFiles(domain.CatalogQuery{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, file.ID, page.Items[0].ID)
	require.EqualValues(t, 13, *page.Items[0].Size)
	require.Len(t, page.Items[0].Destinations, 1)
	dest := page.Items[0].Destinations[0]
	require.Equal(t, "recorded", dest.Kind)
	require.Equal(t, "recorded", dest.Status)
	require.Nil(t, dest.CheckedAt)
}
func TestCatalogCursorAndTitle(t *testing.T) {
	r, cleanup := setupTestRepo(t)
	defer cleanup()
	stamp := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 8; i++ {
		d := domain.NewDownload(fmt.Sprintf("https://x.com/author/status/%d", i), domain.PlatformX, domain.ModeDefault)
		d.ID = fmt.Sprintf("id-%02d", i)
		d.CreatedAt = stamp
		d.Metadata = `{"title":"generated", "description":"中文 caption 100%_ done"}`
		require.NoError(t, r.Create(d))
	}
	first, err := r.QueryTasks(domain.CatalogQuery{Limit: 3, Search: "100%_"})
	require.NoError(t, err)
	require.Len(t, first.Items, 3)
	require.EqualValues(t, 8, first.Total)
	require.Equal(t, "中文 caption 100%_ done", first.Items[0].Title)
	d := domain.NewDownload("https://x.com/a/status/new", domain.PlatformX, domain.ModeDefault)
	require.NoError(t, r.Create(d))
	second, err := r.QueryTasks(domain.CatalogQuery{Limit: 3, Cursor: first.NextCursor, Search: "100%_"})
	require.NoError(t, err)
	require.Len(t, second.Items, 3)
	require.NotEqual(t, first.Items[2].ID, second.Items[0].ID)
	require.Equal(t, "id-04", second.Items[0].ID)
	_, err = r.QueryTasks(domain.CatalogQuery{Cursor: "invalid"})
	require.Error(t, err)
	require.Error(t, r.SetArchived(d.ID, true))
	d.Status = domain.StatusProcessing
	require.NoError(t, r.Update(d))
	n, err := r.ResetOrphanedProcessing()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	page, err := r.QueryTasks(domain.CatalogQuery{Search: d.ID})
	require.NoError(t, err)
	require.Equal(t, domain.StatusQueued, page.Items[0].Status)
	require.Equal(t, "channel · 123", domain.DisplayTitle(&domain.Download{URL: "https://t.me/channel/123", Platform: domain.PlatformTelegram, Metadata: `{"title":"channel_123_video"}`}))
}
func TestCaptionExcerptFallbacks(t *testing.T) {
	for _, tc := range []struct {
		platform   domain.Platform
		meta, want string
	}{
		{domain.PlatformX, `{"description":"https://t.co/only"}`, "author · 123"},
		{domain.PlatformTelegram, `{"description":"First line\n\nLong promotional text"}`, "First line"},
		{domain.PlatformInstagram, `{"title":"random-generated-asset", "description":"A real caption https://example.com"}`, "A real caption"},
	} {
		d := &domain.Download{ID: "id", Platform: tc.platform, Metadata: tc.meta, URL: "https://example.com/author/123"}
		require.Equal(t, tc.want, domain.DisplayTitle(d))
	}
}

func TestCatalogLargeHistory(t *testing.T) {
	if os.Getenv("X_EXTRACT_SCALE_TEST") != "1" {
		t.Skip("explicit scale check")
	}
	r, cleanup := setupTestRepo(t)
	defer cleanup()
	// Use projections directly to model large history without external downloads.
	require.NoError(t, r.db.Exec(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<100000) INSERT INTO catalog_tasks (id,url,platform,title,status,file_count,archived,needs_attention,search_text,created_at,updated_at) SELECT printf('%08d',x),'https://t.me/channel/'||x,'telegram','Caption '||x,'completed',3,0,0,'caption 中文 '||x,datetime('2025-01-01','+'||x||' seconds'),datetime('2025-01-01') FROM n`).Error)
	require.NoError(t, r.db.Exec(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<300000) INSERT INTO file_records (id,task_id,name,platform,recorded_at) SELECT printf('f%08d',x),printf('%08d',(x+2)/3),'file-'||x||'.mp4','telegram',datetime('2025-01-01','+'||x||' seconds') FROM n`).Error)
	for _, q := range []domain.CatalogQuery{{Limit: 50}, {Limit: 50, Search: "中文 998"}, {Limit: 50, Cursor: encodeCursor(time.Date(2025, 1, 1, 1, 0, 0, 0, time.UTC), "00003600")}} {
		start := time.Now()
		p, err := r.QueryTasks(q)
		require.NoError(t, err)
		b, _ := json.Marshal(p)
		require.LessOrEqual(t, len(p.Items), 50)
		t.Logf("task search=%t deep=%t rows=%d bytes=%d duration=%s", q.Search != "", q.Cursor != "", len(p.Items), len(b), time.Since(start))
	}
	start := time.Now()
	files, err := r.QueryFiles(domain.CatalogQuery{Limit: 50})
	require.NoError(t, err)
	require.EqualValues(t, 300000, files.Total)
	t.Logf("300k files first page duration=%s", time.Since(start))
}
