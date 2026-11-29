package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func (b *TelegramBotController) handleNaturalInput(ctx context.Context, chatID int64, text string) error {
	lower := strings.ToLower(strings.TrimSpace(text))
	switch lower {
	case "", "help", "hi", "hello":
		return b.showPanel(ctx, chatID, botPanelState{View: "help"})
	case "tasks", "my tasks", "downloads", "my downloads", "show my downloads", "status":
		return b.sendQueueStatus(ctx, chatID)
	case "active", "active downloads", "what's downloading", "what is downloading":
		return b.showPanel(ctx, chatID, botPanelState{View: "tasks", Filter: "active"})
	case "files", "my files", "file history":
		return b.showPanel(ctx, chatID, botPanelState{View: "files"})
	}
	view := "tasks"
	p := b.panel(chatID)
	p.mu.Lock()
	if err := b.loadPanel(p, chatID); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.state.SearchFiles {
		view = "files"
	}
	p.mu.Unlock()
	for _, prefix := range []string{"find files ", "search files ", "find file "} {
		if strings.HasPrefix(lower, prefix) {
			view = "files"
			text = strings.TrimSpace(text[len(prefix):])
			lower = strings.ToLower(text)
			break
		}
	}
	for _, prefix := range []string{"find ", "search "} {
		if strings.HasPrefix(lower, prefix) {
			text = strings.TrimSpace(text[len(prefix):])
			break
		}
	}
	return b.showPanel(ctx, chatID, botPanelState{View: view, Search: text})
}
func (b *TelegramBotController) handlePanelCallback(ctx context.Context, c telegramCallbackQuery) error {
	if c.Message == nil {
		return b.answerCallbackQuery(ctx, c.ID, "This message is no longer available.", false)
	}
	chatID := c.Message.Chat.ID
	if !b.allowedChats[chatID] {
		return b.answerCallbackQuery(ctx, c.ID, "This chat is not authorized.", true)
	}
	parts := strings.Split(c.Data, ":")
	// Old task buttons remain useful; old positional send buttons never send a different file.
	if len(parts) < 3 || parts[0] != "ui" {
		if err := b.answerCallbackQuery(ctx, c.ID, "", false); err != nil {
			return err
		}
		if len(parts) == 2 && parts[0] == "task" {
			return b.sendDownloadStatus(ctx, chatID, parts[1])
		}
		if len(parts) == 3 && parts[0] == "send" {
			return b.showPanel(ctx, chatID, botPanelState{View: "task", TaskID: parts[1], Notice: "Open Check available files to use the updated send controls."})
		}
		return b.sendQueueStatus(ctx, chatID)
	}
	p := b.panel(chatID)
	p.mu.Lock()
	if err := b.loadPanel(p, chatID); err != nil {
		p.mu.Unlock()
		return err
	}
	if c.Message.MessageID != p.record.MessageID || parts[1] != p.state.Version {
		p.mu.Unlock()
		return b.answerCallbackQuery(ctx, c.ID, "That view has changed. Use the latest buttons or /tasks.", false)
	}
	action := parts[2]
	if p.state.Delivering && (action == "send" || action == "again" || action == "available") {
		p.mu.Unlock()
		return b.answerCallbackQuery(ctx, c.ID, "Files are already being sent.", false)
	}
	if err := b.answerCallbackQuery(ctx, c.ID, "", false); err != nil {
		p.mu.Unlock()
		return err
	}
	s := &p.state
	s.Notice = ""
	resetPage := func() { s.Cursor = ""; s.Previous = nil; s.Page = 0; s.Next = "" }
	switch action {
	case "tasks", "active", "attention", "archived", "files":
		s.View = "tasks"
		s.Filter = ""
		s.Search = ""
		s.SearchFiles = false
		s.TaskID = ""
		s.FileID = ""
		resetPage()
		if action == "files" {
			s.View = "files"
		} else if action != "tasks" {
			s.Filter = action
		}
	case "open", "record":
		if len(parts) != 4 {
			p.mu.Unlock()
			return nil
		}
		i, err := strconv.Atoi(parts[3])
		if err != nil || i < 0 || i >= len(s.Rows) {
			p.mu.Unlock()
			return nil
		}
		id := s.Rows[i]
		if s.View == "tasks" || s.View == "files" {
			s.Browse = &botBrowseState{View: s.View, Filter: s.Filter, Search: s.Search, TaskID: s.TaskID, Cursor: s.Cursor, Previous: append([]string(nil), s.Previous...), Page: s.Page}
		}
		resetPage()
		if action == "open" {
			s.View = "task"
			s.TaskID = id
		} else {
			s.View = "record"
			s.FileID = id
		}
	case "back":
		if s.Browse != nil {
			v := s.Browse
			s.View = v.View
			s.Filter = v.Filter
			s.Search = v.Search
			s.TaskID = v.TaskID
			s.Cursor = v.Cursor
			s.Previous = v.Previous
			s.Page = v.Page
			s.Browse = nil
		}
	case "detail":
		s.View = "task"
		resetPage()
	case "records":
		s.View = "files"
		s.Search = ""
		resetPage()
	case "next":
		if s.Next == "" {
			p.mu.Unlock()
			return nil
		}
		if s.View == "available" {
			s.Page++
		} else {
			s.Previous = append(s.Previous, s.Cursor)
			if len(s.Previous) > 100 {
				s.Previous = s.Previous[1:]
			}
			s.Cursor = s.Next
			s.Page++
		}
	case "prev":
		if s.View == "available" {
			if s.Page > 0 {
				s.Page--
			}
		} else if len(s.Previous) > 0 {
			s.Cursor = s.Previous[len(s.Previous)-1]
			s.Previous = s.Previous[:len(s.Previous)-1]
			s.Page--
		}
	case "first":
		resetPage()
	case "search":
		s.SearchFiles = s.View == "files"
		s.View = "help"
		s.Notice = "Type what you want to find. Use /tasks or /files to browse again."
	case "available":
		id, version := s.TaskID, s.Version
		p.mu.Unlock()
		return b.checkAvailable(ctx, chatID, id, version)
	case "send", "again":
		id, version := s.TaskID, s.Version
		var keys []string
		if action == "again" {
			s.Sent = nil
		} else {
			if len(parts) != 4 {
				p.mu.Unlock()
				return nil
			}
			if parts[3] != "all" {
				i, err := strconv.Atoi(parts[3])
				if err != nil || i < 0 || i >= len(s.Available) {
					p.mu.Unlock()
					return nil
				}
				keys = []string{botFileKey(s.Available[i])}
			}
		}
		p.mu.Unlock()
		return b.deliverFiles(ctx, chatID, id, keys, version)
	case "cancel", "retry":
		id := s.TaskID
		p.mu.Unlock()
		return b.changeTask(ctx, chatID, id, action)
	case "refresh":
	default:
		p.mu.Unlock()
		return nil
	}
	err := b.publishPanel(ctx, p, true)
	p.mu.Unlock()
	return err
}
func (b *TelegramBotController) changeTask(ctx context.Context, chatID int64, id, action string) error {
	notice := ""
	var err error
	if b.downloadMgr == nil {
		notice = "Task actions are unavailable right now."
	} else if action == "cancel" {
		err = b.downloadMgr.CancelDownload(id)
	} else {
		err = b.downloadMgr.RetryDownload(ctx, id)
	}
	if err != nil {
		notice = "Could not change this task: " + truncateText(err.Error(), 200)
	}
	return b.showPanel(ctx, chatID, botPanelState{View: "task", TaskID: id, Notice: notice})
}
func (b *TelegramBotController) checkAvailable(ctx context.Context, chatID int64, id, version string) error {
	p := b.panel(chatID)
	p.mu.Lock()
	if err := b.loadPanel(p, chatID); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.state.Version != version || p.state.Delivering {
		p.mu.Unlock()
		return nil
	}
	p.state.View = "available"
	p.state.Available = nil
	p.state.Page = 0
	p.state.Notice = "Looking for files locally and in Eagle…"
	if err := b.publishPanel(ctx, p, true); err != nil {
		p.mu.Unlock()
		return err
	}
	version = p.state.Version
	p.mu.Unlock()
	_, files, lookupErr := b.completedFiles(ctx, id)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.Version != version || p.state.TaskID != id {
		return nil
	}
	p.state.Available = files
	p.state.Notice = "Availability checked. Choose the files you want to receive."
	if lookupErr != nil || len(files) == 0 {
		p.state.Notice = botFileLookupNotice(lookupErr)
	}
	return b.publishPanel(ctx, p, true)
}
func botFileKey(f domain.DownloadFile) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", f.Path, f.Size, f.ModifiedAt.Format(time.RFC3339Nano)))))
}
func containsKey(keys []string, key string) bool {
	for _, k := range keys {
		if k == key {
			return true
		}
	}
	return false
}
func (b *TelegramBotController) deliverFiles(ctx context.Context, chatID int64, id string, ids []string, version string) error {
	if !b.allowedChats[chatID] {
		return nil
	}
	p := b.panel(chatID)
	p.mu.Lock()
	if err := b.loadPanel(p, chatID); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.state.Delivering || (version != "" && p.state.Version != version) {
		p.mu.Unlock()
		return nil
	}
	snapshots := append([]domain.DownloadFile(nil), p.state.Available...)
	if p.state.DeliveryTask != id {
		p.state.Sent = nil
	}
	p.state.DeliveryTask = id
	p.state.Delivering = true
	if version == "" {
		p.state.View = "available"
		p.state.TaskID = id
		p.state.Available = nil
		p.state.Page = 0
	}
	p.state.Notice = "Preparing your files…"
	if err := b.savePanel(p); err != nil {
		p.state.Delivering = false
		p.mu.Unlock()
		return err
	}
	if err := b.publishPanel(ctx, p, true); err != nil {
		p.state.Delivering = false
		_ = b.savePanel(p)
		p.mu.Unlock()
		return err
	}
	p.mu.Unlock()
	// The task-scoped manifest enforces allowed roots and source matching.
	_, current, lookupErr := b.completedFiles(ctx, id)
	selected := current
	if version != "" {
		selected = nil
		for _, snapshot := range snapshots {
			key := botFileKey(snapshot)
			if len(ids) > 0 && !containsKey(ids, key) {
				continue
			}
			for _, f := range current {
				if botFileKey(f) == key {
					selected = append(selected, f)
					break
				}
			}
		}
	} else {
		selected = selectDownloadFiles(current, ids)
	}
	sent, large, already := 0, 0, 0
	var deliveryErr error
	receiptFailed := false
	if lookupErr == nil {
		for _, f := range selected {
			key := botFileKey(f)
			p.mu.Lock()
			done := containsKey(p.state.Sent, key)
			p.mu.Unlock()
			if done {
				already++
				continue
			}
			if b.config.SendMaxFileSize > 0 && f.Size > b.config.SendMaxFileSize {
				large++
				continue
			}
			if err := b.sendDocument(ctx, chatID, f); err != nil {
				deliveryErr = err
				b.logger.Warn("Telegram file delivery failed", slog.String("task_id", id), slog.String("file_name", f.Name), slog.Any("error", err))
				break
			}
			sent++
			p.mu.Lock()
			p.state.Sent = append(p.state.Sent, key)
			saveErr := b.savePanel(p)
			p.mu.Unlock()
			if saveErr != nil {
				receiptFailed = true
				break
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Delivering = false
	if p.state.TaskID == id && p.state.View == "available" {
		p.state.Available = current
	}
	switch {
	case lookupErr != nil:
		p.state.Notice = botFileLookupNotice(lookupErr)
	case receiptFailed:
		p.state.Notice = fmt.Sprintf("Sent %d files, then stopped because delivery tracking could not be saved. Check received files before trying again.", sent)
	case deliveryErr != nil:
		p.state.Notice = botDeliveryNotice(sent, deliveryErr)
	case len(selected) == 0:
		p.state.Notice = "No matching files are currently available. Check available files again."
	default:
		p.state.Notice = fmt.Sprintf("Sent %s.", botCount(sent, "file"))
		if already > 0 {
			p.state.Notice += fmt.Sprintf(" %d already sent.", already)
		}
		if large > 0 {
			p.state.Notice += fmt.Sprintf(" %d too large to send (limit %s).", large, formatBytes(b.config.SendMaxFileSize))
		}
		if version != "" && len(ids) == 0 && len(selected) < len(snapshots) {
			p.state.Notice += " Some files changed or are no longer available; they were not sent."
		}
	}
	if err := b.savePanel(p); err != nil {
		return err
	}
	return b.publishPanel(ctx, p, true)
}
