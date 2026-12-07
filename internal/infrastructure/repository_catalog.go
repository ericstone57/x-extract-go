package infrastructure

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func shortText(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

var displayURL = regexp.MustCompile(`(?i)https?://[^\s]+`)

func captionExcerpt(text string) string {
	for _, line := range strings.Split(text, "\n") {
		clean := strings.TrimSpace(displayURL.ReplaceAllString(line, ""))
		if clean != "" {
			return shortText(clean, 120)
		}
	}
	return ""
}

// DisplayTitle prefers content on titleless social posts; raw metadata is retained.
func DisplayTitle(d *domain.Download) string {
	var meta domain.MediaMetadata
	_ = json.Unmarshal([]byte(d.Metadata), &meta)
	title, description := strings.TrimSpace(meta.Title), strings.TrimSpace(meta.Description)
	social := d.Platform == domain.PlatformTelegram || d.Platform == domain.PlatformX || d.Platform == domain.PlatformThreads || d.Platform == domain.PlatformInstagram
	if social {
		if excerpt := captionExcerpt(description); excerpt != "" {
			return excerpt
		}
	}
	generated := d.Platform == domain.PlatformTelegram && strings.Count(title, "_") >= 2
	if d.Platform == domain.PlatformInstagram && len(title) > 60 && !strings.ContainsAny(title, " \n") {
		generated = true
	}
	if title != "" && !generated {
		if excerpt := captionExcerpt(title); excerpt != "" {
			return excerpt
		}
	}
	u, err := url.Parse(d.URL)
	if err == nil && u.Hostname() != "" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		post := parts[len(parts)-1]
		source := meta.Uploader
		if source == "" {
			source = u.Hostname()
			if len(parts) > 1 && parts[0] != "c" {
				source = parts[0]
			}
		}
		return shortText(source+" · "+post, 160)
	}
	return "Download " + d.ID
}
func recordID(taskID, path string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(taskID+"\x00"+path)).String()
}

type fileObservation struct {
	isDir bool
	size  *int64
}

func (r *SQLiteDownloadRepository) importedSubdir() string {
	if r.ImportedSubdir != "" {
		return r.ImportedSubdir
	}
	return domain.DefaultImportedSubdir
}

func observePaths(paths []string, imported string) map[string]fileObservation {
	if len(paths) == 0 {
		return nil
	}
	obs := make(map[string]fileObservation, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		if _, done := obs[path]; done {
			continue
		}
		var item fileObservation
		if info, err := os.Stat(path); err == nil {
			if info.IsDir() {
				item.isDir = true
			} else {
				sz := info.Size()
				item.size = &sz
			}
		} else {
			moved := filepath.Join(filepath.Dir(path), imported, filepath.Base(path))
			if info, err := os.Stat(moved); err == nil && !info.IsDir() {
				sz := info.Size()
				item.size = &sz
			}
		}
		obs[path] = item
	}
	return obs
}

func catalogFileCandidates(d *domain.Download, meta domain.MediaMetadata) []string {
	var candidates []string
	candidates = append(candidates, meta.Files...)
	if d.FilePath != "" {
		candidates = append(candidates, d.FilePath)
	}
	if d.Eagle != nil {
		for _, item := range d.Eagle.Items {
			if item.FilePath != "" {
				candidates = append(candidates, item.FilePath)
			}
		}
	}
	return candidates
}

// observeDownloadFiles stats a completed task's files before acquiring writeMu
// or opening a SQLite transaction so a slow disk never stalls DB writes.
func (r *SQLiteDownloadRepository) observeDownloadFiles(d *domain.Download) map[string]fileObservation {
	if d == nil || d.Status != domain.StatusCompleted {
		return nil
	}
	var meta domain.MediaMetadata
	_ = json.Unmarshal([]byte(d.Metadata), &meta)
	return observePaths(catalogFileCandidates(d, meta), r.importedSubdir())
}

