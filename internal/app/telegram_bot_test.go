package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/yourusername/x-extract-go/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type telegramAPICall struct {
	Method  string
	Payload map[string]interface{}
}

func TestExtractURLsTrimsPunctuationAndDedupes(t *testing.T) {
	urls := extractURLs("Look https://x.com/a/status/1, and https://x.com/a/status/1. plus https://example.com/path)")

	require.Equal(t, []string{
		"https://x.com/a/status/1",
		"https://example.com/path",
	}, urls)
}

func TestSelectDownloadFiles(t *testing.T) {
	files := []domain.DownloadFile{
		{ID: "0", Name: "a.mp4"},
		{ID: "1", Name: "b.jpg"},
	}

	require.Equal(t, files, selectDownloadFiles(files, nil))
	require.Equal(t, []domain.DownloadFile{{ID: "1", Name: "b.jpg"}}, selectDownloadFiles(files, []string{"1"}))
	require.Empty(t, selectDownloadFiles(files, []string{"3"}))
}

func TestTelegramMessageWithBareLinkQueuesDownload(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)

	err := bot.handleMessage(context.Background(), telegramMessage{
		Chat: telegramChat{ID: 1234},
		Text: "https://x.com/user/status/123",
	})

	require.NoError(t, err)
	require.Len(t, repo.downloads, 1)
	require.Equal(t, "https://x.com/user/status/123", repo.downloads[0].URL)
	require.Equal(t, domain.PlatformX, repo.downloads[0].Platform)
}

func TestTelegramAddCommandQueuesDownload(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)

	err := bot.handleMessage(context.Background(), telegramMessage{
		Chat: telegramChat{ID: 1234},
		Text: "/add https://x.com/user/status/456",
	})

	require.NoError(t, err)
	require.Len(t, repo.downloads, 1)
	require.Equal(t, "https://x.com/user/status/456", repo.downloads[0].URL)
	require.Equal(t, domain.PlatformX, repo.downloads[0].Platform)
}

func TestTelegramTextLinkEntityQueuesDownload(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)

	err := bot.handleMessage(context.Background(), telegramMessage{
		Chat: telegramChat{ID: 1234},
		Text: "View post",
		Entities: []telegramMessageEntity{
			{Type: "text_link", Offset: 0, Length: 9, URL: "https://twitter.com/user/status/789"},
		},
	})

	require.NoError(t, err)
	require.Len(t, repo.downloads, 1)
	require.Equal(t, "https://twitter.com/user/status/789", repo.downloads[0].URL)
	require.Equal(t, domain.PlatformX, repo.downloads[0].Platform)
}

func TestTelegramCaptionTextLinkEntityQueuesInstagramDownload(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)

	err := bot.handleMessage(context.Background(), telegramMessage{
		Chat:    telegramChat{ID: 1234},
		Caption: "View on Instagram",
		CaptionEntities: []telegramMessageEntity{
			{Type: "text_link", Offset: 0, Length: 17, URL: "https://www.instagram.com/p/ABC123/"},
		},
	})

	require.NoError(t, err)
	require.Len(t, repo.downloads, 1)
	require.Equal(t, "https://www.instagram.com/p/ABC123/", repo.downloads[0].URL)
	require.Equal(t, domain.PlatformInstagram, repo.downloads[0].Platform)
}

func TestTelegramMessageWithOtherSocialLinkQueuesGalleryDownload(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)

	err := bot.handleMessage(context.Background(), telegramMessage{
		Chat: telegramChat{ID: 1234},
		Text: "https://reddit.com/r/pics/comments/abc",
	})

	require.NoError(t, err)
	require.Len(t, repo.downloads, 1)
	require.Equal(t, "https://reddit.com/r/pics/comments/abc", repo.downloads[0].URL)
	require.Equal(t, domain.PlatformGallery, repo.downloads[0].Platform)
}

func TestTelegramEntitySubstringUsesUTF16Offsets(t *testing.T) {
	text := "🔥 https://x.com/user/status/123"

	require.Equal(t, "https://x.com/user/status/123", telegramEntitySubstring(text, 3, 29))
}

