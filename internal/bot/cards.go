package bot

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

const pickerPageSize = 6

func htmlEscape(text string) string {
	return html.EscapeString(text)
}

func escapedLine(text string, maxRunes int) string {
	return html.EscapeString(truncateText(strings.Join(strings.Fields(text), " "), maxRunes))
}

func conciseTaskName(d *domain.Download) string {
	m := parseDownloadMetadata(d.Metadata)
	for _, line := range strings.Split(firstNonEmpty(m.Description, m.Title), "\n") {
		line = strings.TrimSpace(urlPattern.ReplaceAllString(line, ""))
		if line != "" {
			return truncateText(line, 100)
		}
	}
	if acct := accountFromURL(d.URL); acct != "" {
		return "@" + acct
	}
	return platformLabel(d.Platform) + " · " + truncateText(d.ID, 8)
}

func taskButton(label, taskID, op string) telegramInlineKeyboardButton {
	return telegramInlineKeyboardButton{
		Text:         label,
		CallbackData: "t:" + taskID + ":" + op,
	}
}

func (b *Controller) eagleWebLink(d *domain.Download) string {
	if b.config == nil || strings.TrimSpace(b.config.EagleWebURL) == "" {
		return ""
	}
	base := strings.TrimRight(strings.TrimSpace(b.config.EagleWebURL), "/")
	if d != nil && d.Eagle != nil && len(d.Eagle.Items) > 0 && d.Eagle.Items[0].ItemID != "" {
		return base + "/?item=" + url.QueryEscape(d.Eagle.Items[0].ItemID)
	}
	return base
}

func (b *Controller) linkButton(d *domain.Download) *telegramInlineKeyboardButton {
	if d.Status == domain.StatusCompleted {
		if eagleURL := b.eagleWebLink(d); eagleURL != "" {
			return &telegramInlineKeyboardButton{Text: "↗ Eagle Web", URL: eagleURL}
		}
	}
	if strings.HasPrefix(d.URL, "https://") || strings.HasPrefix(d.URL, "http://") {
		return &telegramInlineKeyboardButton{Text: "↗ Post", URL: d.URL}
	}
	return nil
}

func (b *Controller) formatProgressLine(d *domain.Download) string {
	if d.Status != domain.StatusProcessing || b.logReader == nil {
		return ""
	}
	prog, err := b.logReader.GetDownloadProgress(d.ID)
	if err != nil || prog == nil {
		return ""
	}
	return formatDownloadProgress(prog)
}

func formatDownloadProgress(p *logger.ParsedProgress) string {
	var parts []string
	if p.Percent != "" {
		parts = append(parts, p.Percent+"%")
	}
	if p.Downloaded != "" {
		parts = append(parts, p.Downloaded)
	} else if p.Files > 0 {
		parts = append(parts, botCount(p.Files, "file"))
	}
	if p.Speed != "" {
		parts = append(parts, p.Speed)
	}
	if p.ETA != "" {
		parts = append(parts, "ETA "+p.ETA)
	}
	if len(parts) == 0 && p.Message != "" {
		parts = append(parts, truncateText(p.Message, 80))
	}
	return strings.Join(parts, " · ")
}

func eagleStatusBadge(d *domain.Download) string {
	if d.Eagle == nil {
		return ""
	}
	switch d.Eagle.ImportStatus {
	case domain.EagleImportImporting:
		return "Importing to Eagle…"
	case domain.EagleImportImported, domain.EagleImportLinked:
		return "Saved to Eagle"
	case domain.EagleImportPartial:
		return "Partially imported to Eagle"
	case domain.EagleImportFailed:
		if d.Eagle.ImportError != "" {
			return "⚠️ Eagle: " + truncateText(d.Eagle.ImportError, 80)
		}
		return "⚠️ Eagle import failed"
	default:
		return ""
	}
}

func completedFileCount(d *domain.Download) int {
	meta := parseDownloadMetadata(d.Metadata)
	if len(meta.Files) > 0 {
		return len(meta.Files)
	}
	if d.FilePath != "" {
		return 1
	}
	return 0
}

