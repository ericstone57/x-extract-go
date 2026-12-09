package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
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

func newPersistentBot(t *testing.T) (*Controller, *infrastructure.SQLiteDownloadRepository) {
	t.Helper()
	dir := t.TempDir()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(dir, "queue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	cfg := domain.DefaultConfig()
	cfg.Download.BaseDir = dir
	sources := app.NewSources(cfg, nil, nil)
	dm := app.NewDownloadManager(repo, sources, &cfg.Download, logger.Nop())
	qm := app.NewQueueManager(repo, dm, sources, &domain.QueueConfig{}, nil, "", nil)
	b, err := NewController(&domain.RemoteConfig{
		TelegramBotToken:       "test-token",
		TelegramAllowedChatIDs: []int64{1234},
		TelegramNotify:         "all",
		SendMaxFileSize:        50 * 1024 * 1024,
	}, qm, dm, nil, repo, nil, logger.Nop())
	require.NoError(t, err)
	recordTelegramAPICalls(b)
	return b, repo
}

func recordTelegramAPICalls(bot *Controller) *[]telegramAPICall {
	var mu sync.Mutex
	var calls []telegramAPICall
	var nextMsgID int64 = 100
	bot.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(req.Body)
			method := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
			call := telegramAPICall{Method: method}
			if strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
				_ = json.Unmarshal(body, &call.Payload)
			}
			mu.Lock()
			calls = append(calls, call)
			id := nextMsgID
			if method == "sendMessage" {
				nextMsgID++
			}
			mu.Unlock()
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, id))),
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

func findTelegramCalls(calls []telegramAPICall, method string) []telegramAPICall {
	var out []telegramAPICall
	for _, c := range calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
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
		if name, ok := data["command"].(string); ok {
			names = append(names, name)
		}
	}
	return names
}

func TestExtractURLsTrimsPunctuationAndDedupes(t *testing.T) {
	urls := domain.ExtractURLs("Look https://x.com/a/status/1, and https://x.com/a/status/1. plus https://example.com/path)")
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

func TestTelegramMessageLinkRoutingAndEntities(t *testing.T) {
	t.Run("bare x.com link", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
			Chat: telegramChat{ID: 1234},
			Text: "https://x.com/user/status/123",
		}))
		downloads, err := repo.FindAll(domain.DownloadFilter{})
		require.NoError(t, err)
		require.Len(t, downloads, 1)
		require.Equal(t, "https://x.com/user/status/123", downloads[0].URL)
		require.Equal(t, domain.PlatformX, downloads[0].Platform)
	})

	t.Run("add command", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
			Chat: telegramChat{ID: 1234},
			Text: "/add https://x.com/user/status/456",
		}))
		downloads, err := repo.FindAll(domain.DownloadFilter{})
		require.NoError(t, err)
		require.Len(t, downloads, 1)
		require.Equal(t, "https://x.com/user/status/456", downloads[0].URL)
	})

	t.Run("text_link entity canonicalizes twitter.com", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
			Chat: telegramChat{ID: 1234},
			Text: "View post",
			Entities: []telegramMessageEntity{
				{Type: "text_link", Offset: 0, Length: 9, URL: "https://twitter.com/user/status/789"},
			},
		}))
		downloads, err := repo.FindAll(domain.DownloadFilter{})
		require.NoError(t, err)
		require.Len(t, downloads, 1)
		require.Equal(t, "https://x.com/user/status/789", downloads[0].URL)
		require.Equal(t, domain.PlatformX, downloads[0].Platform)
	})

	t.Run("caption text_link queues Instagram", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
			Chat:    telegramChat{ID: 1234},
			Caption: "View on Instagram",
			CaptionEntities: []telegramMessageEntity{
				{Type: "text_link", Offset: 0, Length: 17, URL: "https://www.instagram.com/p/ABC123/"},
			},
		}))
		downloads, err := repo.FindAll(domain.DownloadFilter{})
		require.NoError(t, err)
		require.Len(t, downloads, 1)
		require.Equal(t, "https://instagram.com/p/ABC123", downloads[0].URL)
		require.Equal(t, domain.PlatformInstagram, downloads[0].Platform)
	})

	t.Run("other social link routes to gallery", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
			Chat: telegramChat{ID: 1234},
			Text: "https://reddit.com/r/pics/comments/abc",
		}))
		downloads, err := repo.FindAll(domain.DownloadFilter{})
		require.NoError(t, err)
		require.Len(t, downloads, 1)
		require.Equal(t, domain.PlatformGallery, downloads[0].Platform)
	})

	t.Run("unauthorized chat is ignored", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		calls := recordTelegramAPICalls(bot)
		require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
			Chat: telegramChat{ID: 9999},
			Text: "https://x.com/user/status/111",
		}))
		require.Empty(t, *calls)
		downloads, err := repo.FindAll(domain.DownloadFilter{})
		require.NoError(t, err)
		require.Empty(t, downloads)
	})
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

