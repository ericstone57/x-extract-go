package infrastructure

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// SQLiteDownloadRepository implements DownloadRepository and TelegramChannelRepository using SQLite
type SQLiteDownloadRepository struct {
	db *gorm.DB
	// ImportedSubdir is the Eagle import folder next to completed files
	// (config eagle.imported_subdir); empty means the default.
	ImportedSubdir string
	// Events, if set, receives an event after every committed task write.
	Events *events.Bus
	// writeMu orders task writes with their events: without it two writes
	// could commit in one order and publish in the other (say, a claim and a
	// cancel), and listeners would keep the older state.
	writeMu sync.Mutex
}

// published runs a write and, when it commits, publishes the event.
func (r *SQLiteDownloadRepository) published(err error, e events.Event) error {
	if err == nil {
		r.Events.Publish(e)
	}
	return err
}

// NewSQLiteDownloadRepository creates a new SQLite repository
func NewSQLiteDownloadRepository(dbPath string) (*SQLiteDownloadRepository, error) {
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	if sqlDB, err := db.DB(); err == nil {
		// SQLite supports one writer at a time; keeping a single pooled
		// connection avoids SQLITE_BUSY contention between goroutines and
		// ensures PRAGMA settings apply to every query.
		sqlDB.SetMaxOpenConns(1)
	}
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA synchronous=NORMAL",
	} {
		if err := db.Exec(pragma).Error; err != nil {
			return nil, fmt.Errorf("configure sqlite (%s): %w", pragma, err)
		}
	}

	// Auto-migrate the schema for Download and TelegramChannel
	if err := db.AutoMigrate(&domain.Download{}, &domain.TelegramChannel{}); err != nil {
		return nil, fmt.Errorf("failed to migrate database: %w", err)
	}

	// Auto-migrate the message cache and Telegram card tracking tables
	if err := db.AutoMigrate(&domain.TelegramMessageCache{}, &domain.TelegramTaskMessage{}); err != nil {
		return nil, fmt.Errorf("failed to migrate message cache: %w", err)
	}

	repo := &SQLiteDownloadRepository{db: db}
	if err := repo.migrateCatalog(); err != nil {
		return nil, fmt.Errorf("migrate download catalog: %w", err)
	}
	return repo, nil
}

// Create creates a new download
func (r *SQLiteDownloadRepository) Create(download *domain.Download) error {
	obs := r.observeDownloadFiles(download)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.published(r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(download).Error; err != nil {
			return err
		}
		return r.syncCatalog(tx, download, obs)
	}), events.Changed(download))
}

// FindByURL finds the most recent download matching the URL with any of the given statuses.
// Returns nil, nil if no matching download is found.
func (r *SQLiteDownloadRepository) FindByURL(url string, statuses []domain.DownloadStatus) (*domain.Download, error) {
	var download domain.Download
	err := r.db.Where("url = ? AND status IN ?", url, statuses).
		Order("created_at DESC").
		First(&download).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &download, nil
}

// Update updates an existing download
func (r *SQLiteDownloadRepository) Update(download *domain.Download) error {
	obs := r.observeDownloadFiles(download)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	// Use Update with explicit columns to ensure all fields are saved
	updated := false
	err := r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(download).Updates(taskColumns(download))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		updated = true
		return r.syncCatalogID(tx, download.ID, obs)
	})
	if err == nil && updated {
		r.Events.Publish(events.Changed(download))
	}
	return err
}

// taskColumns are the fields Update and SaveClaimed write. A map, unlike a
// struct, also writes zero values (an empty error, a nil completion time).
func taskColumns(d *domain.Download) map[string]interface{} {
	return map[string]interface{}{
		"status":        d.Status,
		"filters":       d.Filters,
		"file_path":     d.FilePath,
		"metadata":      d.Metadata,
		"process_log":   d.ProcessLog,
		"error_message": d.ErrorMessage,
		"retry_count":   d.RetryCount,
		"started_at":    d.StartedAt,
		"completed_at":  d.CompletedAt,
		"updated_at":    time.Now(),
	}
}

// Delete deletes a download by ID
func (r *SQLiteDownloadRepository) Delete(id string) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.published(r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&domain.Download{}, "id = ?", id).Error; err != nil {
			return err
		}
		return tx.Delete(&domain.CatalogTask{}, "id = ?", id).Error
	}), events.Event{Kind: events.TaskDeleted, TaskID: id})
}