func (b *Controller) renderTaskCard(d *domain.Download, notice string) (string, *telegramInlineKeyboardMarkup) {
	title := conciseTaskName(d)
	var lines []string
	var rows [][]telegramInlineKeyboardButton

	switch d.Status {
	case domain.StatusQueued:
		lines = append(lines,
			fmt.Sprintf("%s <b>Queued</b> · %s", statusEmoji(d.Status), htmlEscape(platformLabel(d.Platform))),
			escapedLine(d.URL, 140),
		)
		row := []telegramInlineKeyboardButton{taskButton("Cancel", d.ID, "c")}
		if btn := b.linkButton(d); btn != nil {
			row = append(row, *btn)
		}
		rows = append(rows, row)

	case domain.StatusProcessing:
		lines = append(lines,
			fmt.Sprintf("%s <b>Downloading</b> · %s", statusEmoji(d.Status), htmlEscape(platformLabel(d.Platform))),
		)
		if prog := b.formatProgressLine(d); prog != "" {
			lines = append(lines, "<code>"+htmlEscape(prog)+"</code>")
		} else {
			lines = append(lines, escapedLine(d.URL, 140))
		}
		row := []telegramInlineKeyboardButton{taskButton("Cancel", d.ID, "c")}
		if btn := b.linkButton(d); btn != nil {
			row = append(row, *btn)
		}
		rows = append(rows, row)

	case domain.StatusCompleted:
		lines = append(lines, fmt.Sprintf("%s <b>%s</b>", statusEmoji(d.Status), escapedLine(title, 140)))
		var metaParts []string
		metaParts = append(metaParts, platformLabel(d.Platform))
		nFiles := completedFileCount(d)
		if nFiles > 0 {
			metaParts = append(metaParts, botCount(nFiles, "file"))
		}
		if badge := eagleStatusBadge(d); badge != "" {
			metaParts = append(metaParts, badge)
		}
		lines = append(lines, htmlEscape(strings.Join(metaParts, " · ")))

		row1 := []telegramInlineKeyboardButton{
			taskButton("▶ Media", d.ID, "m"),
			taskButton("📎 Original", d.ID, "f"),
		}
		if nFiles > 1 {
			rows = append(rows, row1)
			row2 := []telegramInlineKeyboardButton{
				taskButton(fmt.Sprintf("📂 Pick (%d)", nFiles), d.ID, "p"),
			}
			if btn := b.linkButton(d); btn != nil {
				row2 = append(row2, *btn)
			}
			rows = append(rows, row2)
		} else {
			if btn := b.linkButton(d); btn != nil {
				row1 = append(row1, *btn)
			}
			rows = append(rows, row1)
		}

	case domain.StatusFailed:
		lines = append(lines, fmt.Sprintf("%s <b>Failed</b> · %s", statusEmoji(d.Status), htmlEscape(platformLabel(d.Platform))))
		if d.ErrorMessage != "" {
			lines = append(lines, escapedLine(d.ErrorMessage, 240))
		} else {
			lines = append(lines, escapedLine(d.URL, 140))
		}
		row := []telegramInlineKeyboardButton{taskButton("🔄 Retry", d.ID, "r")}
		if btn := b.linkButton(d); btn != nil {
			row = append(row, *btn)
		}
		rows = append(rows, row)

	case domain.StatusCancelled:
		lines = append(lines,
			fmt.Sprintf("%s <b>Cancelled</b> · %s", statusEmoji(d.Status), htmlEscape(platformLabel(d.Platform))),
			escapedLine(title, 140),
		)
		row := []telegramInlineKeyboardButton{taskButton("🔄 Retry", d.ID, "r")}
		if btn := b.linkButton(d); btn != nil {
			row = append(row, *btn)
		}
		rows = append(rows, row)
	}

	if notice != "" {
		lines = append(lines, "\n"+escapedLine(notice, 300))
	}

	var markup *telegramInlineKeyboardMarkup
	if len(rows) > 0 {
		markup = &telegramInlineKeyboardMarkup{InlineKeyboard: rows}
	}
	return strings.Join(lines, "\n"), markup
}