func TestPerLinkCardsUpdateIndependentlyAndStayClickable(t *testing.T) {
	bot, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(bot)

	// Send two links back-to-back.
	require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
		MessageID: 1,
		Chat:      telegramChat{ID: 1234},
		Text:      "https://x.com/alice/status/101",
	}))
	require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
		MessageID: 2,
		Chat:      telegramChat{ID: 1234},
		Text:      "https://x.com/bob/status/202",
	}))

	sends := findTelegramCalls(*calls, "sendMessage")
	require.Len(t, sends, 2)

	downloads, err := repo.FindAll(domain.DownloadFilter{})
	require.NoError(t, err)
	require.Len(t, downloads, 2)

	var first, second *domain.Download
	for _, d := range downloads {
		if strings.Contains(d.URL, "alice") {
			first = d
		} else {
			second = d
		}
	}
	require.NotNil(t, first)
	require.NotNil(t, second)

	msg1, err := repo.FindTaskMessage(first.ID, 1234)
	require.NoError(t, err)
	require.NotNil(t, msg1)
	msg2, err := repo.FindTaskMessage(second.ID, 1234)
	require.NoError(t, err)
	require.NotNil(t, msg2)
	require.NotEqual(t, msg1.MessageID, msg2.MessageID)

	// Complete the FIRST link after the second link was sent: card 1 still updates!
	first.MarkCompleted("/tmp/clip.mp4")
	first.Metadata = `{"description":"Alice clip","files":["/tmp/clip.mp4"]}`
	first.Eagle = &domain.EagleTaskState{
		ImportStatus: domain.EagleImportImported,
		Items:        []domain.EagleTaskItem{{ItemID: "EAGLE123"}},
	}
	require.NoError(t, repo.Update(first))
	require.NoError(t, repo.UpdateEagleState(first.ID, first.Eagle))
	bot.config.EagleWebURL = "https://eagle.example.com"

	bot.handleTaskChanged(context.Background(), first.ID)

	edit := lastTelegramCall(t, *calls, "editMessageText")
	require.EqualValues(t, msg1.MessageID, edit.Payload["message_id"])
	require.Contains(t, edit.Payload["text"], "Alice clip")
	require.Contains(t, edit.Payload["text"], "Saved to Eagle")
	markupJSON, _ := json.Marshal(edit.Payload["reply_markup"])
	require.Contains(t, string(markupJSON), "t:"+first.ID+":m")
	require.Contains(t, string(markupJSON), "t:"+first.ID+":f")
	require.Contains(t, string(markupJSON), "https://eagle.example.com/?item=EAGLE123")

	// Cancel button on the SECOND card still works even after card 1 updated.
	require.NoError(t, bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "cb-cancel",
		Message: &telegramMessage{MessageID: msg2.MessageID, Chat: telegramChat{ID: 1234}},
		Data:    "t:" + second.ID + ":c",
	}))
	reloadedSecond, err := repo.FindByID(second.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusCancelled, reloadedSecond.Status)
}

