package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
			if update.Message == nil {
				continue
			}
			if err := b.handleMessage(ctx, *update.Message); err != nil {
				b.logger.Warn("Telegram message handling failed", zap.Error(err))
			}
		}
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

	return b.addLinksFromText(ctx, chatID, text)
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

func (b *TelegramBotController) addLinksFromText(ctx context.Context, chatID int64, text string) error {
	urls := extractURLs(text)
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
	return b.sendMessage(ctx, chatID, strings.Join(lines, "\n"))
}

func (b *TelegramBotController) sendDownloadStatus(ctx context.Context, chatID int64, id string) error {
	download, err := b.queueMgr.GetDownload(id)
	if err != nil {
		return b.sendMessage(ctx, chatID, "Download not found.")
	}
	return b.sendMessage(ctx, chatID, formatDownloadDetail(download))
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
	return b.sendMessage(ctx, chatID, strings.Join(lines, "\n"))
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
	if err != nil {
		return nil, nil, fmt.Errorf("download not found")
	}
	if download.Status != domain.StatusCompleted {
		return nil, nil, fmt.Errorf("download %s is %s, not completed", download.ID, download.Status)
	}
	files, err := b.fileManifest.Build(download)
	if err != nil {
		return nil, nil, err
	}
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("no downloaded files found for %s", download.ID)
	}
	return download, files, nil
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
	values.Set("allowed_updates", `["message"]`)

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
	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    truncateTelegramMessage(text),
	}
	data, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL("sendMessage"), bytes.NewReader(data))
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
	switch download.Status {
	case domain.StatusCompleted:
		return fmt.Sprintf("Completed %s\n%s\nUse /files %s or /send %s", download.ID, download.URL, download.ID, download.ID)
	case domain.StatusFailed:
		return fmt.Sprintf("Failed %s\n%s\n%s", download.ID, download.URL, download.ErrorMessage)
	case domain.StatusCancelled:
		return fmt.Sprintf("Cancelled %s\n%s", download.ID, download.URL)
	default:
		return formatDownloadLine(download)
	}
}

func formatDownloadLine(download *domain.Download) string {
	return fmt.Sprintf("%s [%s] %s\n%s", download.ID, download.Status, download.Platform, download.URL)
}

func formatDownloadDetail(download *domain.Download) string {
	lines := []string{
		fmt.Sprintf("ID: %s", download.ID),
		fmt.Sprintf("Status: %s", download.Status),
		fmt.Sprintf("Platform: %s", download.Platform),
		fmt.Sprintf("URL: %s", download.URL),
	}
	if download.ErrorMessage != "" {
		lines = append(lines, fmt.Sprintf("Error: %s", download.ErrorMessage))
	}
	if download.FilePath != "" {
		lines = append(lines, fmt.Sprintf("File: %s", download.FilePath))
	}
	if download.Status == domain.StatusCompleted {
		lines = append(lines, fmt.Sprintf("Use /files %s or /send %s", download.ID, download.ID))
	}
	return strings.Join(lines, "\n")
}

func helpMessage() string {
	return strings.Join([]string{
		"X-Extract remote bot",
		"",
		"Forward a social post or send a link to queue it.",
		"",
		"/add <url> - queue a link",
		"/crawl <account_url> - queue an account/timeline URL",
		"/status - show queue status",
		"/status <id> - show one task",
		"/files <id> - list downloaded files",
		"/send <id> [file_id ...] - send files here",
		"/cancel <id> - cancel a task",
		"/retry <id> - retry a failed/cancelled task",
	}, "\n")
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
	UpdateID int64            `json:"update_id"`
	Message  *telegramMessage `json:"message"`
}

type telegramMessage struct {
	MessageID int64        `json:"message_id"`
	Chat      telegramChat `json:"chat"`
	Text      string       `json:"text"`
	Caption   string       `json:"caption"`
}

type telegramChat struct {
	ID int64 `json:"id"`
}
