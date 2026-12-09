package bot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func (b *Controller) handleCallbackQuery(ctx context.Context, c telegramCallbackQuery) error {
	if c.Message == nil {
		return b.answerCallbackQuery(ctx, c.ID, "This message is no longer available.", false)
	}
	chatID := c.Message.Chat.ID
	if !b.allowedChats[chatID] {
		return b.answerCallbackQuery(ctx, c.ID, "This chat is not authorized.", true)
	}

	parts := strings.Split(c.Data, ":")
	if len(parts) < 3 || parts[0] != "t" {
		return b.answerCallbackQuery(ctx, c.ID, "Old button. Use /recent or /find to open the task.", false)
	}

	taskID := parts[1]
	op := parts[2]
	msgID := c.Message.MessageID

	switch op {
	case "o": // Open a dedicated task card
		d, err := b.queueMgr.GetDownload(taskID)
		if err != nil || d == nil {
			return b.answerCallbackQuery(ctx, c.ID, "Task not found.", false)
		}
		_ = b.answerCallbackQuery(ctx, c.ID, "", false)
		_, err = b.sendTaskCard(ctx, chatID, msgID, d, false)
		return err

	case "c", "r": // Cancel or Retry
		actionName := "cancel"
		successToast := "Cancelled"
		if op == "r" {
			actionName = "retry"
			successToast = "Queued for retry"
		}
		err := b.applyTaskAction(ctx, taskID, actionName)
		if err != nil {
			return b.answerCallbackQuery(ctx, c.ID, truncateText(err.Error(), 180), true)
		}
		_ = b.answerCallbackQuery(ctx, c.ID, successToast, false)
		if d, getErr := b.queueMgr.GetDownload(taskID); getErr == nil && d != nil {
			// Refresh the clicked card immediately (if it is a task card) and any tracked copies.
			b.refreshSingleCard(ctx, chatID, msgID, d)
			b.handleTaskChanged(ctx, taskID)
		}
		return nil

	case "m": // Send playable media
		_ = b.answerCallbackQuery(ctx, c.ID, "Sending media…", false)
		return b.sendTaskMedia(ctx, chatID, msgID, taskID, sendModeMedia, -1)

	case "f": // Send original files
		_ = b.answerCallbackQuery(ctx, c.ID, "Sending original files…", false)
		return b.sendTaskMedia(ctx, chatID, msgID, taskID, sendModeOriginal, -1)

	case "p": // Show file picker (optional page arg)
		page := 0
		if len(parts) >= 4 {
			page, _ = strconv.Atoi(parts[3])
		}
		d, files, err := b.completedFiles(ctx, taskID)
		if err != nil {
			return b.answerCallbackQuery(ctx, c.ID, truncateText(botFileLookupNotice(err), 180), true)
		}
		_ = b.answerCallbackQuery(ctx, c.ID, "", false)
		text, markup := b.renderPickerCard(d, files, page)
		mu := b.cardMutex(chatID, msgID)
		mu.Lock()
		defer mu.Unlock()
		return b.editFormattedMessage(ctx, chatID, msgID, text, markup)

	case "pm", "pf": // Send one picked file by index (media or original)
		if len(parts) < 4 {
			return b.answerCallbackQuery(ctx, c.ID, "Invalid file selection.", false)
		}
		idx, err := strconv.Atoi(parts[3])
		if err != nil || idx < 0 {
			return b.answerCallbackQuery(ctx, c.ID, "Invalid file selection.", false)
		}
		mode := sendModeMedia
		toast := fmt.Sprintf("Sending file #%d…", idx+1)
		if op == "pf" {
			mode = sendModeOriginal
			toast = fmt.Sprintf("Sending original #%d…", idx+1)
		}
		_ = b.answerCallbackQuery(ctx, c.ID, toast, false)
		return b.sendTaskMedia(ctx, chatID, msgID, taskID, mode, idx)

	case "b": // Back from file picker to task card
		d, err := b.queueMgr.GetDownload(taskID)
		if err != nil || d == nil {
			return b.answerCallbackQuery(ctx, c.ID, "Task not found.", false)
		}
		_ = b.answerCallbackQuery(ctx, c.ID, "", false)
		b.refreshSingleCard(ctx, chatID, msgID, d)
		return nil

	default:
		return b.answerCallbackQuery(ctx, c.ID, "Unsupported action.", false)
	}
}

func (b *Controller) applyTaskAction(ctx context.Context, taskID, action string) error {
	if b.downloadMgr == nil {
		return fmt.Errorf("task actions are unavailable right now")
	}
	if action == "cancel" {
		return b.downloadMgr.CancelDownload(taskID)
	}
	return b.downloadMgr.RetryDownload(ctx, taskID)
}

func (b *Controller) runTaskActionCommand(ctx context.Context, chatID, replyToID int64, taskID, action string) error {
	if err := b.applyTaskAction(ctx, taskID, action); err != nil {
		return b.sendSimpleText(ctx, chatID, replyToID, "Could not update task: "+htmlEscape(err.Error()))
	}
	d, err := b.queueMgr.GetDownload(taskID)
	if err != nil || d == nil {
		return b.sendSimpleText(ctx, chatID, replyToID, "Updated task <code>"+htmlEscape(taskID)+"</code>.")
	}
	_, err = b.sendTaskCard(ctx, chatID, replyToID, d, false)
	return err
}

func (b *Controller) refreshSingleCard(ctx context.Context, chatID, msgID int64, d *domain.Download) {
	mu := b.cardMutex(chatID, msgID)
	mu.Lock()
	defer mu.Unlock()

	text, markup := b.renderTaskCard(d, "")
	if err := b.editFormattedMessage(ctx, chatID, msgID, text, markup); err != nil {
		return
	}
	if b.store != nil {
		_ = b.store.SaveTaskMessage(&domain.TelegramTaskMessage{
			TaskID:      d.ID,
			ChatID:      chatID,
			MessageID:   msgID,
			Fingerprint: cardFingerprint(text, markup),
			UpdatedAt:   time.Now(),
		})
	}
}