func TestTelegramStatusShowsTaskListWithButtons(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)
	calls := recordTelegramAPICalls(bot)

	createdAt := time.Date(2026, 6, 29, 18, 50, 0, 0, time.Local)
	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.ID = "task1234"
	download.CreatedAt = createdAt
	download.Status = domain.StatusProcessing
	download.Metadata = `{"title":"A clean dashboard-style task","description":"Post text preview","uploader":"fitness_ruby"}`
	repo.downloads = append(repo.downloads, download)

	err := bot.handleMessage(context.Background(), telegramMessage{
		Chat: telegramChat{ID: 1234},
		Text: "/status",
	})

	require.NoError(t, err)
	sendMessage := lastTelegramCall(t, *calls, "sendMessage")
	require.Equal(t, "HTML", sendMessage.Payload["parse_mode"])
	require.Contains(t, sendMessage.Payload["text"], "🔵 <b>Downloading</b>")
	require.Contains(t, sendMessage.Payload["text"], "<b>fitness_ruby - Post text preview</b>")
	require.Contains(t, sendMessage.Payload["text"], "Account: fitness_ruby")
	require.Contains(t, sendMessage.Payload["text"], "Added: 2026-06-29 18:50")
	require.Contains(t, sendMessage.Payload["text"], `Link: <a href="https://x.com/user/status/123">x.com/user/status/123</a>`)
	require.Equal(t, "task:task1234", inlineButtonCallback(t, sendMessage.Payload, 0, 0))
}

func TestTelegramTaskCallbackShowsFileButtons(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)
	calls := recordTelegramAPICalls(bot)

	filePath := writeTestDownloadFile(t, "clip.mp4")
	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.ID = "done1234"
	download.MarkCompleted(filePath)
	download.Metadata = `{"title":"Downloaded training clip","description":"Longer post body","uploader":"fitness_ruby"}`
	repo.downloads = append(repo.downloads, download)
	bot.fileManifest = NewFileManifestService(filepath.Dir(filePath), filepath.Dir(filePath))

	err := bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "callback-1",
		Message: &telegramMessage{Chat: telegramChat{ID: 1234}},
		Data:    "task:done1234",
	})

	require.NoError(t, err)
	require.Equal(t, "answerCallbackQuery", (*calls)[0].Method)
	sendMessage := lastTelegramCall(t, *calls, "sendMessage")
	require.Equal(t, "HTML", sendMessage.Payload["parse_mode"])
	require.Contains(t, sendMessage.Payload["text"], "✅ <b>Completed</b>")
	require.Contains(t, sendMessage.Payload["text"], "ID: <code>done1234</code>")
	require.Contains(t, sendMessage.Payload["text"], "Task: <b>fitness_ruby - Longer post body</b>")
	require.Contains(t, sendMessage.Payload["text"], "Account: fitness_ruby")
	require.Contains(t, sendMessage.Payload["text"], "<b>Files</b>")
	require.Contains(t, sendMessage.Payload["text"], "clip.mp4")
	require.Equal(t, "send:done1234:0", inlineButtonCallback(t, sendMessage.Payload, 0, 0))
}

func TestTelegramSendFileCallbackSendsDocument(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)
	calls := recordTelegramAPICalls(bot)

	filePath := writeTestDownloadFile(t, "clip.mp4")
	download := domain.NewDownload("https://x.com/user/status/123", domain.PlatformX, domain.ModeDefault)
	download.ID = "done1234"
	download.MarkCompleted(filePath)
	repo.downloads = append(repo.downloads, download)
	bot.fileManifest = NewFileManifestService(filepath.Dir(filePath), filepath.Dir(filePath))

	err := bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "callback-2",
		Message: &telegramMessage{Chat: telegramChat{ID: 1234}},
		Data:    "send:done1234:0",
	})

	require.NoError(t, err)
	require.Equal(t, "answerCallbackQuery", (*calls)[0].Method)
	require.NotNil(t, findTelegramCall(*calls, "sendDocument"))
	sendMessage := lastTelegramCall(t, *calls, "sendMessage")
	require.Contains(t, sendMessage.Payload["text"], "Sent 1 file(s) for done1234.")
}

func TestTelegramStatusNotificationIncludesTaskName(t *testing.T) {
	download := domain.NewDownload("https://x.com/by_6kin/status/2071920629859991627?s=52", domain.PlatformGallery, domain.ModeDefault)
	download.ID = "66a02112"
	download.Status = domain.StatusCompleted
	download.Metadata = `{
		"title":"HMDw09NWEAIxNTQ",
		"description":"学校の屋上は不良の溜まり場\n『てめぇ何見てんだよ💢』",
		"url":"https://x.com/by_6kin/status/2071920629859991627?s=52",
		"webpage_url":"https://x.com/by_6kin/status/2071920629859991627?s=52"
	}`

	message := formatStatusNotification(download)

	require.Contains(t, message, "✅ 66a02112 completed")
	require.Contains(t, message, "Task: by_6kin - 学校の屋上は不良の溜まり場")
	require.Contains(t, message, "Account: by_6kin")
	require.Contains(t, message, "Use /files 66a02112 or /send 66a02112")
}

