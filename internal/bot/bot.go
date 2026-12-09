package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/internal/infrastructure/telegrambot"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

var urlPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

const (
	eventDebounceDelay   = 2 * time.Second
	progressPollInterval = 5 * time.Second
	cardRetention        = 30 * 24 * time.Hour
	maxLinksPerMessage   = 20
	maxBulkSendFiles     = 20
)

// Store is the persistence the Telegram bot needs for per-task status cards
// and quick history lookups (/recent, /find).
type Store interface {
	domain.TelegramMessageRepository
	domain.CatalogRepository
}

// Controller turns Telegram messages and stateless inline-button callbacks into
// queue operations, live per-task status cards, and quick media/file grabs.
type Controller struct {
	config         *domain.RemoteConfig
	queueMgr       *app.QueueManager
	downloadMgr    *app.DownloadManager
	fileManifest   *app.FileManifestService
	logReader      *logger.LogReader
	store          Store
	events         *events.Bus
	logger         *slog.Logger
	client         *http.Client
	allowedChats   map[int64]bool
	primaryChatID  int64
	cardLocks      sync.Map // "chatID:messageID" -> *sync.Mutex
	sendingTasks   sync.Map // "chatID:taskID" -> struct{}
	notifiedStatus sync.Map // taskID -> domain.DownloadStatus (for external alerts)
	uploadSlot     chan struct{}
	handlerWg      sync.WaitGroup
	offset         int64
}

// NewController creates a Telegram inbox, notifier, and quick-grab bot.
func NewController(
	config *domain.RemoteConfig,
	queueMgr *app.QueueManager,
	downloadMgr *app.DownloadManager,
	fileManifest *app.FileManifestService,
	store Store,
	bus *events.Bus,
	log *slog.Logger,
) (*Controller, error) {
	allowedChats := make(map[int64]bool)
	var primaryChatID int64

	if strings.TrimSpace(config.TelegramChatID) != "" {
		chatID, err := strconv.ParseInt(strings.TrimSpace(config.TelegramChatID), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse telegram_chat_id: %w", err)
		}
		allowedChats[chatID] = true
		primaryChatID = chatID
	}
	for _, chatID := range config.TelegramAllowedChatIDs {
		allowedChats[chatID] = true
		if primaryChatID == 0 {
			primaryChatID = chatID
		}
	}
	if len(allowedChats) == 0 {
		return nil, fmt.Errorf("telegram bot requires at least one allowed chat ID")
	}

	return &Controller{
		config:        config,
		queueMgr:      queueMgr,
		downloadMgr:   downloadMgr,
		fileManifest:  fileManifest,
		store:         store,
		events:        bus,
		logger:        log,
		client:        &http.Client{Timeout: 5 * time.Minute},
		allowedChats:  allowedChats,
		primaryChatID: primaryChatID,
		uploadSlot:    make(chan struct{}, 1),
	}, nil
}

// SetLogReader enables live download progress lines on active task cards.
func (b *Controller) SetLogReader(reader *logger.LogReader) {
	b.logReader = reader
}

