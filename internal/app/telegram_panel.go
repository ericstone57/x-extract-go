package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/x-extract-go/internal/domain"
)

const botPageSize = 6

type botReplyContextKey struct{}

// Each incoming text command gets one visible reply. Subsequent progress
// updates for that command edit the reply instead of adding more messages.
type botReplyRequest struct {
	messageID int64
	responded bool
}

type botBrowseState struct {
	View, Filter, Search, TaskID, Cursor string
	Previous                             []string
	Page                                 int
}

type botPanelState struct {
	Browse       *botBrowseState
	View         string
	Filter       string
	Search       string
	SearchFiles  bool
	TaskID       string
	FileID       string
	Cursor       string
	Previous     []string
	Next         string
	Page         int
	Rows         []string
	IDs          []string
	Version      string
	Notice       string
	Available    []domain.DownloadFile
	DeliveryTask string
	Sent         []string
	Delivering   bool
}
type botPanelRuntime struct {
	mu     sync.Mutex
	loaded bool
	record domain.TelegramPanel
	state  botPanelState
}
type telegramAPIError struct {
	Code        int
	Description string
}

func (e *telegramAPIError) Error() string {
	return fmt.Sprintf("Telegram %d: %s", e.Code, e.Description)
}

func (b *TelegramBotController) panel(chatID int64) *botPanelRuntime {
	v, _ := b.panels.LoadOrStore(chatID, &botPanelRuntime{})
	return v.(*botPanelRuntime)
}

// Call with the chat mutex held. Persisted deliveries are never resumed automatically.
func (b *TelegramBotController) loadPanel(p *botPanelRuntime, chatID int64) error {
	if p.loaded {
		return nil
	}
	p.record.ChatID = chatID
	if store, ok := b.queueMgr.repo.(domain.TelegramPanelRepository); ok {
		rec, err := store.LoadTelegramPanel(chatID)
		if err != nil {
			return err
		}
		if rec != nil {
			p.record = *rec
			if err := json.Unmarshal([]byte(rec.State), &p.state); err != nil {
				return fmt.Errorf("load bot panel: %w", err)
			}
		}
	}
	if p.state.Delivering {
		p.state.Delivering = false
		p.state.Notice = "Delivery was interrupted. Check the files already received before sending the remaining files."
		p.state.Version = uuid.NewString()[:8]
	}
	p.loaded = true
	return nil
}
func (b *TelegramBotController) savePanel(p *botPanelRuntime) error {
	data, err := json.Marshal(p.state)
	if err != nil {
		return err
	}
	p.record.State = string(data)
	p.record.UpdatedAt = time.Now()
	if store, ok := b.queueMgr.repo.(domain.TelegramPanelRepository); ok {
		return store.SaveTelegramPanel(&p.record)
	}
	return nil
}
func (b *TelegramBotController) showPanel(ctx context.Context, chatID int64, state botPanelState) error {
	if !b.allowedChats[chatID] {
		return nil
	}
	p := b.panel(chatID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := b.loadPanel(p, chatID); err != nil {
		return err
	}
	state.Version = p.state.Version
	state.Delivering = p.state.Delivering
	state.DeliveryTask = p.state.DeliveryTask
	state.Sent = p.state.Sent
	if len([]rune(state.Search)) > 200 {
		state.Search = truncateText(state.Search, 200)
	}
	p.state = state
	return b.publishPanel(ctx, p, true)
}
func (b *TelegramBotController) refreshPanel(ctx context.Context, chatID int64) error {
	p := b.panel(chatID)
	if !p.mu.TryLock() {
		return nil
	}
	defer p.mu.Unlock()
	if err := b.loadPanel(p, chatID); err != nil {
		return err
	}
	if p.record.MessageID == 0 || p.state.Delivering {
		return nil
	}
	// History does not need background refresh, and a lost panel must not create notifications.
	if p.state.View != "task" && p.state.View != "batch" && !(p.state.View == "tasks" && p.state.Filter == "active") {
		return nil
	}
	return b.publishPanel(ctx, p, false)
}
func (b *TelegramBotController) panelRequest(ctx context.Context, method string, payload map[string]interface{}) (int64, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, b.apiURL(method), bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Telegram request could not be completed")
	}
	defer resp.Body.Close()
	var result struct {
		OK          bool            `json:"ok"`
		Code        int             `json:"error_code"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return 0, fmt.Errorf("Telegram returned an unreadable response")
	}
	if !result.OK || resp.StatusCode >= 400 {
		return 0, &telegramAPIError{result.Code, result.Description}
	}
	var message struct {
		ID int64 `json:"message_id"`
	}
	_ = json.Unmarshal(result.Result, &message)
	return message.ID, nil
}
func (b *TelegramBotController) publishPanel(ctx context.Context, p *botPanelRuntime, allowCreate bool) error {
	reply, _ := ctx.Value(botReplyContextKey{}).(*botReplyRequest)
	newReply := allowCreate && reply != nil && !reply.responded
	if p.state.Version == "" {
		p.state.Version = uuid.NewString()[:8]
	}
	text, markup, err := b.renderPanel(&p.state)
	if err != nil {
		return err
	}
	encoded, _ := json.Marshal(markup)
	normalized := strings.ReplaceAll(string(encoded), p.state.Version, "VERSION")
	signature := fmt.Sprintf("%x", sha256.Sum256([]byte(text+normalized+strings.Join(p.state.Rows, "|")+p.state.TaskID+p.state.FileID)))
	if !newReply && signature == p.record.Fingerprint && p.record.MessageID != 0 {
		return b.savePanel(p)
	}
	oldVersion := p.state.Version
	p.state.Version = uuid.NewString()[:8]
	for i := range markup.InlineKeyboard {
		for j := range markup.InlineKeyboard[i] {
			button := &markup.InlineKeyboard[i][j]
			button.CallbackData = strings.ReplaceAll(button.CallbackData, "ui:"+oldVersion+":", "ui:"+p.state.Version+":")
		}
	}
	payload := map[string]interface{}{"chat_id": p.record.ChatID, "text": text, "parse_mode": "HTML", "reply_markup": markup, "link_preview_options": map[string]bool{"is_disabled": true}}
	method := "sendMessage"
	if p.record.MessageID != 0 && !newReply {
		method = "editMessageText"
		payload["message_id"] = p.record.MessageID
	}
	if newReply && reply.messageID != 0 {
		payload["reply_parameters"] = map[string]interface{}{"message_id": reply.messageID, "allow_sending_without_reply": true}
	}
	id, err := b.panelRequest(ctx, method, payload)
	var apiErr *telegramAPIError
	if errors.As(err, &apiErr) && strings.Contains(strings.ToLower(apiErr.Description), "message is not modified") {
		err = nil
	}
	if err != nil && method == "editMessageText" && errors.As(err, &apiErr) && apiErr.Code == 400 && (strings.Contains(apiErr.Description, "message to edit not found") || strings.Contains(apiErr.Description, "message can't be edited")) {
		if !allowCreate {
			return err
		}
		delete(payload, "message_id")
		id, err = b.panelRequest(ctx, "sendMessage", payload)
		method = "sendMessage"
	}
	if err != nil {
		p.state.Version = uuid.NewString()[:8]
		p.record.Fingerprint = ""
		_ = b.savePanel(p)
		return err
	}
	if method == "sendMessage" {
		if id == 0 {
			return fmt.Errorf("Telegram did not return a control message ID")
		}
		p.record.MessageID = id
		if newReply {
			reply.responded = true
		}
	}
	p.record.Fingerprint = signature
	return b.savePanel(p)
}
