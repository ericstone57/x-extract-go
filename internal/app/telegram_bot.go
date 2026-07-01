package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"go.uber.org/zap"
)

var urlPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// TelegramBotController turns Telegram messages into queue operations.
type TelegramBotController struct {
	config       *domain.RemoteConfig
	queueMgr     *QueueManager
	downloadMgr  *DownloadManager
	fileManifest *FileManifestService
	logger       *zap.Logger
	client       *http.Client
	allowedChats map[int64]bool
	offset       int64
}

// NewTelegramBotController creates a Telegram remote-control worker.
func NewTelegramBotController(
	config *domain.RemoteConfig,
	queueMgr *QueueManager,
	downloadMgr *DownloadManager,
	fileManifest *FileManifestService,
	logger *zap.Logger,
) (*TelegramBotController, error) {
	allowedChats := make(map[int64]bool)
	for _, chatID := range config.TelegramAllowedChatIDs {
		allowedChats[chatID] = true
	}
	if config.TelegramChatID != "" {
		chatID, err := strconv.ParseInt(config.TelegramChatID, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse telegram_chat_id: %w", err)
		}
		allowedChats[chatID] = true
	}
	if len(allowedChats) == 0 {
		return nil, fmt.Errorf("telegram bot requires at least one allowed chat ID")
	}

	return &TelegramBotController{
		config:       config,
		queueMgr:     queueMgr,
		downloadMgr:  downloadMgr,
		fileManifest: fileManifest,
		logger:       logger,
		client:       &http.Client{Timeout: 5 * time.Minute},
		allowedChats: allowedChats,
	}, nil
}

// Run starts Telegram long polling and status-change notifications.
func (b *TelegramBotController) Run(ctx context.Context) error {
	b.logger.Info("Starting Telegram remote-control bot")
	if err := b.setBotCommands(ctx); err != nil {
		b.logger.Warn("Telegram setMyCommands failed", zap.Error(err))
	}

	notifyCtx, notifyCancel := context.WithCancel(ctx)
	defer notifyCancel()
	go b.notifyStatusChanges(notifyCtx)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		updates, err := b.getUpdates(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.logger.Warn("Telegram getUpdates failed", zap.Error(err))
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}

		for _, update := range updates {
			if update.UpdateID >= b.offset {
				b.offset = update.UpdateID + 1
			}
			b.dispatchUpdate(ctx, update)
		}
	}
}

func (b *TelegramBotController) dispatchUpdate(ctx context.Context, update telegramUpdate) {
	go func() {
		handlerCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		b.handleUpdate(handlerCtx, update)
	}()
}

func (b *TelegramBotController) handleUpdate(ctx context.Context, update telegramUpdate) {
	if update.CallbackQuery != nil {
		if err := b.handleCallbackQuery(ctx, *update.CallbackQuery); err != nil {
			b.logger.Warn("Telegram callback handling failed", zap.Error(err))
		}
		return
	}
	if update.Message == nil {
		return
	}
	if err := b.handleMessage(ctx, *update.Message); err != nil {
		b.logger.Warn("Telegram message handling failed", zap.Error(err))
	}
}

func (b *TelegramBotController) handleMessage(ctx context.Context, message telegramMessage) error {
	chatID := message.Chat.ID
	if !b.allowedChats[chatID] {
		b.logger.Warn("Ignoring Telegram command from unauthorized chat", zap.Int64("chat_id", chatID))
		return nil
	}

	text := strings.TrimSpace(message.Text)
	if text == "" {
		text = strings.TrimSpace(message.Caption)
	}
	if text == "" {
		return b.sendMessage(ctx, chatID, "Send or forward a message that contains a link.")
	}

	if strings.HasPrefix(text, "/") {
		return b.handleCommand(ctx, chatID, text)
	}

	return b.addLinks(ctx, chatID, extractMessageURLs(message))
}