// FindByID finds a download by ID
func (r *SQLiteDownloadRepository) FindByID(id string) (*domain.Download, error) {
	var download domain.Download
	err := r.db.First(&download, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: %s", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	return &download, nil
}

// FindByStatus finds downloads by status
func (r *SQLiteDownloadRepository) FindByStatus(status domain.DownloadStatus) ([]*domain.Download, error) {
	var downloads []*domain.Download
	err := r.db.Where("status = ?", status).Find(&downloads).Error
	return downloads, err
}

// ResetOrphanedProcessing resets downloads that are stuck in processing state
// This handles cases where the server was killed during download
// Returns the number of downloads that were reset
func (r *SQLiteDownloadRepository) ResetOrphanedProcessing() (int64, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	var count int64
	var ids []string
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&domain.Download{}).Where("status = ?", domain.StatusProcessing).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		result := tx.Model(&domain.Download{}).Where("id IN ?", ids).Update("status", domain.StatusQueued)
		if result.Error != nil {
			return result.Error
		}
		count = result.RowsAffected
		for _, id := range ids {
			if err := r.syncCatalogID(tx, id, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		for _, id := range ids {
			r.Events.Publish(events.Event{Kind: events.TaskChanged, TaskID: id, Status: domain.StatusQueued})
		}
	}
	return count, err
}

// Claim marks the next queued task of platform as processing under claimID.
func (r *SQLiteDownloadRepository) Claim(platform domain.Platform, claimID string) (*domain.Download, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	var claimed *domain.Download
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var d domain.Download
		err := tx.Where("status = ? AND platform = ?", domain.StatusQueued, platform).
			Order("priority DESC, created_at ASC").First(&d).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		now := time.Now()
		// The status condition makes the claim atomic even against other writers.
		result := tx.Model(&domain.Download{}).Where("id = ? AND status = ?", d.ID, domain.StatusQueued).
			Updates(map[string]interface{}{"status": domain.StatusProcessing, "claim_id": claimID, "started_at": now, "updated_at": now})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		d.Status, d.ClaimID, d.StartedAt, d.UpdatedAt = domain.StatusProcessing, claimID, &now, now
		claimed = &d
		return r.syncCatalogID(tx, d.ID, nil)
	})
	if err != nil || claimed == nil {
		return nil, err
	}
	r.Events.Publish(events.Changed(claimed))
	return claimed, nil
}

// Cancel marks a task cancelled unless it already finished or was cancelled.
func (r *SQLiteDownloadRepository) Cancel(id string) (bool, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	changed := false
	err := r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&domain.Download{}).
			Where("id = ? AND status NOT IN ?", id, []domain.DownloadStatus{domain.StatusCompleted, domain.StatusCancelled}).
			Updates(map[string]interface{}{"status": domain.StatusCancelled, "updated_at": time.Now()})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		changed = true
		return r.syncCatalogID(tx, id, nil)
	})
	if err == nil && changed {
		r.Events.Publish(events.Event{Kind: events.TaskChanged, TaskID: id, Status: domain.StatusCancelled})
	}
	return changed, err
}

// SaveClaimed writes a claimed task only while its claim still holds.
func (r *SQLiteDownloadRepository) SaveClaimed(download *domain.Download) error {
	obs := r.observeDownloadFiles(download)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	err := r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&domain.Download{}).
			Where("id = ? AND claim_id = ? AND status = ?", download.ID, download.ClaimID, domain.StatusProcessing).
			Updates(taskColumns(download))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return domain.ErrNotClaimed
		}
		return r.syncCatalogID(tx, download.ID, obs)
	})
	return r.published(err, events.Changed(download))
}

// FindAll finds all downloads matching filter.
func (r *SQLiteDownloadRepository) FindAll(filter domain.DownloadFilter) ([]*domain.Download, error) {
	var downloads []*domain.Download
	query := r.db
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	if filter.Platform != "" {
		query = query.Where("platform = ?", filter.Platform)
	}
	if filter.URL != "" {
		query = query.Where("url = ?", filter.URL)
	}
	err := query.Order("created_at DESC").Find(&downloads).Error
	return downloads, err
}

// Count returns the total number of downloads
func (r *SQLiteDownloadRepository) Count() (int64, error) {
	var count int64
	err := r.db.Model(&domain.Download{}).Count(&count).Error
	return count, err
}

// CountByStatus returns the number of downloads by status
func (r *SQLiteDownloadRepository) CountByStatus(status domain.DownloadStatus) (int64, error) {
	var count int64
	err := r.db.Model(&domain.Download{}).Where("status = ?", status).Count(&count).Error
	return count, err
}

