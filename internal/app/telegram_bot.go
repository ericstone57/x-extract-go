package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
)

var urlPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// TelegramBotController turns Telegram messages into queue operations.
type TelegramBotController struct {
	config       *domain.RemoteConfig
	queueMgr     *QueueManager
	downloadMgr  *DownloadManager
	fileManifest *FileManifestService
	events       *events.Bus
	logger       *slog.Logger
	client       *http.Client
	allowedChats map[int64]bool
	panels       sync.Map // chat ID -> serialized control-message state
	uploadSlot   chan struct{}
	offset       int64
}

// NewTelegramBotController creates a Telegram remote-control worker.
func NewTelegramBotController(
	config *domain.RemoteConfig,
	queueMgr *QueueManager,
	downloadMgr *DownloadManager,
	fileManifest *FileManifestService,
	bus *events.Bus,
	logger *slog.Logger,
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
		events:       bus,
		logger:       logger,
		client:       &http.Client{Timeout: 5 * time.Minute},
		allowedChats: allowedChats,
		uploadSlot:   make(chan struct{}, 1),
	}, nil
}

// Run starts Telegram long polling and status-change notifications.
func (b *TelegramBotController) Run(ctx context.Context) error {
	b.logger.Info("Starting Telegram remote-control bot")
	if err := b.setBotCommands(ctx); err != nil {
		b.logger.Warn("Telegram setMyCommands failed", slog.Any("error", err))
	}

	notifyCtx, notifyCancel := context.WithCancel(ctx)
	defer notifyCancel()
	if b.events != nil {
		go b.followTaskEvents(notifyCtx)
	}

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
			b.logger.Warn("Telegram getUpdates failed", slog.Any("error", err))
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
			b.logger.Warn("Telegram callback handling failed", slog.Any("error", err))
		}
		return
	}
	if update.Message == nil {
		return
	}
	if err := b.handleMessage(ctx, *update.Message); err != nil {
		b.logger.Warn("Telegram message handling failed", slog.Any("error", err))
	}
}