func (b *Controller) renderBatchCard(taskIDs []string, warnings []string) (string, *telegramInlineKeyboardMarkup) {
	lines := []string{fmt.Sprintf("<b>Downloads (%d)</b>", len(taskIDs))}
	var btnRow []telegramInlineKeyboardButton
	var rows [][]telegramInlineKeyboardButton

	for i, id := range taskIDs {
		d, err := b.queueMgr.GetDownload(id)
		if err != nil || d == nil {
			continue
		}
		suffix := statusLabel(d.Status)
		if d.Status == domain.StatusCompleted {
			if badge := eagleStatusBadge(d); badge != "" {
				suffix = badge
			}
		} else if d.Status == domain.StatusFailed && d.ErrorMessage != "" {
			suffix = truncateText(d.ErrorMessage, 45)
		}
		lines = append(lines, fmt.Sprintf("%d. %s <b>%s</b> — %s", i+1, statusEmoji(d.Status), escapedLine(conciseTaskName(d), 55), htmlEscape(suffix)))
		btnRow = append(btnRow, taskButton(fmt.Sprintf("%d", i+1), d.ID, "o"))
		if len(btnRow) == 5 {
			rows = append(rows, btnRow)
			btnRow = nil
		}
	}
	if len(btnRow) > 0 {
		rows = append(rows, btnRow)
	}
	if len(warnings) > 0 {
		lines = append(lines, "\n"+escapedLine(strings.Join(warnings, "\n"), 300))
	}
	var markup *telegramInlineKeyboardMarkup
	if len(rows) > 0 {
		markup = &telegramInlineKeyboardMarkup{InlineKeyboard: rows}
	}
	return strings.Join(lines, "\n"), markup
}

func (b *Controller) renderPickerCard(d *domain.Download, files []domain.DownloadFile, page int) (string, *telegramInlineKeyboardMarkup) {
	if page < 0 {
		page = 0
	}
	totalPages := (len(files) + pickerPageSize - 1) / pickerPageSize
	if totalPages == 0 {
		totalPages = 1
	}
	if page >= totalPages {
		page = totalPages - 1
	}
	start := page * pickerPageSize
	end := min(start+pickerPageSize, len(files))

	lines := []string{
		fmt.Sprintf("📂 <b>Pick files</b> · %s (%d total)", escapedLine(conciseTaskName(d), 60), len(files)),
	}
	var rows [][]telegramInlineKeyboardButton
	for i := start; i < end; i++ {
		f := files[i]
		name := filepath.Base(f.Name)
		lines = append(lines, fmt.Sprintf("%d. <code>%s</code> · %s", i+1, escapedLine(name, 48), formatBytes(f.Size)))
		rows = append(rows, []telegramInlineKeyboardButton{
			taskButton(fmt.Sprintf("▶ %d", i+1), d.ID, fmt.Sprintf("pm:%d", i)),
			taskButton(fmt.Sprintf("📎 %d", i+1), d.ID, fmt.Sprintf("pf:%d", i)),
		})
	}

	var nav []telegramInlineKeyboardButton
	if page > 0 {
		nav = append(nav, taskButton("◀ Prev", d.ID, fmt.Sprintf("p:%d", page-1)))
	}
	if page+1 < totalPages {
		nav = append(nav, taskButton("Next ▶", d.ID, fmt.Sprintf("p:%d", page+1)))
	}
	nav = append(nav, taskButton("← Card", d.ID, "b"))
	rows = append(rows, nav)

	return strings.Join(lines, "\n"), &telegramInlineKeyboardMarkup{InlineKeyboard: rows}
}

func cardFingerprint(text string, markup *telegramInlineKeyboardMarkup) string {
	encoded, _ := json.Marshal(markup)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text+"\x00"+string(encoded))))
}

func (b *Controller) sendTaskCard(ctx context.Context, chatID, replyToID int64, d *domain.Download, silent bool) (int64, error) {
	text, markup := b.renderTaskCard(d, "")
	msgID, err := b.sendFormattedMessage(ctx, chatID, replyToID, text, markup, silent)
	if err != nil {
		return 0, err
	}
	if b.store != nil && msgID != 0 {
		_ = b.store.SaveTaskMessage(&domain.TelegramTaskMessage{
			TaskID:      d.ID,
			ChatID:      chatID,
			MessageID:   msgID,
			Fingerprint: cardFingerprint(text, markup),
			UpdatedAt:   time.Now(),
		})
	}
	return msgID, nil
}

