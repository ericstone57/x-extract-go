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

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/pkg/logger"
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
	urls := ExtractURLs("Look https://x.com/a/status/1, and https://x.com/a/status/1. plus https://example.com/path)")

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

func TestTelegramTaskSummaryUsesFirstContentLine(t *testing.T) {
	d := domain.NewDownload("https://x.com/example/status/1", domain.PlatformX, domain.ModeDefault)
	d.Metadata = `{"title":"generated", "description":"First line\nLonger body"}`
	require.Equal(t, "First line", conciseTaskName(d))
}

func TestTelegramDispatchDoesNotBlockSubsequentUpdates(t *testing.T) {
	bot, repo := newPersistentBot(t)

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
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":77}}`)),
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
		page, err := repo.QueryTasks(domain.CatalogQuery{})
		return err == nil && page.Total == 1
	}, time.Second, 10*time.Millisecond)
	close(unblockFirstSend)
	require.Eventually(t, func() bool { return atomic.LoadInt32(&sendCount) >= 1 }, time.Second, 10*time.Millisecond)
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
	bot, err := NewTelegramBotController(config, newTestQueueManager(repo), nil, nil, nil, logger.Nop())
	require.NoError(t, err)

	bot.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":77}}`)),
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
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":77}}`)),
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