func (b *TelegramBotController) handleCommand(ctx context.Context, chatID int64, text string) error {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	command := strings.SplitN(fields[0], "@", 2)[0]
	args := fields[1:]

	switch command {
	case "/start", "/help":
		return b.sendMessage(ctx, chatID, helpMessage())
	case "/add", "/link", "/crawl":
		if len(args) == 0 {
			return b.sendMessage(ctx, chatID, "Usage: /add <url>")
		}
		return b.addLinksFromText(ctx, chatID, strings.Join(args, " "))
	case "/status":
		if len(args) > 0 {
			return b.sendDownloadStatus(ctx, chatID, args[0])
		}
		return b.sendQueueStatus(ctx, chatID)
	case "/files":
		if len(args) == 0 {
			return b.sendMessage(ctx, chatID, "Usage: /files <download_id>")
		}
		return b.sendFileList(ctx, chatID, args[0])
	case "/send":
		if len(args) == 0 {
			return b.sendMessage(ctx, chatID, "Usage: /send <download_id> [file_id ...]")
		}
		return b.sendFiles(ctx, chatID, args[0], args[1:])
	case "/cancel":
		if len(args) == 0 {
			return b.sendMessage(ctx, chatID, "Usage: /cancel <download_id>")
		}
		if err := b.downloadMgr.CancelDownload(args[0]); err != nil {
			return b.sendMessage(ctx, chatID, fmt.Sprintf("Cancel failed: %v", err))
		}
		return b.sendMessage(ctx, chatID, fmt.Sprintf("Cancelled %s", args[0]))
	case "/retry":
		if len(args) == 0 {
			return b.sendMessage(ctx, chatID, "Usage: /retry <download_id>")
		}
		if err := b.downloadMgr.RetryDownload(ctx, args[0]); err != nil {
			return b.sendMessage(ctx, chatID, fmt.Sprintf("Retry failed: %v", err))
		}
		return b.sendMessage(ctx, chatID, fmt.Sprintf("Queued %s for retry", args[0]))
	default:
		return b.sendMessage(ctx, chatID, "Unknown command. Use /help.")
	}
}

func (b *TelegramBotController) handleCallbackQuery(ctx context.Context, callback telegramCallbackQuery) error {
	if callback.Message == nil {
		return b.answerCallbackQuery(ctx, callback.ID, "Message is no longer available.", true)
	}

	chatID := callback.Message.Chat.ID
	if !b.allowedChats[chatID] {
		b.logger.Warn("Ignoring Telegram callback from unauthorized chat", zap.Int64("chat_id", chatID))
		return b.answerCallbackQuery(ctx, callback.ID, "Unauthorized chat.", true)
	}

	parts := strings.Split(callback.Data, ":")
	if len(parts) == 0 {
		return b.answerCallbackQuery(ctx, callback.ID, "Unknown action.", false)
	}

	switch parts[0] {
	case "list":
		if err := b.answerCallbackQuery(ctx, callback.ID, "Refreshing tasks.", false); err != nil {
			return err
		}
		return b.sendQueueStatus(ctx, chatID)
	case "task":
		if len(parts) != 2 {
			return b.answerCallbackQuery(ctx, callback.ID, "Unknown task action.", false)
		}
		if err := b.answerCallbackQuery(ctx, callback.ID, "Opening task details.", false); err != nil {
			return err
		}
		return b.sendDownloadStatus(ctx, chatID, parts[1])
	case "send":
		if len(parts) != 3 {
			return b.answerCallbackQuery(ctx, callback.ID, "Unknown file action.", false)
		}
		if err := b.answerCallbackQuery(ctx, callback.ID, "Sending file.", false); err != nil {
			return err
		}
		fileIDs := []string{parts[2]}
		if parts[2] == "all" {
			fileIDs = nil
		}
		return b.sendFiles(ctx, chatID, parts[1], fileIDs)
	default:
		return b.answerCallbackQuery(ctx, callback.ID, "Unknown action.", false)
	}
}

func (b *TelegramBotController) addLinksFromText(ctx context.Context, chatID int64, text string) error {
	urls := extractURLs(text)
	return b.addLinks(ctx, chatID, urls)
}

func (b *TelegramBotController) addLinks(ctx context.Context, chatID int64, urls []string) error {
	if len(urls) == 0 {
		return b.sendMessage(ctx, chatID, "No URL found. Forward a post or use /add <url>.")
	}

	var replies []string
	for _, rawURL := range urls {
		platform := domain.DetectPlatform(rawURL)
		if platform == "" {
			replies = append(replies, fmt.Sprintf("Unsupported URL: %s", rawURL))
			continue
		}
		mode := domain.ModeDefault
		if platform == domain.PlatformTelegram {
			mode = domain.ModeGroup
		}

		download, err := b.queueMgr.AddDownload(rawURL, platform, mode, "")
		if err != nil {
			replies = append(replies, fmt.Sprintf("Failed: %s\n%v", rawURL, err))
			continue
		}
		replies = append(replies, fmt.Sprintf("Queued %s\n%s\nPlatform: %s\nStatus: %s", download.ID, download.URL, download.Platform, download.Status))
	}

	return b.sendMessage(ctx, chatID, strings.Join(replies, "\n\n"))
}