func (b *Controller) sendBatchCard(ctx context.Context, chatID, replyToID int64, tasks []*domain.Download, warnings []string) error {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	text, markup := b.renderBatchCard(ids, warnings)
	msgID, err := b.sendFormattedMessage(ctx, chatID, replyToID, text, markup, false)
	if err != nil {
		return err
	}
	if b.store != nil && msgID != 0 {
		fp := cardFingerprint(text, markup)
		batchCSV := strings.Join(ids, ",")
		now := time.Now()
		for _, id := range ids {
			_ = b.store.SaveTaskMessage(&domain.TelegramTaskMessage{
				TaskID:       id,
				ChatID:       chatID,
				MessageID:    msgID,
				BatchTaskIDs: batchCSV,
				Fingerprint:  fp,
				UpdatedAt:    now,
			})
		}
	}
	return nil
}

func (b *Controller) editTrackedCard(ctx context.Context, rec domain.TelegramTaskMessage, d *domain.Download) error {
	mu := b.cardMutex(rec.ChatID, rec.MessageID)
	mu.Lock()
	defer mu.Unlock()

	var text string
	var markup *telegramInlineKeyboardMarkup
	if rec.BatchTaskIDs != "" {
		text, markup = b.renderBatchCard(strings.Split(rec.BatchTaskIDs, ","), nil)
	} else {
		text, markup = b.renderTaskCard(d, "")
	}

	fp := cardFingerprint(text, markup)
	if fp == rec.Fingerprint {
		return nil
	}
	if err := b.editFormattedMessage(ctx, rec.ChatID, rec.MessageID, text, markup); err != nil {
		return err
	}
	if b.store != nil {
		rec.Fingerprint = fp
		rec.UpdatedAt = time.Now()
		_ = b.store.SaveTaskMessage(&rec)
	}
	return nil
}

func (b *Controller) sendFormattedMessage(ctx context.Context, chatID, replyToID int64, text string, markup *telegramInlineKeyboardMarkup, silent bool) (int64, error) {
	payload := map[string]interface{}{
		"chat_id":              chatID,
		"text":                 text,
		"parse_mode":           "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if markup != nil && len(markup.InlineKeyboard) > 0 {
		payload["reply_markup"] = markup
	}
	if replyToID != 0 {
		payload["reply_parameters"] = map[string]interface{}{
			"message_id":                  replyToID,
			"allow_sending_without_reply": true,
		}
	}
	if silent {
		payload["disable_notification"] = true
	}
	return b.callMessageAPI(ctx, "sendMessage", payload)
}

func (b *Controller) editFormattedMessage(ctx context.Context, chatID, messageID int64, text string, markup *telegramInlineKeyboardMarkup) error {
	payload := map[string]interface{}{
		"chat_id":              chatID,
		"message_id":           messageID,
		"text":                 text,
		"parse_mode":           "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if markup != nil && len(markup.InlineKeyboard) > 0 {
		payload["reply_markup"] = markup
	}
	_, err := b.callMessageAPI(ctx, "editMessageText", payload)
	var apiErr *telegramAPIError
	if errors.As(err, &apiErr) && strings.Contains(strings.ToLower(apiErr.Description), "message is not modified") {
		return nil
	}
	return err
}

func (b *Controller) sendSimpleText(ctx context.Context, chatID, replyToID int64, htmlText string) error {
	_, err := b.sendFormattedMessage(ctx, chatID, replyToID, htmlText, nil, false)
	return err
}

func (b *Controller) sendHelp(ctx context.Context, chatID, replyToID int64) error {
	text := strings.Join([]string{
		"<b>X-Extract Bot</b>",
		"• Paste or forward any link to download it — each link gets its own live status card.",
		"• Tap <b>▶ Media</b> for playable photos/videos, <b>📎 Original</b> for raw files, or <b>📂 Pick</b> to choose specific files.",
		"• Commands: <code>/queue</code> · <code>/recent</code> · <code>/find keyword</code>",
	}, "\n")
	return b.sendSimpleText(ctx, chatID, replyToID, text)
}