func (b *TelegramBotController) handleMessage(ctx context.Context, message telegramMessage) error {
	if !b.allowedChats[message.Chat.ID] {
		return nil
	}
	ctx = context.WithValue(ctx, botReplyContextKey{}, &botReplyRequest{messageID: message.MessageID})
	text := strings.TrimSpace(firstNonEmpty(message.Text, message.Caption))
	if strings.HasPrefix(text, "/") {
		return b.handleCommand(ctx, message.Chat.ID, text)
	}
	if lower := strings.ToLower(text); strings.HasPrefix(lower, "find ") || strings.HasPrefix(lower, "search ") {
		return b.handleNaturalInput(ctx, message.Chat.ID, text)
	}
	if urls := extractMessageURLs(message); len(urls) > 0 {
		return b.addLinks(ctx, message.Chat.ID, urls)
	}
	return b.handleNaturalInput(ctx, message.Chat.ID, text)
}
func (b *TelegramBotController) handleCommand(ctx context.Context, chatID int64, text string) error {
	if !b.allowedChats[chatID] {
		return nil
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	command := strings.ToLower(strings.SplitN(fields[0], "@", 2)[0])
	args := fields[1:]
	query := strings.Join(args, " ")
	switch command {
	case "/start", "/help":
		return b.showPanel(ctx, chatID, botPanelState{View: "help"})
	case "/add", "/link", "/crawl":
		return b.addLinksFromText(ctx, chatID, query)
	case "/tasks", "/status":
		if len(args) > 0 {
			if d, e := b.queueMgr.GetDownload(args[0]); e == nil && d != nil {
				return b.sendDownloadStatus(ctx, chatID, d.ID)
			}
		}
		return b.showPanel(ctx, chatID, botPanelState{View: "tasks", Search: query})
	case "/active":
		return b.showPanel(ctx, chatID, botPanelState{View: "tasks", Filter: "active"})
	case "/search":
		return b.showPanel(ctx, chatID, botPanelState{View: "tasks", Search: query})
	case "/files":
		if len(args) > 0 {
			if d, e := b.queueMgr.GetDownload(args[0]); e == nil && d != nil {
				return b.sendFileList(ctx, chatID, d.ID)
			}
		}
		return b.showPanel(ctx, chatID, botPanelState{View: "files", Search: query})
	case "/send":
		if len(args) == 0 {
			return b.showPanel(ctx, chatID, botPanelState{View: "files", Notice: "Choose a task, then Check available files to send it here."})
		}
		return b.sendFiles(ctx, chatID, args[0], args[1:])
	case "/cancel", "/retry":
		if len(args) == 0 {
			return b.showPanel(ctx, chatID, botPanelState{View: "tasks", Filter: "active", Notice: "Choose a task to see its actions."})
		}
		return b.changeTask(ctx, chatID, args[0], strings.TrimPrefix(command, "/"))
	default:
		return b.handleNaturalInput(ctx, chatID, text)
	}
}
func (b *TelegramBotController) handleCallbackQuery(ctx context.Context, callback telegramCallbackQuery) error {
	return b.handlePanelCallback(ctx, callback)
}

func (b *TelegramBotController) addLinksFromText(ctx context.Context, chatID int64, text string) error {
	urls := ExtractURLs(text)
	return b.addLinks(ctx, chatID, urls)
}

func (b *TelegramBotController) addLinks(ctx context.Context, chatID int64, urls []string) error {
	if len(urls) == 0 {
		return b.showPanel(ctx, chatID, botPanelState{View: "help", Notice: "Paste or forward a post link to download it."})
	}
	if len(urls) > 20 {
		return b.showPanel(ctx, chatID, botPanelState{View: "help", Notice: "Please send up to 20 links at a time. Nothing was added."})
	}
	state := botPanelState{View: "batch"}
	for _, rawURL := range urls {
		d, err := b.queueMgr.Submit(SubmitRequest{URL: rawURL})
		if errors.Is(err, ErrInvalidLink) {
			state.Notice += "Unsupported link: " + truncateText(rawURL, 120) + "\n"
			continue
		}
		if err != nil {
			state.Notice += "Could not add link: " + truncateText(err.Error(), 160) + "\n"
			continue
		}
		state.IDs = append(state.IDs, d.ID)
	}
	if len(state.IDs) == 1 {
		state.View = "task"
		state.TaskID = state.IDs[0]
	}
	return b.showPanel(ctx, chatID, state)
}
func (b *TelegramBotController) sendQueueStatus(ctx context.Context, chatID int64) error {
	return b.showPanel(ctx, chatID, botPanelState{View: "tasks"})
}
func (b *TelegramBotController) sendDownloadStatus(ctx context.Context, chatID int64, id string) error {
	return b.showPanel(ctx, chatID, botPanelState{View: "task", TaskID: id})
}
func (b *TelegramBotController) sendFileList(ctx context.Context, chatID int64, id string) error {
	return b.showPanel(ctx, chatID, botPanelState{View: "files", TaskID: id})
}
func (b *TelegramBotController) sendFiles(ctx context.Context, chatID int64, id string, ids []string) error {
	return b.deliverFiles(ctx, chatID, id, ids, "")
}

func (b *TelegramBotController) completedFiles(ctx context.Context, id string) (*domain.Download, []domain.DownloadFile, error) {
	download, err := b.queueMgr.GetDownload(id)
	if err != nil || download == nil {
		return nil, nil, fmt.Errorf("download not found")
	}
	if download.Status != domain.StatusCompleted {
		return nil, nil, fmt.Errorf("download %s is %s, not completed", download.ID, download.Status)
	}
	files, err := b.downloadFiles(ctx, download)
	if err != nil {
		return nil, nil, err
	}
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("no downloaded files found for %s", download.ID)
	}
	return download, files, nil
}