// CountActive returns the number of active downloads (queued + processing)
func (r *SQLiteDownloadRepository) CountActive() (int64, error) {
	var count int64
	err := r.db.Model(&domain.Download{}).
		Where("status IN ?", []domain.DownloadStatus{domain.StatusQueued, domain.StatusProcessing}).
		Count(&count).Error
	return count, err
}

// GetStats returns download statistics
func (r *SQLiteDownloadRepository) GetStats() (*domain.DownloadStats, error) {
	stats := &domain.DownloadStats{}

	// Get total count
	if err := r.db.Model(&domain.Download{}).Count(&stats.Total).Error; err != nil {
		return nil, err
	}

	// Get counts by status
	statusCounts := []struct {
		Status domain.DownloadStatus
		Count  int64
	}{}

	if err := r.db.Model(&domain.Download{}).
		Select("status, count(*) as count").
		Group("status").
		Scan(&statusCounts).Error; err != nil {
		return nil, err
	}

	for _, sc := range statusCounts {
		switch sc.Status {
		case domain.StatusQueued:
			stats.Queued = sc.Count
		case domain.StatusProcessing:
			stats.Processing = sc.Count
		case domain.StatusCompleted:
			stats.Completed = sc.Count
		case domain.StatusFailed:
			stats.Failed = sc.Count
		case domain.StatusCancelled:
			stats.Cancelled = sc.Count
		}
	}

	return stats, nil
}

// Close closes the database connection
func (r *SQLiteDownloadRepository) Close() error {
	sqlDB, err := r.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// ============================================================================
// TelegramChannelRepository implementation
// ============================================================================

// GetChannelName retrieves the channel name for a given channel ID
// Returns empty string if not found
func (r *SQLiteDownloadRepository) GetChannelName(channelID string) (string, error) {
	var channel domain.TelegramChannel
	err := r.db.Select("channel_name").Where("channel_id = ?", channelID).First(&channel).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return "", nil
		}
		return "", err
	}
	return channel.ChannelName, nil
}

// GetChannel retrieves the full channel record for a given channel ID
// Returns nil if not found
func (r *SQLiteDownloadRepository) GetChannel(channelID string) (*domain.TelegramChannel, error) {
	var channel domain.TelegramChannel
	err := r.db.Where("channel_id = ?", channelID).First(&channel).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &channel, nil
}

// UpdateChannelList updates or inserts multiple channels
// channels is a map of channelID -> TelegramChannel
func (r *SQLiteDownloadRepository) UpdateChannelList(channels map[string]*domain.TelegramChannel) error {
	if len(channels) == 0 {
		return nil
	}

	// Convert map to slice
	channelList := make([]*domain.TelegramChannel, 0, len(channels))
	now := time.Now()
	for _, ch := range channels {
		ch.LastUpdatedAt = now
		channelList = append(channelList, ch)
	}

	// Upsert all channels (insert or update on conflict)
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "channel_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"channel_name", "channel_type", "username", "last_updated_at"}),
	}).Create(&channelList).Error
}

// ShouldUpdateChannelList checks if the channel list needs updating
// Returns true if the list is empty or the newest record is older than maxAge
func (r *SQLiteDownloadRepository) ShouldUpdateChannelList(maxAge time.Duration) (bool, error) {
	var count int64
	if err := r.db.Model(&domain.TelegramChannel{}).Count(&count).Error; err != nil {
		return true, err
	}

	// If no records, should update
	if count == 0 {
		return true, nil
	}

	// Check the most recent update time
	lastUpdate, err := r.GetLastUpdateTime()
	if err != nil {
		return true, err
	}

	// If last update is older than maxAge, should update
	return time.Since(lastUpdate) > maxAge, nil
}

// GetLastUpdateTime returns the most recent LastUpdatedAt time
// Returns zero time if no records exist
func (r *SQLiteDownloadRepository) GetLastUpdateTime() (time.Time, error) {
	var channel domain.TelegramChannel
	err := r.db.Order("last_updated_at DESC").First(&channel).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	return channel.LastUpdatedAt, nil
}

// ============================================================================
// TelegramMessageCacheRepository implementation
// ============================================================================

// GetMessage retrieves cached message data for a specific channel+message
// Returns nil if not found
func (r *SQLiteDownloadRepository) GetMessage(channelID, messageID string) (*domain.TelegramMessageCache, error) {
	var cache domain.TelegramMessageCache
	err := r.db.Where("channel_id = ? AND message_id = ?", channelID, messageID).First(&cache).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &cache, nil
}

// SaveMessage saves a single message to cache
func (r *SQLiteDownloadRepository) SaveMessage(cache *domain.TelegramMessageCache) error {
	return r.db.Save(cache).Error
}