func (b *TelegramBotController) sendQueueStatus(ctx context.Context, chatID int64) error {
	stats, err := b.queueMgr.GetStats()
	if err != nil {
		return b.sendMessage(ctx, chatID, fmt.Sprintf("Status failed: %v", err))
	}
	if stats == nil {
		stats = &domain.DownloadStats{}
	}

	downloads, err := b.queueMgr.ListDownloads(map[string]interface{}{})
	if err != nil {
		return b.sendMessage(ctx, chatID, fmt.Sprintf("List failed: %v", err))
	}

	sort.Slice(downloads, func(i, j int) bool {
		return downloads[i].CreatedAt.After(downloads[j].CreatedAt)
	})

	lines := []string{
		fmt.Sprintf("Queue: total %d, queued %d, running %d, done %d, failed %d, cancelled %d",
			stats.Total, stats.Queued, stats.Processing, stats.Completed, stats.Failed, stats.Cancelled),
	}

	limit := min(len(downloads), 8)
	for _, download := range downloads[:limit] {
		lines = append(lines, formatDownloadLine(download))
	}
	if len(downloads) > limit {
		lines = append(lines, fmt.Sprintf("...and %d more", len(downloads)-limit))
	}
	return b.sendHTMLMessageWithMarkup(ctx, chatID, strings.Join(lines, "\n\n"), taskListKeyboard(downloads[:limit]))
}

func (b *TelegramBotController) sendDownloadStatus(ctx context.Context, chatID int64, id string) error {
	download, err := b.queueMgr.GetDownload(id)
	if err != nil || download == nil {
		return b.sendMessage(ctx, chatID, "Download not found.")
	}

	files, filesErr := b.downloadFiles(download)
	text := formatDownloadDetail(download)
	if filesErr != nil {
		text += "\n\n<b>Files</b>\n" + html.EscapeString(filesErr.Error())
	} else if len(files) > 0 {
		text += "\n\n" + formatFileList(files)
	} else {
		text += "\n\n<b>Files</b>\nNot available yet"
	}
	return b.sendHTMLMessageWithMarkup(ctx, chatID, text, downloadDetailKeyboard(download, files))
}

func (b *TelegramBotController) sendFileList(ctx context.Context, chatID int64, id string) error {
	download, files, err := b.completedFiles(id)
	if err != nil {
		return b.sendMessage(ctx, chatID, err.Error())
	}

	lines := []string{fmt.Sprintf("Files for %s:", download.ID)}
	for _, file := range files {
		lines = append(lines, fmt.Sprintf("%s. %s (%s)", file.ID, file.Name, formatBytes(file.Size)))
	}
	lines = append(lines, fmt.Sprintf("Use /send %s to receive all files, or /send %s 0 1", download.ID, download.ID))
	return b.sendMessageWithMarkup(ctx, chatID, strings.Join(lines, "\n"), fileListKeyboard(download.ID, files))
}

func (b *TelegramBotController) sendFiles(ctx context.Context, chatID int64, id string, fileIDs []string) error {
	download, files, err := b.completedFiles(id)
	if err != nil {
		return b.sendMessage(ctx, chatID, err.Error())
	}

	selected := selectDownloadFiles(files, fileIDs)
	if len(selected) == 0 {
		return b.sendMessage(ctx, chatID, "No matching files.")
	}

	sent := 0
	for _, file := range selected {
		if b.config.SendMaxFileSize > 0 && file.Size > b.config.SendMaxFileSize {
			return b.sendMessage(ctx, chatID, fmt.Sprintf("Skipped %s: file is larger than send_max_file_size.", file.Name))
		}
		if err := b.sendDocument(ctx, chatID, file); err != nil {
			return b.sendMessage(ctx, chatID, fmt.Sprintf("Send failed after %d files: %v", sent, err))
		}
		sent++
	}
	return b.sendMessage(ctx, chatID, fmt.Sprintf("Sent %d file(s) for %s.", sent, download.ID))
}

