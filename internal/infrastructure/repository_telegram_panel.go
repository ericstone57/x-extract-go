package infrastructure

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func (r *SQLiteDownloadRepository) SaveTaskMessage(msg *domain.TelegramTaskMessage) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = time.Now()
	}
	return r.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(msg).Error
}

func (r *SQLiteDownloadRepository) FindTaskMessages(taskID string) ([]domain.TelegramTaskMessage, error) {
	var msgs []domain.TelegramTaskMessage
	err := r.db.Where("task_id = ?", taskID).Find(&msgs).Error
	return msgs, err
}

func (r *SQLiteDownloadRepository) FindTaskMessage(taskID string, chatID int64) (*domain.TelegramTaskMessage, error) {
	var msg domain.TelegramTaskMessage
	err := r.db.First(&msg, "task_id = ? AND chat_id = ?", taskID, chatID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &msg, err
}

func (r *SQLiteDownloadRepository) PruneTaskMessages(before time.Time) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.db.Where("updated_at < ?", before).Delete(&domain.TelegramTaskMessage{}).Error
}