// SaveMessages saves multiple messages in batch (more efficient)
// This is the key optimization - bulk save all messages from one channel export
func (r *SQLiteDownloadRepository) SaveMessages(caches []domain.TelegramMessageCache) error {
	if len(caches) == 0 {
		return nil
	}
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "channel_id"}, {Name: "message_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"text", "date", "sender_id", "sender_name", "media_type", "grouped_id", "cached_at"}),
	}).Create(&caches).Error
}

// GetCachedMessages returns a map of messageID -> true for all cached messages in a channel
func (r *SQLiteDownloadRepository) GetCachedMessages(channelID string) (map[string]bool, error) {
	var caches []domain.TelegramMessageCache
	err := r.db.Select("message_id").Where("channel_id = ?", channelID).Find(&caches).Error
	if err != nil {
		return nil, err
	}
	result := make(map[string]bool, len(caches))
	for _, c := range caches {
		result[c.MessageID] = true
	}
	return result, nil
}

// HasChannelCache checks if a channel has any cached messages
func (r *SQLiteDownloadRepository) HasChannelCache(channelID string) (bool, error) {
	var count int64
	err := r.db.Model(&domain.TelegramMessageCache{}).Where("channel_id = ?", channelID).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetMaxDate gets the maximum cached date for a channel (for smart incremental export)
// Returns 0 if no messages are cached
func (r *SQLiteDownloadRepository) GetMaxDate(channelID string) (int64, error) {
	var result struct {
		MaxDate int64
	}
	err := r.db.Model(&domain.TelegramMessageCache{}).
		Select("MAX(date) as max_date").
		Where("channel_id = ?", channelID).
		Scan(&result).Error
	if err != nil {
		return 0, err
	}
	return result.MaxDate, nil
}

// GetMessagesByGroupedID retrieves all cached messages with the same grouped ID in a channel
// Used to find text from other messages in a media group/album
func (r *SQLiteDownloadRepository) GetMessagesByGroupedID(channelID, groupedID string) ([]domain.TelegramMessageCache, error) {
	var caches []domain.TelegramMessageCache
	err := r.db.Where("channel_id = ? AND grouped_id = ?", channelID, groupedID).Find(&caches).Error
	if err != nil {
		return nil, err
	}
	return caches, nil
}

// GetNearbyMessages retrieves cached messages near a given message ID (±range)
// Used as a fallback when grouped_id is not available to guess text from nearby messages
func (r *SQLiteDownloadRepository) GetNearbyMessages(channelID, messageID string, msgRange int) ([]domain.TelegramMessageCache, error) {
	msgID, err := strconv.Atoi(messageID)
	if err != nil {
		return nil, fmt.Errorf("invalid message ID: %w", err)
	}

	minID := msgID - msgRange
	maxID := msgID + msgRange

	var caches []domain.TelegramMessageCache
	err = r.db.Where("channel_id = ? AND CAST(message_id AS INTEGER) BETWEEN ? AND ? AND message_id != ?",
		channelID, minID, maxID, messageID).Find(&caches).Error
	if err != nil {
		return nil, err
	}
	return caches, nil
}

// UpdateMetadataIfUnchanged updates only metadata for an unchanged completed task.
func (r *SQLiteDownloadRepository) UpdateMetadataIfUnchanged(id, previous, metadata string) (bool, error) {
	obs := r.observeMetadataFiles(metadata)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	changed := false
	err := r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&domain.Download{}).Where("id = ? AND status = ? AND COALESCE(metadata, '') = ?", id, domain.StatusCompleted, previous).Updates(map[string]interface{}{"metadata": metadata, "updated_at": time.Now()})
		if result.Error != nil {
			return result.Error
		}
		changed = result.RowsAffected == 1
		if changed {
			return r.syncCatalogID(tx, id, obs)
		}
		return nil
	})
	if err == nil && changed {
		r.Events.Publish(events.Event{Kind: events.TaskChanged, TaskID: id})
	}
	return changed, err
}

// UpdateEagleState never overwrites task metadata or resurrects a deleted task.
func (r *SQLiteDownloadRepository) UpdateEagleState(id string, state *domain.EagleTaskState) error {
	obs := r.observeEagleStateFiles(state)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return r.published(r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&domain.Download{}).Where("id = ? AND status = ?", id, domain.StatusCompleted).Updates(map[string]interface{}{"eagle_state": string(data), "updated_at": time.Now()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("task changed or was deleted while saving Eagle state")
		}
		return r.syncCatalogID(tx, id, obs)
	}), events.Event{Kind: events.TaskChanged, TaskID: id})
}