func (b *TelegramBotController) completedFiles(id string) (*domain.Download, []domain.DownloadFile, error) {
	download, err := b.queueMgr.GetDownload(id)
	if err != nil || download == nil {
		return nil, nil, fmt.Errorf("download not found")
	}
	if download.Status != domain.StatusCompleted {
		return nil, nil, fmt.Errorf("download %s is %s, not completed", download.ID, download.Status)
	}
	files, err := b.downloadFiles(download)
	if err != nil {
		return nil, nil, err
	}
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("no downloaded files found for %s", download.ID)
	}
	return download, files, nil
}

func (b *TelegramBotController) downloadFiles(download *domain.Download) ([]domain.DownloadFile, error) {
	if download.Status != domain.StatusCompleted {
		return nil, nil
	}
	if b.fileManifest == nil {
		return nil, fmt.Errorf("file manifest is not available")
	}
	return b.fileManifest.Build(download)
}

func (b *TelegramBotController) notifyStatusChanges(ctx context.Context) {
	lastStatus := make(map[string]domain.DownloadStatus)
	if downloads, err := b.queueMgr.ListDownloads(map[string]interface{}{}); err == nil {
		for _, download := range downloads {
			lastStatus[download.ID] = download.Status
		}
	}

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		downloads, err := b.queueMgr.ListDownloads(map[string]interface{}{})
		if err != nil {
			b.logger.Warn("Telegram status notifier list failed", zap.Error(err))
			continue
		}
		for _, download := range downloads {
			previous, ok := lastStatus[download.ID]
			lastStatus[download.ID] = download.Status
			if !ok || previous == download.Status || !shouldNotifyStatus(download.Status) {
				continue
			}
			for chatID := range b.allowedChats {
				_ = b.sendMessage(ctx, chatID, formatStatusNotification(download))
			}
		}
	}
}

func (b *TelegramBotController) getUpdates(ctx context.Context) ([]telegramUpdate, error) {
	values := url.Values{}
	if b.offset > 0 {
		values.Set("offset", strconv.FormatInt(b.offset, 10))
	}
	timeout := b.config.TelegramPollTimeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	values.Set("timeout", strconv.Itoa(int(timeout.Seconds())))
	values.Set("allowed_updates", `["message","callback_query"]`)

	endpoint := b.apiURL("getUpdates") + "?" + values.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var response telegramUpdatesResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, err
	}
	if !response.OK {
		return nil, fmt.Errorf("telegram getUpdates failed: %s", response.Description)
	}
	return response.Result, nil
}

func (b *TelegramBotController) sendMessage(ctx context.Context, chatID int64, text string) error {
	return b.sendMessageWithMarkup(ctx, chatID, text, nil)
}

func (b *TelegramBotController) sendMessageWithMarkup(ctx context.Context, chatID int64, text string, replyMarkup *telegramInlineKeyboardMarkup) error {
	return b.sendMessageWithOptions(ctx, chatID, text, replyMarkup, "")
}

func (b *TelegramBotController) sendHTMLMessageWithMarkup(ctx context.Context, chatID int64, text string, replyMarkup *telegramInlineKeyboardMarkup) error {
	return b.sendMessageWithOptions(ctx, chatID, text, replyMarkup, "HTML")
}

func (b *TelegramBotController) sendMessageWithOptions(ctx context.Context, chatID int64, text string, replyMarkup *telegramInlineKeyboardMarkup, parseMode string) error {
	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    truncateTelegramMessage(text),
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}
	if replyMarkup != nil && len(replyMarkup.InlineKeyboard) > 0 {
		payload["reply_markup"] = replyMarkup
	}
	data, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL("sendMessage"), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return b.doTelegramRequest(req)
}

func (b *TelegramBotController) answerCallbackQuery(ctx context.Context, callbackID string, text string, showAlert bool) error {
	payload := map[string]interface{}{
		"callback_query_id": callbackID,
		"text":              text,
		"show_alert":        showAlert,
	}
	data, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL("answerCallbackQuery"), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return b.doTelegramRequest(req)
}

func (b *TelegramBotController) setBotCommands(ctx context.Context) error {
	payload := map[string]interface{}{
		"commands": botCommands(),
	}
	data, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL("setMyCommands"), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return b.doTelegramRequest(req)
}