func (b *Controller) sendQueueSnapshot(ctx context.Context, chatID, replyToID int64) error {
	processing, _ := b.queueMgr.ListDownloads(domain.DownloadFilter{Status: domain.StatusProcessing})
	queued, _ := b.queueMgr.ListDownloads(domain.DownloadFilter{Status: domain.StatusQueued})
	failed, _ := b.queueMgr.ListDownloads(domain.DownloadFilter{Status: domain.StatusFailed})

	var items []*domain.Download
	items = append(items, processing...)
	items = append(items, queued...)
	if len(failed) > 5 {
		failed = failed[:5]
	}
	items = append(items, failed...)

	if len(items) == 0 {
		return b.sendSimpleText(ctx, chatID, replyToID, "✅ Queue is empty — no active or failed downloads.")
	}
	if len(items) > 10 {
		items = items[:10]
	}

	lines := []string{fmt.Sprintf("<b>Queue</b> · %d active, %d queued, %d failed", len(processing), len(queued), len(failed))}
	var rows [][]telegramInlineKeyboardButton
	for i, d := range items {
		line := fmt.Sprintf("%d. %s <b>%s</b> (%s)", i+1, statusEmoji(d.Status), escapedLine(conciseTaskName(d), 55), htmlEscape(platformLabel(d.Platform)))
		if d.Status == domain.StatusProcessing {
			if prog := b.formatProgressLine(d); prog != "" {
				line += " · <code>" + htmlEscape(prog) + "</code>"
			}
		} else if d.Status == domain.StatusFailed && d.ErrorMessage != "" {
			line += " — " + escapedLine(d.ErrorMessage, 50)
		}
		lines = append(lines, line)

		var row []telegramInlineKeyboardButton
		row = append(row, taskButton(fmt.Sprintf("%d · Open", i+1), d.ID, "o"))
		if d.Status == domain.StatusQueued || d.Status == domain.StatusProcessing {
			row = append(row, taskButton("Cancel", d.ID, "c"))
		} else if d.Status == domain.StatusFailed {
			row = append(row, taskButton("🔄 Retry", d.ID, "r"))
		}
		rows = append(rows, row)
	}

	_, err := b.sendFormattedMessage(ctx, chatID, replyToID, strings.Join(lines, "\n"), &telegramInlineKeyboardMarkup{InlineKeyboard: rows}, false)
	return err
}

func (b *Controller) sendRecentList(ctx context.Context, chatID, replyToID int64) error {
	if b.store == nil {
		return b.sendSimpleText(ctx, chatID, replyToID, "History is unavailable right now.")
	}
	page, err := b.store.QueryTasks(domain.CatalogQuery{Limit: 5})
	if err != nil {
		return err
	}
	return b.sendCatalogTaskList(ctx, chatID, replyToID, "Recent downloads", page.Items)
}

func (b *Controller) sendSearchList(ctx context.Context, chatID, replyToID int64, query string) error {
	if b.store == nil {
		return b.sendSimpleText(ctx, chatID, replyToID, "Search is unavailable right now.")
	}
	page, err := b.store.QueryTasks(domain.CatalogQuery{Search: query, Limit: 5})
	if err != nil {
		return err
	}
	title := fmt.Sprintf("Matches for \"%s\"", truncateText(query, 40))
	return b.sendCatalogTaskList(ctx, chatID, replyToID, title, page.Items)
}

func (b *Controller) sendCatalogTaskList(ctx context.Context, chatID, replyToID int64, heading string, items []domain.CatalogTask) error {
	if len(items) == 0 {
		return b.sendSimpleText(ctx, chatID, replyToID, htmlEscape(heading)+"\nNo matching downloads found.")
	}
	lines := []string{"<b>" + htmlEscape(heading) + "</b>"}
	var btnRow []telegramInlineKeyboardButton
	for i, item := range items {
		meta := platformLabel(item.Platform)
		if item.FileCount > 0 {
			meta += " · " + botCount(int(item.FileCount), "file")
		}
		if item.Destination == "eagle" {
			meta += " · Eagle"
		}
		lines = append(lines, fmt.Sprintf("%d. %s <b>%s</b>\n    %s", i+1, statusEmoji(item.Status), escapedLine(item.Title, 65), htmlEscape(meta)))
		btnRow = append(btnRow, taskButton(fmt.Sprintf("%d", i+1), item.ID, "o"))
	}
	markup := &telegramInlineKeyboardMarkup{InlineKeyboard: [][]telegramInlineKeyboardButton{btnRow}}
	_, err := b.sendFormattedMessage(ctx, chatID, replyToID, strings.Join(lines, "\n"), markup, false)
	return err
}

func botCount(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