func (b *TelegramBotController) downloadFiles(ctx context.Context, download *domain.Download) ([]domain.DownloadFile, error) {
	if download.Status != domain.StatusCompleted {
		return nil, nil
	}
	if b.fileManifest == nil {
		return nil, fmt.Errorf("file manifest is not available")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return b.fileManifest.BuildContext(ctx, download)
}

// panelRefreshDelay batches the burst of events one download produces
// (processing, retries, completed, Eagle state) into a single panel edit.
const panelRefreshDelay = 2 * time.Second

// followTaskEvents refreshes the existing control message when tasks change.
// It never sends new messages, so task events are not broadcast to chats.
func (b *TelegramBotController) followTaskEvents(ctx context.Context) {
	ch, stop := b.events.Subscribe(64)
	defer stop()
	var due <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			if due == nil {
				due = time.After(panelRefreshDelay)
			}
			continue
		case <-due:
			due = nil
		}
		for chatID := range b.allowedChats {
			if err := b.refreshPanel(ctx, chatID); err != nil {
				b.logger.Debug("Telegram panel refresh failed", slog.Any("error", err))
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

// sendDocument bounds both network and mounted-volume access. A stalled worker
// retains its slot until it exits; later requests cannot create more stuck reads.
func (b *TelegramBotController) sendDocument(ctx context.Context, chatID int64, file domain.DownloadFile) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	select {
	case b.uploadSlot <- struct{}{}:
	default:
		return &botDeliveryError{Reason: "A previous file transfer is still waiting for storage. Check the Eagle drive and try again.", Certain: true}
	}
	done := make(chan error, 1)
	go func() {
		// Cancellation while opening an offline volume must never start a late upload.
		err := b.uploadDocument(ctx, chatID, file)
		<-b.uploadSlot
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return &botDeliveryError{Reason: "File delivery timed out. Check the Eagle drive and network connection."}
	}
}

func (b *TelegramBotController) uploadDocument(ctx context.Context, chatID int64, file domain.DownloadFile) error {
	input, err := os.Open(file.Path)
	if err != nil {
		return &botDeliveryError{Reason: "The original file could not be opened. Check that the Eagle drive is connected and readable.", Certain: true}
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != file.Size || !info.ModTime().Equal(file.ModifiedAt) {
		return &botDeliveryError{Reason: "The file changed or is unreadable. Check available files again.", Certain: true}
	}
	if err := ctx.Err(); err != nil {
		return &botDeliveryError{Reason: "File access timed out. Check the Eagle drive.", Certain: true}
	}

	// Buffer only multipart headers, not the media. A known Content-Length also
	// avoids chunked uploads being rejected by proxies or the Telegram endpoint.
	var header bytes.Buffer
	writer := multipart.NewWriter(&header)
	_ = writer.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	p := b.panel(chatID)
	p.mu.Lock()
	controlID := p.record.MessageID
	p.mu.Unlock()
	if controlID != 0 {
		reply, _ := json.Marshal(map[string]interface{}{"message_id": controlID, "allow_sending_without_reply": true})
		_ = writer.WriteField("reply_parameters", string(reply))
	}
	_ = writer.WriteField("caption", truncateText(file.Name, 250))
	if _, err := writer.CreateFormFile("document", file.Name); err != nil {
		return &botDeliveryError{Reason: "The file upload could not be prepared.", Certain: true}
	}
	prefix := append([]byte(nil), header.Bytes()...)
	header.Reset()
	_ = writer.Close()
	suffix := header.Bytes()
	body := io.MultiReader(bytes.NewReader(prefix), io.LimitReader(input, info.Size()), bytes.NewReader(suffix))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL("sendDocument"), body)
	if err != nil {
		return &botDeliveryError{Reason: "The file upload could not be prepared.", Certain: true}
	}
	req.ContentLength = int64(len(prefix)+len(suffix)) + info.Size()
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := b.client.Do(req)
	if err != nil {
		// net/url errors embed the bot-token URL. Never return or log them raw.
		return &botDeliveryError{Reason: "The connection to Telegram failed or file reading stopped. Check the network and Eagle drive."}
	}
	defer resp.Body.Close()
	err = parseTelegramDeliveryResponse(resp)
	if failure, ok := err.(*botDeliveryError); ok && b.config.TelegramBotToken != "" {
		failure.Reason = strings.ReplaceAll(failure.Reason, b.config.TelegramBotToken, "[redacted]")
	}
	return err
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

// ExtractURLs returns the distinct http(s) links in text, without trailing
// punctuation, in order of appearance.
func ExtractURLs(text string) []string {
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
	for _, rawURL := range ExtractURLs(message.Text) {
		add(rawURL)
	}
	for _, rawURL := range ExtractURLs(message.Caption) {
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

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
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
		return "Queued"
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

func botCommands() []telegramBotCommand {
	return []telegramBotCommand{
		{Command: "tasks", Description: "Browse and search download history"},
		{Command: "active", Description: "See active downloads"},
		{Command: "files", Description: "Find saved files and their locations"},
		{Command: "search", Description: "Search by caption, source link or task ID"},
		{Command: "add", Description: "Download a post or account link"},
		{Command: "status", Description: "Open a task by ID"},
		{Command: "send", Description: "Send files for a task"},
		{Command: "help", Description: "How to use your download center"},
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
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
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
