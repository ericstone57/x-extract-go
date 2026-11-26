package infrastructure

import (
	"errors"

	"github.com/yourusername/x-extract-go/internal/domain"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *SQLiteDownloadRepository) LoadTelegramPanel(chatID int64) (*domain.TelegramPanel, error) {
	var panel domain.TelegramPanel
	err := r.db.First(&panel, "chat_id = ?", chatID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &panel, err
}
func (r *SQLiteDownloadRepository) SaveTelegramPanel(panel *domain.TelegramPanel) error {
	return r.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(panel).Error
}
