package app

import (
	"fmt"
	"html"
	"strings"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func uiButton(s *botPanelState, label, action string) telegramInlineKeyboardButton {
	return telegramInlineKeyboardButton{Text: label, CallbackData: "ui:" + s.Version + ":" + action}
}
func escaped(text string, n int) string {
	return html.EscapeString(truncateText(strings.Join(strings.Fields(text), " "), n))
}
func conciseTaskName(d *domain.Download) string {
	m := parseDownloadMetadata(d.Metadata)
	for _, line := range strings.Split(firstNonEmpty(m.Description, m.Title), "\n") {
		line = strings.TrimSpace(urlPattern.ReplaceAllString(line, ""))
		if line != "" {
			return truncateText(line, 100)
		}
	}
	return firstNonEmpty(accountFromURL(d.URL), platformLabel(d.Platform)) + " · " + truncateText(d.ID, 12)
}
func (b *TelegramBotController) renderPanel(s *botPanelState) (string, *telegramInlineKeyboardMarkup, error) {
	var lines []string
	rows := [][]telegramInlineKeyboardButton{}
	s.Rows = nil
	s.Next = ""
	catalog := b.queueMgr.Catalog()
	switch s.View {
	case "tasks", "files":
		if catalog == nil {
			lines = append(lines, "History is unavailable. Please try again later.")
			break
		}
		q := domain.CatalogQuery{Search: s.Search, View: s.Filter, Cursor: s.Cursor, TaskID: s.TaskID, Limit: botPageSize}
		var total int64
		if s.View == "tasks" {
			page, err := catalog.QueryTasks(q)
			if err != nil {
				return "", nil, err
			}
			total = page.Total
			s.Next = page.NextCursor
			title := "Tasks"
			if s.Filter == "active" {
				title = "Active downloads"
			}
			if s.Filter == "attention" {
				title = "Needs attention"
			}
			if s.Filter == "archived" {
				title = "Archived tasks"
			}
			lines = append(lines, "<b>"+title+"</b>")
			for i, d := range page.Items {
				s.Rows = append(s.Rows, d.ID)
				lines = append(lines, fmt.Sprintf("%d. %s <b>%s</b>\n%s · %d files%s", i+1, statusEmoji(d.Status), escaped(d.Title, 70), html.EscapeString(platformLabel(d.Platform)), d.FileCount, botDestinationLabel(d.Destination)))
				rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, fmt.Sprintf("%d · %s", i+1, truncateButtonText(d.Title, 42)), fmt.Sprintf("open:%d", i))})
			}
		} else {
			page, err := catalog.QueryFiles(q)
			if err != nil {
				return "", nil, err
			}
			total = page.Total
			s.Next = page.NextCursor
			lines = append(lines, "<b>File history</b>")
			for i, f := range page.Items {
				s.Rows = append(s.Rows, f.ID)
				size := "Size not recorded"
				if f.Size != nil {
					size = formatBytes(*f.Size)
				}
				destination := "No destination recorded"
				if len(f.Destinations) > 0 {
					destination = firstNonEmpty(f.Destinations[0].Name, f.Destinations[0].Kind)
				}
				lines = append(lines, fmt.Sprintf("%d. <b>%s</b>\n%s · %s", i+1, escaped(f.Name, 65), size, escaped(destination, 40)))
				rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, fmt.Sprintf("%d · %s", i+1, truncateButtonText(f.Name, 42)), fmt.Sprintf("record:%d", i))})
			}
			if s.TaskID != "" {
				rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "← Task", "detail"), uiButton(s, "Check available files", "available")})
			}
		}
		if s.Search != "" {
			lines = append(lines, "Search: <b>"+escaped(s.Search, 120)+"</b>")
		}
		if total == 0 {
			lines = append(lines, "No matches. Try a name, caption, source link, or task ID.")
		} else {
			lines = append(lines, fmt.Sprintf("Page %d · %s", s.Page+1, botCount(int(total), "record")))
		}
		nav := []telegramInlineKeyboardButton{}
		if len(s.Previous) > 0 {
			nav = append(nav, uiButton(s, "← Previous", "prev"))
		}
		if s.Next != "" {
			nav = append(nav, uiButton(s, "Next →", "next"))
		}
		if s.Cursor != "" {
			nav = append(nav, uiButton(s, "Newest", "first"))
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
		rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Refresh", "refresh"), uiButton(s, "Search", "search")})
		if s.View == "tasks" {
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Needs attention", "attention"), uiButton(s, "Archived", "archived")})
		}
	case "task":
		d, err := b.queueMgr.GetDownload(s.TaskID)
		if err != nil || d == nil {
			lines = append(lines, "This task is no longer available. Its file history may still be saved.")
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "File records", "records")})
			break
		}
		lines = append(lines, fmt.Sprintf("%s <b>%s</b>\n%s", statusEmoji(d.Status), html.EscapeString(statusLabel(d.Status)), escaped(conciseTaskName(d), 160)), fmt.Sprintf("%s · %s\nID: <code>%s</code>", html.EscapeString(platformLabel(d.Platform)), formatTelegramShortTime(d.CreatedAt), html.EscapeString(d.ID)))
		if d.Eagle != nil {
			lines = append(lines, fmt.Sprintf("Eagle: %s · %s\nCaption: %s", escaped(d.Eagle.Library.Name, 60), escaped(d.Eagle.ImportStatus, 30), escaped(d.Eagle.CaptionStatus, 40)))
		}
		if d.ErrorMessage != "" {
			lines = append(lines, "Could not finish: "+escaped(d.ErrorMessage, 250))
		}
		rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Refresh", "refresh"), uiButton(s, "File records", "records")})
		if d.Status == domain.StatusCompleted {
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Check available files", "available")})
		}
		if d.Status == domain.StatusFailed || d.Status == domain.StatusCancelled {
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Retry download", "retry")})
		}
		if d.Status == domain.StatusProcessing || d.Status == domain.StatusQueued {
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Cancel download", "cancel")})
		}
		if strings.HasPrefix(d.URL, "https://") || strings.HasPrefix(d.URL, "http://") {
			rows = append(rows, []telegramInlineKeyboardButton{{Text: "Original post ↗", URL: d.URL}})
		}
	case "record":
		if catalog == nil {
			lines = append(lines, "File history is unavailable.")
			break
		}
		page, err := catalog.QueryFiles(domain.CatalogQuery{FileID: s.FileID, Limit: 1})
		if err != nil {
			return "", nil, err
		}
		if len(page.Items) == 0 {
			lines = append(lines, "File record not found.")
			break
		}
		f := page.Items[0]
		s.TaskID = f.TaskID
		lines = append(lines, "<b>"+escaped(f.Name, 160)+"</b>", "Downloaded "+formatTelegramTime(f.RecordedAt))
		if f.Size != nil {
			lines = append(lines, formatBytes(*f.Size))
		}
		for i, dest := range f.Destinations {
			if i == 4 {
				lines = append(lines, "More destinations are available in the admin page.")
				break
			}
			lines = append(lines, "Saved to: <b>"+escaped(firstNonEmpty(dest.Name, dest.Kind), 60)+"</b>\n"+escaped(dest.Location, 160))
			if dest.ExternalID != "" {
				lines = append(lines, "Item: <code>"+escaped(dest.ExternalID, 80)+"</code>")
			}
			if dest.CheckedAt != nil {
				lines = append(lines, "Last verified: "+formatTelegramTime(*dest.CheckedAt))
			}
		}
		lines = append(lines, "This record stays even when the local copy is removed.")
		rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Task", "detail"), uiButton(s, "Check available files", "available")})
	case "available":
		lines = append(lines, "<b>Available files</b>")
		start := s.Page * botPageSize
		if start > len(s.Available) {
			start = 0
			s.Page = 0
		}
		end := min(start+botPageSize, len(s.Available))
		for i := start; i < end; i++ {
			f := s.Available[i]
			lines = append(lines, fmt.Sprintf("%d. %s · %s", i+1, escaped(f.Name, 80), formatBytes(f.Size)))
			if !s.Delivering {
				rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, fmt.Sprintf("Send %d · %s", i+1, truncateButtonText(f.Name, 35)), fmt.Sprintf("send:%d", i))})
			}
		}
		if len(s.Available) == 0 {
			lines = append(lines, "No accessible files found. File history is still retained.")
		} else if !s.Delivering {
			label := "Send all files"
			if s.DeliveryTask == s.TaskID && len(s.Sent) > 0 {
				label = "Send remaining files"
			}
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, label, "send:all")})
			if s.DeliveryTask == s.TaskID && len(s.Sent) > 0 {
				rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Send all again", "again")})
			}
		}
		nav := []telegramInlineKeyboardButton{}
		if start > 0 {
			nav = append(nav, uiButton(s, "← Previous", "prev"))
		}
		if end < len(s.Available) {
			s.Next = "available"
			nav = append(nav, uiButton(s, "Next →", "next"))
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
		rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "← Task", "detail"), uiButton(s, "Check again", "available")})
	case "batch":
		lines = append(lines, "<b>Your downloads</b>")
		for i, id := range s.IDs {
			d, err := b.queueMgr.GetDownload(id)
			if err != nil || d == nil {
				continue
			}
			lines = append(lines, fmt.Sprintf("%d. %s %s", i+1, statusEmoji(d.Status), escaped(conciseTaskName(d), 65)))
			s.Rows = append(s.Rows, id)
			rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, fmt.Sprintf("%d · %s", i+1, truncateButtonText(conciseTaskName(d), 40)), fmt.Sprintf("open:%d", len(s.Rows)-1))})
		}
	default:
		lines = append(lines, "<b>Your download center</b>", "Paste or forward a post link to download it. I’ll update this message as it progresses.", "Browse Tasks or File history below. Type a name, caption, or task ID to search. Try ‘active downloads’ or ‘find files holiday’.\n\nFiles are sent only when you request them.")
	}
	if s.Browse != nil && (s.View == "task" || s.View == "record") {
		rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "← Back to results", "back")})
	}
	if s.Notice != "" {
		lines = append(lines, escaped(s.Notice, 700))
	}
	if s.Delivering {
		lines = append(lines, "Sending files… You can keep browsing.")
	}
	rows = append(rows, []telegramInlineKeyboardButton{uiButton(s, "Tasks", "tasks"), uiButton(s, "Active", "active"), uiButton(s, "Files", "files")})
	return strings.Join(lines, "\n\n"), &telegramInlineKeyboardMarkup{InlineKeyboard: rows}, nil
}
func botDestinationLabel(destination string) string {
	if destination == "eagle" {
		return " · Eagle"
	}
	if destination != "" {
		return " · Saved"
	}
	return ""
}

func botCount(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
