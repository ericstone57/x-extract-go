package domain

import "time"

// TelegramPanel stores one resumable control message for each authorized chat.
type TelegramPanel struct {
	ChatID      int64 `gorm:"primaryKey"`
	MessageID   int64
	State       string `gorm:"type:text"`
	Fingerprint string
	UpdatedAt   time.Time
}

type TelegramPanelRepository interface {
	LoadTelegramPanel(chatID int64) (*TelegramPanel, error)
	SaveTelegramPanel(panel *TelegramPanel) error
}