func TestMediaButtonSendsAlbumAndOriginalSendsDocuments(t *testing.T) {
	bot, repo := newPersistentBot(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.jpg"), []byte("jpg1"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "2.mp4"), []byte("mp42"), 0600))
	bot.fileManifest = app.NewFileManifestService(dir, dir)

	d := domain.NewDownload("https://x.com/user/status/555", domain.PlatformX, domain.ModeDefault)
	d.MarkCompleted(dir)
	require.NoError(t, repo.Create(d))

	calls := recordTelegramAPICalls(bot)

	// Tap "▶ Media" -> sends 1 native sendMediaGroup album for photo + video.
	require.NoError(t, bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "cb-media",
		Message: &telegramMessage{MessageID: 50, Chat: telegramChat{ID: 1234}},
		Data:    "t:" + d.ID + ":m",
	}))
	require.Len(t, findTelegramCalls(*calls, "sendMediaGroup"), 1)
	require.Empty(t, findTelegramCalls(*calls, "sendDocument"))

	// Tap "📎 Original" -> sends 2 raw sendDocument uploads.
	require.NoError(t, bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "cb-orig",
		Message: &telegramMessage{MessageID: 50, Chat: telegramChat{ID: 1234}},
		Data:    "t:" + d.ID + ":f",
	}))
	require.Len(t, findTelegramCalls(*calls, "sendDocument"), 2)

	// Tap "📂 Pick" -> edits card to file picker, then pick #1 as media -> sendPhoto.
	require.NoError(t, bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "cb-pick",
		Message: &telegramMessage{MessageID: 50, Chat: telegramChat{ID: 1234}},
		Data:    "t:" + d.ID + ":p",
	}))
	picker := lastTelegramCall(t, *calls, "editMessageText")
	require.Contains(t, picker.Payload["text"], "Pick files")

	require.NoError(t, bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "cb-pick-0",
		Message: &telegramMessage{MessageID: 50, Chat: telegramChat{ID: 1234}},
		Data:    "t:" + d.ID + ":pm:0",
	}))
	require.Len(t, findTelegramCalls(*calls, "sendPhoto"), 1)
}

func TestExternalTaskNotificationsRespectNotifyMode(t *testing.T) {
	t.Run("all mode sends silent completion and audible failure", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		bot.config.TelegramNotify = "all"
		calls := recordTelegramAPICalls(bot)

		okTask := domain.NewDownload("https://x.com/ext/status/1", domain.PlatformX, domain.ModeDefault)
		okTask.MarkCompleted("/tmp/a.mp4")
		require.NoError(t, repo.Create(okTask))

		bot.handleTaskChanged(context.Background(), okTask.ID)
		sends := findTelegramCalls(*calls, "sendMessage")
		require.Len(t, sends, 1)
		require.Equal(t, true, sends[0].Payload["disable_notification"])
		require.Contains(t, sends[0].Payload["text"], "✅")

		// Subsequent update edits the same card instead of sending a second notification.
		okTask.Eagle = &domain.EagleTaskState{ImportStatus: domain.EagleImportImported}
		require.NoError(t, repo.UpdateEagleState(okTask.ID, okTask.Eagle))
		bot.handleTaskChanged(context.Background(), okTask.ID)
		require.Len(t, findTelegramCalls(*calls, "sendMessage"), 1)
		require.Len(t, findTelegramCalls(*calls, "editMessageText"), 1)

		failTask := domain.NewDownload("https://x.com/ext/status/2", domain.PlatformX, domain.ModeDefault)
		failTask.MarkFailed(fmt.Errorf("rate limited"))
		require.NoError(t, repo.Create(failTask))

		bot.handleTaskChanged(context.Background(), failTask.ID)
		sends = findTelegramCalls(*calls, "sendMessage")
		require.Len(t, sends, 2)
		require.Nil(t, sends[1].Payload["disable_notification"])
		require.Contains(t, sends[1].Payload["text"], "rate limited")
	})

	t.Run("failures_only skips completion alerts", func(t *testing.T) {
		bot, repo := newPersistentBot(t)
		bot.config.TelegramNotify = "failures_only"
		calls := recordTelegramAPICalls(bot)

		okTask := domain.NewDownload("https://x.com/ext/status/3", domain.PlatformX, domain.ModeDefault)
		okTask.MarkCompleted("/tmp/a.mp4")
		require.NoError(t, repo.Create(okTask))

		bot.handleTaskChanged(context.Background(), okTask.ID)
		require.Empty(t, findTelegramCalls(*calls, "sendMessage"))
	})
}