func (r *SQLiteDownloadRepository) observeMetadataFiles(raw string) map[string]fileObservation {
	if raw == "" {
		return nil
	}
	var meta domain.MediaMetadata
	if json.Unmarshal([]byte(raw), &meta) != nil {
		return nil
	}
	return observePaths(meta.Files, r.importedSubdir())
}

func (r *SQLiteDownloadRepository) observeEagleStateFiles(state *domain.EagleTaskState) map[string]fileObservation {
	if state == nil || len(state.Items) == 0 {
		return nil
	}
	paths := make([]string, 0, len(state.Items))
	for _, item := range state.Items {
		if item.FilePath != "" {
			paths = append(paths, item.FilePath)
		}
	}
	return observePaths(paths, r.importedSubdir())
}

func (r *SQLiteDownloadRepository) migrateCatalog() error {
	if err := r.db.AutoMigrate(&domain.CatalogTask{}, &domain.FileRecord{}, &domain.FileDestination{}); err != nil {
		return err
	}
	// Backfill missing projections in small restartable batches, excluding logs.
	for {
		var batch []domain.Download
		err := r.db.Omit("process_log").Where("NOT EXISTS (SELECT 1 FROM catalog_tasks WHERE catalog_tasks.id = downloads.id)").Order("id").Limit(200).Find(&batch).Error
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		batchObs := make([]map[string]fileObservation, len(batch))
		for idx := range batch {
			batchObs[idx] = r.observeDownloadFiles(&batch[idx])
		}
		if err := r.db.Transaction(func(tx *gorm.DB) error {
			for idx := range batch {
				if err := r.syncCatalog(tx, &batch[idx], batchObs[idx]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *SQLiteDownloadRepository) syncCatalog(tx *gorm.DB, d *domain.Download, obs map[string]fileObservation) error {
	var meta domain.MediaMetadata
	_ = json.Unmarshal([]byte(d.Metadata), &meta)
	if d.Status == domain.StatusCompleted {
		candidates := append([]string{}, meta.Files...)
		if d.FilePath != "" {
			stat, known := obs[d.FilePath]
			if (known && !stat.isDir && stat.size != nil) || filepath.Ext(d.FilePath) != "" {
				candidates = append(candidates, d.FilePath)
			}
		}
		if d.Eagle != nil {
			for _, item := range d.Eagle.Items {
				if item.FilePath != "" {
					candidates = append(candidates, item.FilePath)
				}
			}
		}
		seen := map[string]bool{}
		for _, path := range candidates {
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			stat := obs[path]
			if stat.isDir {
				continue
			}
			rec := domain.FileRecord{ID: recordID(d.ID, path), TaskID: d.ID, Name: filepath.Base(path), OriginalPath: path, SourceURL: d.URL, Platform: d.Platform, RecordedAt: d.CreatedAt, Evidence: "task_metadata", ContentType: mime.TypeByExtension(filepath.Ext(path))}
			if d.CompletedAt != nil {
				rec.RecordedAt = *d.CompletedAt
			}
			if stat.size != nil {
				size := *stat.size
				rec.Size = &size
				rec.Evidence = "observed_file"
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rec).Error; err != nil {
				return err
			}
			if rec.Size != nil {
				if err := tx.Model(&domain.FileRecord{}).Where("id = ? AND size IS NULL", rec.ID).Updates(map[string]interface{}{"size": *rec.Size, "content_type": rec.ContentType, "evidence": rec.Evidence}).Error; err != nil {
					return err
				}
			}
		}
		if d.Eagle != nil {
			for _, item := range d.Eagle.Items {
				if item.ItemID == "" {
					continue
				}
				key := item.FilePath
				if key == "" {
					key = "eagle:" + d.Eagle.Library.Path + ":" + item.ItemID
					rec := domain.FileRecord{ID: recordID(d.ID, key), TaskID: d.ID, Name: "Eagle item " + item.ItemID, SourceURL: d.URL, Platform: d.Platform, RecordedAt: d.CreatedAt, Evidence: "eagle_receipt"}
					if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rec).Error; err != nil {
						return err
					}
				}
				fid := recordID(d.ID, key)
				receipt := domain.FileDestination{ID: recordID(fid, "eagle:"+d.Eagle.Library.Path+":"+item.ItemID), FileID: fid, Kind: "eagle", Name: d.Eagle.Library.Name, Location: d.Eagle.Library.Path, ExternalID: item.ItemID, Status: item.ImportStatus, ImportedAt: item.ImportedAt}
				// A failed check must not replace the last successful verification time.
				if d.Eagle.ImportError == "" && d.Eagle.CaptionError == "" && (item.ImportStatus == "linked" || item.ImportStatus == "imported") {
					stamp := d.Eagle.CheckedAt
					receipt.CheckedAt = &stamp
				}
				columns := []string{"name", "status", "imported_at"}
				if receipt.CheckedAt != nil {
					columns = append(columns, "checked_at")
				}
				if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns(columns)}).Create(&receipt).Error; err != nil {
					return err
				}
			}
		}
	}
	summary := domain.CatalogTask{ID: d.ID, URL: d.URL, Platform: d.Platform, Title: DisplayTitle(d), Status: d.Status, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, NeedsAttention: d.Status == domain.StatusFailed}
	summary.SearchText = strings.ToLower(shortText(summary.Title+" "+d.URL+" "+meta.Uploader+" "+meta.Description+" "+d.ID, 4096))
	if err := tx.Model(&domain.FileRecord{}).Where("task_id = ?", d.ID).Count(&summary.FileCount).Error; err != nil {
		return err
	}
	var kinds []string
	if err := tx.Table("file_destinations").Distinct("kind").Where("file_id IN (SELECT id FROM file_records WHERE task_id = ?)", d.ID).Pluck("kind", &kinds).Error; err != nil {
		return err
	}
	if len(kinds) > 1 {
		summary.Destination = "multiple"
	} else if len(kinds) == 1 {
		summary.Destination = kinds[0]
	}
	if d.Eagle != nil {
		summary.CaptionStatus = d.Eagle.CaptionStatus
		summary.ImportStatus = d.Eagle.ImportStatus
		summary.NeedsAttention = summary.NeedsAttention || d.Eagle.ImportStatus == "failed" || d.Eagle.ImportStatus == "partial" || d.Eagle.CaptionStatus == "missing" || d.Eagle.CaptionStatus == "failed" || d.Eagle.CaptionStatus == "needs_attention" || d.Eagle.CaptionStatus == "partial"
	}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"url", "platform", "title", "status", "file_count", "destination", "caption_status", "import_status", "needs_attention", "search_text", "updated_at"})}).Create(&summary).Error
}
func (r *SQLiteDownloadRepository) syncCatalogID(tx *gorm.DB, id string, obs map[string]fileObservation) error {
	var d domain.Download
	if err := tx.Omit("process_log").First(&d, "id = ?", id).Error; err != nil {
		return err
	}
	return r.syncCatalog(tx, &d, obs)
}