// Run starts Telegram long polling and live task-card updates.
// It waits for in-flight update handlers to finish before returning.
func (b *Controller) Run(ctx context.Context) error {
	defer b.handlerWg.Wait()
	b.logger.Info("Starting Telegram bot")
	if err := b.setBotCommands(ctx); err != nil {
		b.logger.Warn("Telegram setMyCommands failed", slog.Any("error", err))
	}
	if b.store != nil {
		_ = b.store.PruneTaskMessages(time.Now().Add(-cardRetention))
	}

	notifyCtx, notifyCancel := context.WithCancel(ctx)
	defer notifyCancel()
	if b.events != nil {
		b.handlerWg.Add(1)
		go func() {
			defer b.handlerWg.Done()
			b.followTaskEvents(notifyCtx)
		}()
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

func (b *Controller) dispatchUpdate(ctx context.Context, update telegramUpdate) {
	b.handlerWg.Add(1)
	go func() {
		defer b.handlerWg.Done()
		handlerCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		b.handleUpdate(handlerCtx, update)
	}()
}

func (b *Controller) handleUpdate(ctx context.Context, update telegramUpdate) {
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

func (b *Controller) handleMessage(ctx context.Context, message telegramMessage) error {
	if !b.allowedChats[message.Chat.ID] {
		return nil
	}
	text := strings.TrimSpace(firstNonEmpty(message.Text, message.Caption))
	if strings.HasPrefix(text, "/") {
		return b.handleCommand(ctx, message.Chat.ID, message.MessageID, text)
	}
	if urls := extractMessageURLs(message); len(urls) > 0 {
		return b.addLinks(ctx, message.Chat.ID, message.MessageID, urls)
	}
	if text == "" {
		return nil
	}
	return b.sendSimpleText(ctx, message.Chat.ID, message.MessageID,
		"Send or forward a link to download it, or use <code>/find keyword</code> to grab a past file.")
}

func (b *Controller) handleCommand(ctx context.Context, chatID, replyToID int64, text string) error {
	if !b.allowedChats[chatID] {
		return nil
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	command := strings.ToLower(strings.SplitN(fields[0], "@", 2)[0])
	args := fields[1:]
	query := strings.TrimSpace(strings.Join(args, " "))

	switch command {
	case "/start", "/help":
		return b.sendHelp(ctx, chatID, replyToID)
	case "/add", "/link", "/crawl":
		urls := domain.ExtractURLs(query)
		return b.addLinks(ctx, chatID, replyToID, urls)
	case "/queue", "/active", "/status":
		if len(args) > 0 {
			if d, err := b.queueMgr.GetDownload(args[0]); err == nil && d != nil {
				_, err := b.sendTaskCard(ctx, chatID, replyToID, d, false)
				return err
			}
		}
		return b.sendQueueSnapshot(ctx, chatID, replyToID)
	case "/recent", "/tasks":
		return b.sendRecentList(ctx, chatID, replyToID)
	case "/find", "/search", "/files":
		if query == "" {
			return b.sendSimpleText(ctx, chatID, replyToID, "Usage: <code>/find keyword</code> — search by caption, author, URL, or filename.")
		}
		return b.sendSearchList(ctx, chatID, replyToID, query)
	case "/send":
		if len(args) == 0 {
			return b.sendSimpleText(ctx, chatID, replyToID, "Usage: <code>/send task-id</code> — or tap <b>Media</b> / <b>Original</b> on any task card.")
		}
		return b.sendTaskMedia(ctx, chatID, replyToID, args[0], sendModeMedia, -1)
	case "/cancel", "/retry":
		if len(args) == 0 {
			return b.sendQueueSnapshot(ctx, chatID, replyToID)
		}
		return b.runTaskActionCommand(ctx, chatID, replyToID, args[0], strings.TrimPrefix(command, "/"))
	default:
		return b.sendSimpleText(ctx, chatID, replyToID, "Unknown command. Send a link to download, or /help for commands.")
	}
}

func (b *Controller) addLinks(ctx context.Context, chatID, replyToID int64, urls []string) error {
	if len(urls) == 0 {
		return b.sendSimpleText(ctx, chatID, replyToID, "Paste or forward a link to download it.")
	}
	if len(urls) > maxLinksPerMessage {
		return b.sendSimpleText(ctx, chatID, replyToID, fmt.Sprintf("Please send up to %d links at a time. Nothing was added.", maxLinksPerMessage))
	}

	var tasks []*domain.Download
	var warnings []string
	for _, rawURL := range urls {
		d, err := b.queueMgr.Submit(app.SubmitRequest{URL: rawURL})
		if errors.Is(err, app.ErrInvalidLink) {
			warnings = append(warnings, "Unsupported link: "+truncateText(rawURL, 100))
			continue
		}
		if err != nil {
			warnings = append(warnings, "Could not add link: "+truncateText(err.Error(), 140))
			continue
		}
		tasks = append(tasks, d)
	}

	if len(tasks) == 0 {
		return b.sendSimpleText(ctx, chatID, replyToID, htmlEscape(strings.Join(warnings, "\n")))
	}
	if len(tasks) == 1 {
		_, err := b.sendTaskCard(ctx, chatID, replyToID, tasks[0], false)
		return err
	}
	return b.sendBatchCard(ctx, chatID, replyToID, tasks, warnings)
}

// followTaskEvents updates tracked Telegram cards when tasks change, polls live
// progress for actively downloading tasks, and pushes alerts for external tasks.
func (b *Controller) followTaskEvents(ctx context.Context) {
	ch, stop := b.events.Subscribe(64)
	defer stop()

	pending := make(map[string]struct{})
	var due <-chan time.Time
	progressTicker := time.NewTicker(progressPollInterval)
	defer progressTicker.Stop()
	pruneTicker := time.NewTicker(24 * time.Hour)
	defer pruneTicker.Stop()

	flush := func() {
		if len(pending) == 0 {
			return
		}
		ids := make([]string, 0, len(pending))
		for id := range pending {
			ids = append(ids, id)
		}
		pending = make(map[string]struct{})
		for _, id := range ids {
			b.handleTaskChanged(ctx, id)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			if evt.TaskID == "" || evt.Kind != events.TaskChanged {
				continue
			}
			// Terminal transitions flush quickly; intermediate ones coalesce.
			pending[evt.TaskID] = struct{}{}
			if evt.Status == domain.StatusCompleted || evt.Status == domain.StatusFailed || evt.Status == domain.StatusCancelled {
				due = time.After(300 * time.Millisecond)
			} else if due == nil {
				due = time.After(eventDebounceDelay)
			}
		case <-due:
			due = nil
			flush()
		case <-progressTicker.C:
			b.refreshProcessingProgress(ctx)
		case <-pruneTicker.C:
			if b.store != nil {
				_ = b.store.PruneTaskMessages(time.Now().Add(-cardRetention))
			}
		}
	}
}

func (b *Controller) handleTaskChanged(ctx context.Context, taskID string) {
	d, err := b.queueMgr.GetDownload(taskID)
	if err != nil || d == nil {
		return
	}

	var tracked []domain.TelegramTaskMessage
	if b.store != nil {
		tracked, err = b.store.FindTaskMessages(taskID)
		if err != nil {
			b.logger.Debug("Lookup Telegram task messages failed", slog.String("task_id", taskID), slog.Any("error", err))
		}
	}

	if len(tracked) > 0 {
		for _, rec := range tracked {
			if err := b.editTrackedCard(ctx, rec, d); err != nil {
				b.logger.Debug("Telegram task card edit failed", slog.String("task_id", taskID), slog.Any("error", err))
			}
		}
		return
	}

	// Task was submitted outside Telegram (iOS Shortcut, Chrome extension, Relay, CLI).
	b.maybeNotifyExternalTask(ctx, d)
}

func (b *Controller) maybeNotifyExternalTask(ctx context.Context, d *domain.Download) {
	if b.primaryChatID == 0 {
		return
	}
	mode := b.notifyMode()
	if mode == "off" {
		return
	}

	var silent bool
	switch d.Status {
	case domain.StatusFailed:
		silent = false
	case domain.StatusCompleted:
		if mode != "all" {
			return
		}
		silent = true
	default:
		return
	}

	if prev, ok := b.notifiedStatus.Load(d.ID); ok && prev == d.Status {
		return
	}
	b.notifiedStatus.Store(d.ID, d.Status)

	if _, err := b.sendTaskCard(ctx, b.primaryChatID, 0, d, silent); err != nil {
		b.logger.Debug("Telegram external task notification failed", slog.String("task_id", d.ID), slog.Any("error", err))
	}
}

func (b *Controller) notifyMode() string {
	if b.config == nil || strings.TrimSpace(b.config.TelegramNotify) == "" {
		return "all"
	}
	return strings.ToLower(strings.TrimSpace(b.config.TelegramNotify))
}

func (b *Controller) refreshProcessingProgress(ctx context.Context) {
	if b.logReader == nil || b.store == nil {
		return
	}
	active, err := b.queueMgr.ListDownloads(domain.DownloadFilter{Status: domain.StatusProcessing})
	if err != nil || len(active) == 0 {
		return
	}
	for _, d := range active {
		tracked, err := b.store.FindTaskMessages(d.ID)
		if err != nil || len(tracked) == 0 {
			continue
		}
		for _, rec := range tracked {
			if rec.BatchTaskIDs != "" {
				continue
			}
			_ = b.editTrackedCard(ctx, rec, d)
		}
	}
}

func (b *Controller) completedFiles(ctx context.Context, id string) (*domain.Download, []domain.DownloadFile, error) {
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

func (b *Controller) downloadFiles(ctx context.Context, download *domain.Download) ([]domain.DownloadFile, error) {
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

func (b *Controller) botAPI() *telegrambot.Client {
	return telegrambot.NewClient(b.config.TelegramBotToken, b.client)
}

func (b *Controller) getUpdates(ctx context.Context) ([]telegramUpdate, error) {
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

	var updates []telegramUpdate
	if err := b.botAPI().Get(ctx, "getUpdates", values, &updates); err != nil {
		return nil, fmt.Errorf("telegram getUpdates failed: %w", err)
	}
	return updates, nil
}

func (b *Controller) answerCallbackQuery(ctx context.Context, callbackID string, text string, showAlert bool) error {
	payload := map[string]interface{}{
		"callback_query_id": callbackID,
		"text":              text,
		"show_alert":        showAlert,
	}
	return b.botAPI().CallJSON(ctx, "answerCallbackQuery", payload, nil)
}

func (b *Controller) setBotCommands(ctx context.Context) error {
	payload := map[string]interface{}{
		"commands": botCommands(),
	}
	return b.botAPI().CallJSON(ctx, "setMyCommands", payload, nil)
}

func (b *Controller) callMessageAPI(ctx context.Context, method string, payload map[string]interface{}) (int64, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var msg struct {
		ID int64 `json:"message_id"`
	}
	if err := b.botAPI().CallJSON(callCtx, method, payload, &msg); err != nil {
		var apiErr *telegrambot.APIError
		if errors.As(err, &apiErr) {
			if apiErr.Code == 0 && apiErr.Description == "unreadable response" {
				return 0, fmt.Errorf("Telegram returned an unreadable response")
			}
			return 0, &telegramAPIError{Code: apiErr.Code, Description: apiErr.Description}
		}
		return 0, fmt.Errorf("Telegram request could not be completed")
	}
	return msg.ID, nil
}

func (b *Controller) cardMutex(chatID, messageID int64) *sync.Mutex {
	key := fmt.Sprintf("%d:%d", chatID, messageID)
	mu, _ := b.cardLocks.LoadOrStore(key, &sync.Mutex{})
	return mu.(*sync.Mutex)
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
	for _, rawURL := range domain.ExtractURLs(message.Text) {
		add(rawURL)
	}
	for _, rawURL := range domain.ExtractURLs(message.Caption) {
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
	return domain.SelectFiles(files, ids)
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
		return "Done"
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
		return "X"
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
		{Command: "queue", Description: "Active and failed downloads"},
		{Command: "recent", Description: "Recent downloads to grab files from"},
		{Command: "find", Description: "Find a past download by keyword or URL"},
		{Command: "help", Description: "How to use this bot"},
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

type telegramAPIError struct {
	Code        int
	Description string
}

func (e *telegramAPIError) Error() string {
	return fmt.Sprintf("Telegram %d: %s", e.Code, e.Description)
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
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Uploader    string   `json:"uploader"`
	UploaderID  string   `json:"uploader_id"`
	URL         string   `json:"url"`
	WebpageURL  string   `json:"webpage_url"`
	Files       []string `json:"files"`
}