func (b *TelegramBotController) sendDocument(ctx context.Context, chatID int64, file domain.DownloadFile) error {
	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)
	errChan := make(chan error, 1)

	go func() {
		defer close(errChan)
		defer pw.Close()
		defer writer.Close()

		if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
			errChan <- err
			return
		}
		if err := writer.WriteField("caption", file.Name); err != nil {
			errChan <- err
			return
		}

		part, err := writer.CreateFormFile("document", file.Name)
		if err != nil {
			errChan <- err
			return
		}

		input, err := os.Open(file.Path)
		if err != nil {
			errChan <- err
			return
		}
		defer input.Close()

		if _, err := io.Copy(part, input); err != nil {
			errChan <- err
			return
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL("sendDocument"), pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if writeErr := <-errChan; writeErr != nil {
		return writeErr
	}
	return parseTelegramResponse(resp)
}

func (b *TelegramBotController) doTelegramRequest(req *http.Request) error {
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return parseTelegramResponse(resp)
}

func (b *TelegramBotController) apiURL(method string) string {
	return fmt.Sprintf("https://api.telegram.org/bot%s/%s", b.config.TelegramBotToken, method)
}

func parseTelegramResponse(resp *http.Response) error {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("telegram API failed: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var response struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return err
	}
	if !response.OK {
		return fmt.Errorf("telegram API failed: %s", response.Description)
	}
	return nil
}

func extractURLs(text string) []string {
	matches := urlPattern.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	urls := make([]string, 0, len(matches))
	for _, match := range matches {
		cleaned := strings.TrimRight(match, ".,;:!?)]}")
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		urls = append(urls, cleaned)
	}
	return urls
}

func extractMessageURLs(message telegramMessage) []string {
	seen := make(map[string]bool)
	var urls []string

	add := func(rawURL string) {
		cleaned := cleanURL(rawURL)
		if cleaned == "" || seen[cleaned] {
			return
		}
		seen[cleaned] = true
		urls = append(urls, cleaned)
	}
	for _, rawURL := range extractURLs(message.Text) {
		add(rawURL)
	}
	for _, rawURL := range extractURLs(message.Caption) {
		add(rawURL)
	}
	for _, rawURL := range extractEntityURLs(message.Text, message.Entities) {
		add(rawURL)
	}
	for _, rawURL := range extractEntityURLs(message.Caption, message.CaptionEntities) {
		add(rawURL)
	}

	return urls
}

func extractEntityURLs(text string, entities []telegramMessageEntity) []string {
	var urls []string
	for _, entity := range entities {
		switch entity.Type {
		case "text_link":
			urls = append(urls, entity.URL)
		case "url":
			urls = append(urls, telegramEntitySubstring(text, entity.Offset, entity.Length))
		}
	}
	return urls
}

func cleanURL(rawURL string) string {
	return strings.TrimRight(strings.TrimSpace(rawURL), ".,;:!?)]}")
}

func telegramEntitySubstring(text string, offset int, length int) string {
	if text == "" || offset < 0 || length <= 0 {
		return ""
	}

	startUnits := offset
	endUnits := offset + length
	unitPosition := 0
	startByte := -1
	endByte := -1

	for byteIndex, r := range text {
		if unitPosition == startUnits && startByte == -1 {
			startByte = byteIndex
		}
		if unitPosition == endUnits {
			endByte = byteIndex
			break
		}
		if r <= 0xFFFF {
			unitPosition++
		} else {
			unitPosition += 2
		}
	}

	if unitPosition == startUnits && startByte == -1 {
		startByte = len(text)
	}
	if unitPosition == endUnits && endByte == -1 {
		endByte = len(text)
	}
	if startByte < 0 || endByte < startByte {
		return ""
	}
	return text[startByte:endByte]
}

