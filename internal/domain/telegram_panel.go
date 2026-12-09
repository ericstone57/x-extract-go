package domain

import "time"

// TelegramTaskMessage links a download task to a live Telegram status card so
// each submitted link updates independently and survives server restarts.
// For a multi-link message, BatchTaskIDs holds the comma-separated task IDs
// displayed on the shared batch card.
type TelegramTaskMessage struct {
	TaskID       string    `gorm:"primaryKey"`
	ChatID       int64     `gorm:"primaryKey"`
	MessageID    int64     `gorm:"not null"`
	BatchTaskIDs string    `gorm:"type:text"`
	Fingerprint  string    `gorm:"type:text"`
	UpdatedAt    time.Time `gorm:"index"`
}

// TelegramMessageRepository persists the mapping from tasks to Telegram status
// card messages.
type TelegramMessageRepository interface {
	SaveTaskMessage(msg *TelegramTaskMessage) error
	FindTaskMessages(taskID string) ([]TelegramTaskMessage, error)
	FindTaskMessage(taskID string, chatID int64) (*TelegramTaskMessage, error)
	PruneTaskMessages(before time.Time) error
}