func TestTelegramTaskSummaryPrefersAccountAndPostText(t *testing.T) {
	download := domain.NewDownload("https://x.com/by_6kin/status/2071920629859991627?s=52", domain.PlatformGallery, domain.ModeDefault)
	download.Metadata = `{"title":"HMDw09NWEAIxNTQ","description":"学校の屋上は不良の溜まり場\n『てめぇ何見てんだよ💢』"}`

	summary := newTelegramTaskSummary(download)

	require.Equal(t, "by_6kin", summary.Account)
	require.Equal(t, "by_6kin - 学校の屋上は不良の溜まり場\n『てめぇ何見てんだよ💢』", summary.Name)
}

func TestTelegramDispatchDoesNotBlockSubsequentUpdates(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)

	firstSendStarted := make(chan struct{})
	unblockFirstSend := make(chan struct{})
	var sendCount int32
	bot.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:] == "sendMessage" &&
				atomic.AddInt32(&sendCount, 1) == 1 {
				close(firstSendStarted)
				<-unblockFirstSend
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Header:     make(http.Header),
				Request:    req,
			}, nil
		}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bot.dispatchUpdate(ctx, telegramUpdate{
		UpdateID: 1,
		Message:  &telegramMessage{Chat: telegramChat{ID: 1234}},
	})

	select {
	case <-firstSendStarted:
	case <-time.After(time.Second):
		t.Fatal("first Telegram update did not start sending")
	}

	bot.dispatchUpdate(ctx, telegramUpdate{
		UpdateID: 2,
		Message: &telegramMessage{
			Chat: telegramChat{ID: 1234},
			Text: "https://x.com/user/status/999",
		},
	})

	require.Eventually(t, func() bool {
		return len(repo.downloads) == 1
	}, time.Second, 10*time.Millisecond)
	close(unblockFirstSend)
}

func TestTelegramSetBotCommands(t *testing.T) {
	repo := newMockRepo()
	bot := newTestTelegramBot(t, repo)
	calls := recordTelegramAPICalls(bot)

	err := bot.setBotCommands(context.Background())

	require.NoError(t, err)
	setCommands := lastTelegramCall(t, *calls, "setMyCommands")
	commands, ok := setCommands.Payload["commands"].([]interface{})
	require.True(t, ok)
	require.Contains(t, telegramCommandNames(commands), "status")
	require.Contains(t, telegramCommandNames(commands), "add")
}

func newTestTelegramBot(t *testing.T, repo *mockRepo) *TelegramBotController {
	t.Helper()

	config := &domain.RemoteConfig{
		TelegramBotToken:       "test-token",
		TelegramAllowedChatIDs: []int64{1234},
	}
	bot, err := NewTelegramBotController(config, newTestQueueManager(repo), nil, nil, zap.NewNop())
	require.NoError(t, err)

	bot.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Header:     make(http.Header),
				Request:    req,
			}, nil
		}),
	}
	return bot
}

func recordTelegramAPICalls(bot *TelegramBotController) *[]telegramAPICall {
	var calls []telegramAPICall
	bot.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(req.Body)
			method := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
			call := telegramAPICall{Method: method}
			if strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
				_ = json.Unmarshal(body, &call.Payload)
			}
			calls = append(calls, call)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Header:     make(http.Header),
				Request:    req,
			}, nil
		}),
	}
	return &calls
}

func lastTelegramCall(t *testing.T, calls []telegramAPICall, method string) telegramAPICall {
	t.Helper()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Method == method {
			return calls[i]
		}
	}
	t.Fatalf("telegram method %s was not called", method)
	return telegramAPICall{}
}

func findTelegramCall(calls []telegramAPICall, method string) *telegramAPICall {
	for i := range calls {
		if calls[i].Method == method {
			return &calls[i]
		}
	}
	return nil
}

func inlineButtonCallback(t *testing.T, payload map[string]interface{}, row int, column int) string {
	t.Helper()
	replyMarkup, ok := payload["reply_markup"].(map[string]interface{})
	require.True(t, ok)
	keyboard, ok := replyMarkup["inline_keyboard"].([]interface{})
	require.True(t, ok)
	rowData, ok := keyboard[row].([]interface{})
	require.True(t, ok)
	button, ok := rowData[column].(map[string]interface{})
	require.True(t, ok)
	callbackData, ok := button["callback_data"].(string)
	require.True(t, ok)
	return callbackData
}

func writeTestDownloadFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte("test file"), 0644))
	return path
}

func telegramCommandNames(commands []interface{}) []string {
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		data, ok := command.(map[string]interface{})
		if !ok {
			continue
		}
		name, ok := data["command"].(string)
		if ok {
			names = append(names, name)
		}
	}
	return names
}