func selectDownloadFiles(files []domain.DownloadFile, ids []string) []domain.DownloadFile {
	if len(ids) == 0 {
		return files
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	selected := make([]domain.DownloadFile, 0, len(ids))
	for _, file := range files {
		if wanted[file.ID] {
			selected = append(selected, file)
		}
	}
	return selected
}

func shouldNotifyStatus(status domain.DownloadStatus) bool {
	return status == domain.StatusCompleted ||
		status == domain.StatusFailed ||
		status == domain.StatusCancelled
}

func formatStatusNotification(download *domain.Download) string {
	summary := newTelegramTaskSummary(download)
	lines := []string{
		fmt.Sprintf("%s %s %s", statusEmoji(download.Status), download.ID, statusNotificationVerb(download.Status)),
		fmt.Sprintf("Task: %s", truncateText(summary.Name, 120)),
	}
	if summary.Account != "" {
		lines = append(lines, fmt.Sprintf("Account: %s", summary.Account))
	}
	lines = append(lines, fmt.Sprintf("Link: %s", download.URL))
	if summary.Description != "" && summary.Description != summary.Name {
		lines = append(lines, fmt.Sprintf("Post content: %s", truncateText(summary.Description, 240)))
	}

	switch download.Status {
	case domain.StatusCompleted:
		lines = append(lines, fmt.Sprintf("Use /files %s or /send %s", download.ID, download.ID))
	case domain.StatusFailed:
		if download.ErrorMessage != "" {
			lines = append(lines, fmt.Sprintf("Error: %s", download.ErrorMessage))
		}
	case domain.StatusCancelled:
		// No extra action needed.
	default:
		return formatDownloadLine(download)
	}
	return strings.Join(lines, "\n")
}

func statusNotificationVerb(status domain.DownloadStatus) string {
	switch status {
	case domain.StatusCompleted:
		return "completed"
	case domain.StatusFailed:
		return "failed"
	case domain.StatusCancelled:
		return "cancelled"
	default:
		return string(status)
	}
}

func formatDownloadLine(download *domain.Download) string {
	summary := newTelegramTaskSummary(download)
	lines := []string{
		fmt.Sprintf("%s <b>%s</b> <code>%s</code>", statusEmoji(download.Status), html.EscapeString(statusLabel(download.Status)), html.EscapeString(download.ID)),
		fmt.Sprintf("<b>%s</b>", html.EscapeString(truncateText(summary.Name, 80))),
		fmt.Sprintf("Link: %s", formatTelegramLink(download.URL)),
	}
	if summary.Account != "" {
		lines = append(lines, fmt.Sprintf("Account: %s", html.EscapeString(summary.Account)))
	}
	lines = append(lines, fmt.Sprintf("Added: %s", html.EscapeString(formatTelegramTime(download.CreatedAt))))
	if download.CompletedAt != nil {
		lines = append(lines, fmt.Sprintf("Completed: %s", html.EscapeString(formatTelegramTime(*download.CompletedAt))))
	}
	if download.ErrorMessage != "" {
		lines = append(lines, fmt.Sprintf("Error: %s", html.EscapeString(truncateText(download.ErrorMessage, 120))))
	}
	return strings.Join(lines, "\n")
}

func formatDownloadDetail(download *domain.Download) string {
	summary := newTelegramTaskSummary(download)
	lines := []string{
		fmt.Sprintf("%s <b>%s</b>", statusEmoji(download.Status), html.EscapeString(statusLabel(download.Status))),
		fmt.Sprintf("ID: <code>%s</code>", html.EscapeString(download.ID)),
		fmt.Sprintf("Task: <b>%s</b>", html.EscapeString(summary.Name)),
		fmt.Sprintf("Link: %s", formatTelegramLink(download.URL)),
		fmt.Sprintf("Platform: %s", html.EscapeString(platformLabel(download.Platform))),
		fmt.Sprintf("Added: %s", html.EscapeString(formatTelegramTime(download.CreatedAt))),
	}
	if summary.Account != "" {
		lines = append(lines, fmt.Sprintf("Account: %s", html.EscapeString(summary.Account)))
	}
	if download.CompletedAt != nil {
		lines = append(lines, fmt.Sprintf("Completed: %s", html.EscapeString(formatTelegramTime(*download.CompletedAt))))
	}
	if summary.Description != "" && summary.Description != summary.Name {
		lines = append(lines, fmt.Sprintf("\n<b>Post content</b>\n%s", html.EscapeString(truncateText(summary.Description, 600))))
	}
	if download.ErrorMessage != "" {
		lines = append(lines, fmt.Sprintf("\n<b>Error</b>\n%s", html.EscapeString(download.ErrorMessage)))
	}
	if download.FilePath != "" {
		lines = append(lines, fmt.Sprintf("File: <code>%s</code>", html.EscapeString(download.FilePath)))
	}
	if download.Status == domain.StatusCompleted {
		lines = append(lines, fmt.Sprintf("Use /files %s or /send %s", html.EscapeString(download.ID), html.EscapeString(download.ID)))
	}
	return strings.Join(lines, "\n")
}

func formatFileList(files []domain.DownloadFile) string {
	lines := []string{"<b>Files</b>"}
	for _, file := range files {
		lines = append(lines, fmt.Sprintf("%s. %s (%s)", html.EscapeString(file.ID), html.EscapeString(file.Name), formatBytes(file.Size)))
	}
	return strings.Join(lines, "\n")
}

func taskListKeyboard(downloads []*domain.Download) *telegramInlineKeyboardMarkup {
	keyboard := make([][]telegramInlineKeyboardButton, 0, len(downloads)+1)
	for i, download := range downloads {
		keyboard = append(keyboard, []telegramInlineKeyboardButton{{
			Text:         fmt.Sprintf("%d. %s %s", i+1, statusEmoji(download.Status), taskButtonTitle(download)),
			CallbackData: "task:" + download.ID,
		}})
	}
	keyboard = append(keyboard, []telegramInlineKeyboardButton{{
		Text:         "Refresh",
		CallbackData: "list",
	}})
	return &telegramInlineKeyboardMarkup{InlineKeyboard: keyboard}
}

func downloadDetailKeyboard(download *domain.Download, files []domain.DownloadFile) *telegramInlineKeyboardMarkup {
	if len(files) == 0 {
		return &telegramInlineKeyboardMarkup{InlineKeyboard: [][]telegramInlineKeyboardButton{{
			{Text: "Refresh tasks", CallbackData: "list"},
		}}}
	}
	return fileListKeyboard(download.ID, files)
}

func fileListKeyboard(downloadID string, files []domain.DownloadFile) *telegramInlineKeyboardMarkup {
	keyboard := make([][]telegramInlineKeyboardButton, 0, len(files)+2)
	if len(files) > 1 {
		keyboard = append(keyboard, []telegramInlineKeyboardButton{{
			Text:         "Send all files",
			CallbackData: fmt.Sprintf("send:%s:all", downloadID),
		}})
	}
	for _, file := range files {
		keyboard = append(keyboard, []telegramInlineKeyboardButton{{
			Text:         fmt.Sprintf("Send %s (%s)", truncateButtonText(file.Name, 38), formatBytes(file.Size)),
			CallbackData: fmt.Sprintf("send:%s:%s", downloadID, file.ID),
		}})
	}
	keyboard = append(keyboard, []telegramInlineKeyboardButton{{
		Text:         "Back to tasks",
		CallbackData: "list",
	}})
	return &telegramInlineKeyboardMarkup{InlineKeyboard: keyboard}
}

func newTelegramTaskSummary(download *domain.Download) telegramTaskSummary {
	metadata := parseDownloadMetadata(download.Metadata)
	account := firstNonEmpty(metadata.Uploader, metadata.UploaderID, accountFromURL(metadata.WebpageURL), accountFromURL(metadata.URL), accountFromURL(download.URL))
	description := strings.TrimSpace(metadata.Description)
	name := taskNameFromAccountAndPost(account, description)
	if name == "" {
		name = firstNonEmpty(metadata.Title, fallbackTaskName(download))
	}
	return telegramTaskSummary{
		Name:        strings.TrimSpace(name),
		Description: description,
		Account:     strings.TrimSpace(account),
	}
}

func taskNameFromAccountAndPost(account string, postText string) string {
	account = strings.TrimSpace(account)
	postText = strings.TrimSpace(postText)
	if account == "" || postText == "" {
		return firstNonEmpty(postText, account)
	}
	return account + " - " + postText
}

func accountFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Host), "www.")
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	switch host {
	case "x.com", "twitter.com", "instagram.com", "threads.com", "threads.net":
		return strings.TrimPrefix(parts[0], "@")
	default:
		return ""
	}
}