func TestCommandsQueueRecentAndFind(t *testing.T) {
	bot, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(bot)

	done := domain.NewDownload("https://x.com/u/status/1", domain.PlatformX, domain.ModeDefault)
	done.MarkCompleted("/tmp/sunset.jpg")
	done.Metadata = `{"description":"Sunset beach photo"}`
	require.NoError(t, repo.Create(done))

	queued := domain.NewDownload("https://x.com/u/status/2", domain.PlatformX, domain.ModeDefault)
	require.NoError(t, repo.Create(queued))

	require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{Chat: telegramChat{ID: 1234}, Text: "/queue"}))
	require.Contains(t, lastTelegramCall(t, *calls, "sendMessage").Payload["text"], "1 queued")

	require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{Chat: telegramChat{ID: 1234}, Text: "/recent"}))
	require.Contains(t, lastTelegramCall(t, *calls, "sendMessage").Payload["text"], "Sunset beach photo")

	require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{Chat: telegramChat{ID: 1234}, Text: "/find sunset"}))
	require.Contains(t, lastTelegramCall(t, *calls, "sendMessage").Payload["text"], "Sunset beach photo")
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
		Message:  &telegramMessage{Chat: telegramChat{ID: 1234}, Text: "/help"},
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
	require.Eventually(t, func() bool { return atomic.LoadInt32(&sendCount) >= 2 }, time.Second, 10*time.Millisecond)
}

func TestTelegramSetBotCommands(t *testing.T) {
	bot, _ := newPersistentBot(t)
	calls := recordTelegramAPICalls(bot)

	require.NoError(t, bot.setBotCommands(context.Background()))
	setCommands := lastTelegramCall(t, *calls, "setMyCommands")
	commands, ok := setCommands.Payload["commands"].([]interface{})
	require.True(t, ok)
	names := telegramCommandNames(commands)
	require.Contains(t, names, "queue")
	require.Contains(t, names, "recent")
	require.Contains(t, names, "find")
	require.Contains(t, names, "help")
}

func TestBatchLinksUpdateAndOpenIndividualCard(t *testing.T) {
	bot, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(bot)

	require.NoError(t, bot.handleMessage(context.Background(), telegramMessage{
		MessageID: 10,
		Chat:      telegramChat{ID: 1234},
		Text:      "https://x.com/a/status/1 https://x.com/b/status/2",
	}))
	sends := findTelegramCalls(*calls, "sendMessage")
	require.Len(t, sends, 1)
	require.Contains(t, sends[0].Payload["text"], "Downloads (2)")

	downloads, err := repo.FindAll(domain.DownloadFilter{})
	require.NoError(t, err)
	require.Len(t, downloads, 2)

	downloads[0].MarkCompleted("/tmp/a.mp4")
	require.NoError(t, repo.Update(downloads[0]))
	bot.handleTaskChanged(context.Background(), downloads[0].ID)

	edit := lastTelegramCall(t, *calls, "editMessageText")
	require.Contains(t, edit.Payload["text"], "✅")

	// Tapping button "1" opens a dedicated task card for downloads[0].
	require.NoError(t, bot.handleCallbackQuery(context.Background(), telegramCallbackQuery{
		ID:      "cb-open",
		Message: &telegramMessage{MessageID: 100, Chat: telegramChat{ID: 1234}},
		Data:    "t:" + downloads[0].ID + ":o",
	}))
	opened := lastTelegramCall(t, *calls, "sendMessage")
	markupJSON, _ := json.Marshal(opened.Payload["reply_markup"])
	require.Contains(t, string(markupJSON), "t:"+downloads[0].ID+":m")
}

func TestProcessingCardDisplaysLiveProgressFromLogReader(t *testing.T) {
	bot, repo := newPersistentBot(t)
	logsDir := t.TempDir()
	bot.SetLogReader(logger.NewLogReader(logsDir))

	d := domain.NewDownload("https://x.com/a/status/99", domain.PlatformX, domain.ModeDefault)
	d.MarkProcessing()
	require.NoError(t, repo.Create(d))
	require.NoError(t, os.WriteFile(filepath.Join(logsDir, "dl-"+d.ID+".log"),
		[]byte("[download]  48.2% of 25.00MiB at  3.20MiB/s ETA 00:04\n"), 0600))

	text, _ := bot.renderTaskCard(d, "")
	require.Contains(t, text, "48.2%")
	require.Contains(t, text, "3.20MiB/s")
}