type catalogCursor struct {
	Time time.Time `json:"t"`
	ID   string    `json:"id"`
}

func encodeCursor(t time.Time, id string) string {
	b, _ := json.Marshal(catalogCursor{t, id})
	return base64.RawURLEncoding.EncodeToString(b)
}
func applyCursor(db *gorm.DB, value, column string) (*gorm.DB, error) {
	if value == "" {
		return db, nil
	}
	if len(value) > 512 {
		return nil, fmt.Errorf("invalid cursor")
	}
	b, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("invalid cursor")
	}
	var c catalogCursor
	if json.Unmarshal(b, &c) != nil || c.ID == "" || c.Time.IsZero() {
		return nil, fmt.Errorf("invalid cursor")
	}
	return db.Where("("+column+", id) < (?, ?)", c.Time, c.ID), nil
}
func queryLimit(n int) int {
	if n < 1 {
		return 50
	}
	if n > 100 {
		return 100
	}
	return n
}
func literalLike(s string) string {
	return "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(strings.ToLower(s)) + "%"
}
func (r *SQLiteDownloadRepository) QueryTasks(q domain.CatalogQuery) (*domain.CatalogPage[domain.CatalogTask], error) {
	db := r.db.Model(&domain.CatalogTask{})
	db = db.Where("archived = ?", q.View == "archived")
	switch q.View {
	case "active":
		db = db.Where("status IN ?", []string{"queued", "processing"})
	case "attention":
		db = db.Where("needs_attention = ?", true)
	case "finished":
		db = db.Where("status = ?", "completed")
	}
	if q.Platform != "" {
		db = db.Where("platform = ?", q.Platform)
	}
	if q.Search != "" {
		db = db.Where("search_text LIKE ? ESCAPE '\\'", literalLike(q.Search))
	}
	page := &domain.CatalogPage[domain.CatalogTask]{Items: []domain.CatalogTask{}}
	if err := db.Count(&page.Total).Error; err != nil {
		return nil, err
	}
	db, err := applyCursor(db, q.Cursor, "created_at")
	if err != nil {
		return nil, err
	}
	limit := queryLimit(q.Limit)
	if err := db.Omit("search_text").Order("created_at DESC, id DESC").Limit(limit + 1).Find(&page.Items).Error; err != nil {
		return nil, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.CreatedAt, last.ID)
	}
	return page, nil
}
func (r *SQLiteDownloadRepository) QueryFiles(q domain.CatalogQuery) (*domain.CatalogPage[domain.FileRecord], error) {
	db := r.db.Model(&domain.FileRecord{})
	if q.FileID != "" {
		db = db.Where("id = ?", q.FileID)
	}
	if q.TaskID != "" {
		db = db.Where("task_id = ?", q.TaskID)
	}
	if q.Platform != "" {
		db = db.Where("platform = ?", q.Platform)
	}
	if q.Search != "" {
		pattern := literalLike(q.Search)
		db = db.Where("(LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(source_url) LIKE ? ESCAPE '\\')", pattern, pattern)
	}
	page := &domain.CatalogPage[domain.FileRecord]{Items: []domain.FileRecord{}}
	if err := db.Count(&page.Total).Error; err != nil {
		return nil, err
	}
	db, err := applyCursor(db, q.Cursor, "recorded_at")
	if err != nil {
		return nil, err
	}
	limit := queryLimit(q.Limit)
	if err := db.Preload("Destinations").Order("recorded_at DESC, id DESC").Limit(limit + 1).Find(&page.Items).Error; err != nil {
		return nil, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.RecordedAt, last.ID)
	}
	return page, nil
}
func (r *SQLiteDownloadRepository) SetArchived(id string, archived bool) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	result := r.db.Model(&domain.CatalogTask{}).Where("id = ? AND status NOT IN ?", id, []string{"queued", "processing"}).Update("archived", archived)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("only inactive tasks can be archived")
	}
	r.Events.Publish(events.Event{Kind: events.TaskChanged, TaskID: id})
	return nil
}
func (r *SQLiteDownloadRepository) AddFileDestination(id string, dest domain.FileDestination) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	var taskID string
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var file domain.FileRecord
		if err := tx.First(&file, "id = ?", id).Error; err != nil {
			return err
		}
		dest.ID = uuid.NewString()
		dest.FileID = id
		dest.Kind = "recorded"
		dest.Status = "recorded"
		dest.ImportedAt = nil
		dest.CheckedAt = nil
		if err := tx.Create(&dest).Error; err != nil {
			return err
		}
		var task domain.Download
		if err := tx.Omit("process_log").First(&task, "id = ?", file.TaskID).Error; err == gorm.ErrRecordNotFound {
			return nil
		} else if err != nil {
			return err
		}
		taskID = task.ID
		return r.syncCatalog(tx, &task, nil)
	})
	if err == nil && taskID != "" {
		r.Events.Publish(events.Event{Kind: events.TaskChanged, TaskID: taskID})
	}
	return err
}