func parseDownloadMetadata(raw string) telegramDownloadMetadata {
	if strings.TrimSpace(raw) == "" {
		return telegramDownloadMetadata{}
	}
	var metadata telegramDownloadMetadata
	if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
		return telegramDownloadMetadata{}
	}
	return metadata
}

func fallbackTaskName(download *domain.Download) string {
	if download.Platform != "" {
		return fmt.Sprintf("%s task", platformLabel(download.Platform))
	}
	return "Download task"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func taskButtonTitle(download *domain.Download) string {
	summary := newTelegramTaskSummary(download)
	return truncateButtonText(fmt.Sprintf("%s · %s", download.ID, summary.Name), 42)
}

func statusEmoji(status domain.DownloadStatus) string {
	switch status {
	case domain.StatusQueued:
		return "🟡"
	case domain.StatusProcessing:
		return "🔵"
	case domain.StatusCompleted:
		return "✅"
	case domain.StatusFailed:
		return "❌"
	case domain.StatusCancelled:
		return "⚪"
	default:
		return "ℹ️"
	}
}

func statusLabel(status domain.DownloadStatus) string {
	switch status {
	case domain.StatusQueued:
		return "Pending"
	case domain.StatusProcessing:
		return "Downloading"
	case domain.StatusCompleted:
		return "Completed"
	case domain.StatusFailed:
		return "Failed"
	case domain.StatusCancelled:
		return "Cancelled"
	default:
		return string(status)
	}
}

func platformLabel(platform domain.Platform) string {
	switch platform {
	case domain.PlatformX:
		return "X/Twitter"
	case domain.PlatformTelegram:
		return "Telegram"
	case domain.PlatformInstagram:
		return "Instagram"
	case domain.PlatformThreads:
		return "Threads"
	case domain.PlatformGallery:
		return "Gallery"
	default:
		return string(platform)
	}
}

func formatTelegramLink(rawURL string) string {
	return fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(rawURL), html.EscapeString(shortURL(rawURL, 42)))
}

func shortURL(rawURL string, maxRunes int) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return truncateText(rawURL, maxRunes)
	}
	display := parsed.Host + parsed.EscapedPath()
	if display == parsed.Host {
		display = rawURL
	}
	return truncateText(display, maxRunes)
}

func formatTelegramTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func formatTelegramShortTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.Local().Format("01-02 15:04")
}

func truncateButtonText(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func truncateText(text string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func helpMessage() string {
	return strings.Join([]string{
		"X-Extract remote bot",
		"",
		"Forward a social post or send a link to queue it. /add is optional.",
		"",
		"/add <url> - queue a link explicitly",
		"/crawl <account_url> - queue an account/timeline URL",
		"/status - show queue status",
		"/status <id> - show one task",
		"/files <id> - list downloaded files",
		"/send <id> [file_id ...] - send files here",
		"/cancel <id> - cancel a task",
		"/retry <id> - retry a failed/cancelled task",
	}, "\n")
}

func botCommands() []telegramBotCommand {
	return []telegramBotCommand{
		{Command: "start", Description: "Show help"},
		{Command: "help", Description: "Show help"},
		{Command: "status", Description: "Show task list"},
		{Command: "add", Description: "Queue a link"},
		{Command: "crawl", Description: "Queue an account or timeline URL"},
		{Command: "files", Description: "List downloaded files for a task"},
		{Command: "send", Description: "Send downloaded files"},
		{Command: "cancel", Description: "Cancel a task"},
		{Command: "retry", Description: "Retry a failed task"},
	}
}

func formatBytes(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 || value >= 10 {
		return fmt.Sprintf("%.0f %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

func truncateTelegramMessage(text string) string {
	const maxMessageLength = 3900
	if len(text) <= maxMessageLength {
		return text
	}
	return text[:maxMessageLength] + "\n..."
}

type telegramUpdatesResponse struct {
	OK          bool             `json:"ok"`
	Description string           `json:"description"`
	Result      []telegramUpdate `json:"result"`
}

type telegramUpdate struct {
	UpdateID      int64                  `json:"update_id"`
	Message       *telegramMessage       `json:"message"`
	CallbackQuery *telegramCallbackQuery `json:"callback_query"`
}

type telegramMessage struct {
	MessageID       int64                   `json:"message_id"`
	Chat            telegramChat            `json:"chat"`
	Text            string                  `json:"text"`
	Caption         string                  `json:"caption"`
	Entities        []telegramMessageEntity `json:"entities"`
	CaptionEntities []telegramMessageEntity `json:"caption_entities"`
}

type telegramMessageEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	URL    string `json:"url"`
}

type telegramChat struct {
	ID int64 `json:"id"`
}

type telegramCallbackQuery struct {
	ID      string           `json:"id"`
	Message *telegramMessage `json:"message"`
	Data    string           `json:"data"`
}

type telegramInlineKeyboardMarkup struct {
	InlineKeyboard [][]telegramInlineKeyboardButton `json:"inline_keyboard"`
}

type telegramInlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type telegramBotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type telegramDownloadMetadata struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Uploader    string `json:"uploader"`
	UploaderID  string `json:"uploader_id"`
	URL         string `json:"url"`
	WebpageURL  string `json:"webpage_url"`
}

type telegramTaskSummary struct {
	Name        string
	Description string
	Account     string
}
