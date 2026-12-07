package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func newPersistentBot(t *testing.T) (*Controller, *infrastructure.SQLiteDownloadRepository) {
	t.Helper()
	repo, err := infrastructure.NewSQLiteDownloadRepository(filepath.Join(t.TempDir(), "queue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	qm := app.NewQueueManager(repo, nil, app.NewSources(domain.DefaultConfig(), nil, nil), &domain.QueueConfig{}, nil, "", nil)
	b, err := NewController(&domain.RemoteConfig{TelegramBotToken: "test", TelegramAllowedChatIDs: []int64{1234}}, qm, nil, nil, repo, nil, logger.Nop())
	require.NoError(t, err)
	recordTelegramAPICalls(b)
	return b, repo
}
func addBotTask(t *testing.T, repo *infrastructure.SQLiteDownloadRepository, id, title string) *domain.Download {
	t.Helper()
	d := domain.NewDownload("https://t.me/example/"+id, domain.PlatformTelegram, domain.ModeDefault)
	d.ID = id
	d.Metadata = fmt.Sprintf(`{"description":%q}`, title)
	require.NoError(t, repo.Create(d))
	return d
}
func panelAction(t *testing.T, b *Controller, action string) {
	t.Helper()
	p := b.panel(1234)
	p.mu.Lock()
	version, id := p.state.Version, p.record.MessageID
	p.mu.Unlock()
	require.NoError(t, b.handleCallbackQuery(context.Background(), telegramCallbackQuery{ID: "click", Message: &telegramMessage{MessageID: id, Chat: telegramChat{ID: 1234}}, Data: "ui:" + version + ":" + action}))
}
func TestTelegramHistoryPagesSearchAndEdits(t *testing.T) {
	b, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(b)
	for i := 0; i < 17; i++ {
		d := addBotTask(t, repo, fmt.Sprintf("task-%02d", i), fmt.Sprintf("Landscape %02d", i))
		d.CreatedAt = time.Now().Add(time.Duration(i) * time.Second)
		require.NoError(t, repo.Update(d))
	}
	require.NoError(t, b.handleCommand(context.Background(), 1234, "/tasks"))
	first := lastTelegramCall(t, *calls, "sendMessage")
	require.Contains(t, first.Payload["text"], "17 records")
	require.Contains(t, first.Payload["text"], "Page 1")
	panelAction(t, b, "next")
	second := lastTelegramCall(t, *calls, "editMessageText")
	require.Contains(t, second.Payload["text"], "Page 2")
	panelAction(t, b, "next")
	require.Contains(t, lastTelegramCall(t, *calls, "editMessageText").Payload["text"], "Page 3")
	panelAction(t, b, "prev")
	require.Contains(t, lastTelegramCall(t, *calls, "editMessageText").Payload["text"], "Page 2")
	panelAction(t, b, "open:0")
	panelAction(t, b, "back")
	require.Contains(t, lastTelegramCall(t, *calls, "editMessageText").Payload["text"], "Page 2")

	require.NoError(t, b.handleMessage(context.Background(), telegramMessage{Chat: telegramChat{ID: 1234}, Text: "find Landscape 03"}))
	require.Contains(t, lastTelegramCall(t, *calls, "sendMessage").Payload["text"], "1 record")
	created := 0
	for _, c := range *calls {
		if c.Method == "sendMessage" {
			created++
		}
		if c.Payload["reply_markup"] != nil {
			blob, _ := json.Marshal(c.Payload["reply_markup"])
			require.Less(t, len(blob), 10000)
		}
	}
	require.Equal(t, 2, created)
}
func TestTelegramStatusUpdatesOneMessageAndSurvivesRestart(t *testing.T) {
	b, repo := newPersistentBot(t)
	d := addBotTask(t, repo, "tracked", "A caption <with markup>")
	calls := recordTelegramAPICalls(b)
	require.NoError(t, b.sendDownloadStatus(context.Background(), 1234, d.ID))
	require.Contains(t, lastTelegramCall(t, *calls, "sendMessage").Payload["text"], "&lt;with markup&gt;")
	before := len(*calls)
	require.NoError(t, b.refreshPanel(context.Background(), 1234))
	require.Len(t, *calls, before)
	d.MarkCompleted("")
	require.NoError(t, repo.Update(d))
	require.NoError(t, b.refreshPanel(context.Background(), 1234))
	require.Contains(t, lastTelegramCall(t, *calls, "editMessageText").Payload["text"], "Completed")
	b2, err := NewController(b.config, b.queueMgr, nil, nil, repo, nil, logger.Nop())
	require.NoError(t, err)
	calls2 := recordTelegramAPICalls(b2)
	require.NoError(t, b2.handleCommand(context.Background(), 1234, "/files"))
	require.Nil(t, findTelegramCall(*calls2, "sendMessage"))
	require.NotNil(t, findTelegramCall(*calls2, "editMessageText"))
	// Untracked chats and unchanged states receive no notification messages.
	require.NoError(t, b2.refreshPanel(context.Background(), 9999))
	require.Len(t, *calls2, 1)
}
func TestTelegramFileHistoryAfterLocalRemoval(t *testing.T) {
	b, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(b)
	path := writeTestDownloadFile(t, "landscape.mp4")
	d := addBotTask(t, repo, "file-task", "Landscape")
	d.MarkCompleted(path)
	require.NoError(t, repo.Update(d))
	page, err := repo.QueryFiles(domain.CatalogQuery{TaskID: d.ID})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.NoError(t, repo.AddFileDestination(page.Items[0].ID, domain.FileDestination{Name: "Archive", Location: "/external/library"}))
	require.NoError(t, os.Remove(path))
	require.NoError(t, repo.Delete(d.ID))
	require.NoError(t, b.handleCommand(context.Background(), 1234, "/files landscape"))
	panelAction(t, b, "record:0")
	text := lastTelegramCall(t, *calls, "editMessageText").Payload["text"].(string)
	require.Contains(t, text, "Archive")
	require.Contains(t, text, "local copy is removed")
}
func TestTelegramDeliveryEditsSummarySkipsOversizeAndRejectsRepeat(t *testing.T) {
	b, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(b)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a-big.mp4"), []byte("large file"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b-small.mp4"), []byte("ok"), 0600))
	d := addBotTask(t, repo, "delivery", "Files")
	d.MarkCompleted(dir)
	require.NoError(t, repo.Update(d))
	b.fileManifest = app.NewFileManifestService(dir, dir)
	b.config.SendMaxFileSize = 3
	require.NoError(t, b.sendDownloadStatus(context.Background(), 1234, d.ID))
	panelAction(t, b, "available")
	p := b.panel(1234)
	version := p.state.Version
	message := p.record.MessageID
	panelAction(t, b, "send:all")
	require.Contains(t, lastTelegramCall(t, *calls, "editMessageText").Payload["text"], "Sent 1 file.")
	require.Contains(t, lastTelegramCall(t, *calls, "editMessageText").Payload["text"], "1 too large")
	require.NoError(t, b.handleCallbackQuery(context.Background(), telegramCallbackQuery{ID: "repeat", Message: &telegramMessage{MessageID: message, Chat: telegramChat{ID: 1234}}, Data: "ui:" + version + ":send:all"}))
	docs, messages := 0, 0
	for _, c := range *calls {
		if c.Method == "sendDocument" {
			docs++
		}
		if c.Method == "sendMessage" {
			messages++
		}
	}
	require.Equal(t, 1, docs)
	require.Equal(t, 1, messages)
}
func TestTelegramOldFileButtonDoesNotSendChangedFile(t *testing.T) {
	b, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(b)
	path := writeTestDownloadFile(t, "first.mp4")
	d := addBotTask(t, repo, "changed", "Files")
	d.MarkCompleted(path)
	require.NoError(t, repo.Update(d))
	b.fileManifest = app.NewFileManifestService(filepath.Dir(path), filepath.Dir(path))
	require.NoError(t, b.sendDownloadStatus(context.Background(), 1234, d.ID))
	panelAction(t, b, "available")
	require.NoError(t, os.WriteFile(path, []byte("different content now"), 0600))
	panelAction(t, b, "send:0")
	require.Nil(t, findTelegramCall(*calls, "sendDocument"))
	require.NoError(t, b.handleCallbackQuery(context.Background(), telegramCallbackQuery{ID: "legacy", Message: &telegramMessage{Chat: telegramChat{ID: 1234}}, Data: "send:changed:0"}))
	require.Nil(t, findTelegramCall(*calls, "sendDocument"))
}
func TestTelegramDeletedPanelRecoversOnlyOnUserAction(t *testing.T) {
	b, repo := newPersistentBot(t)
	d := addBotTask(t, repo, "missing-panel", "Caption")
	require.NoError(t, b.sendDownloadStatus(context.Background(), 1234, d.ID))
	d.MarkCompleted("")
	require.NoError(t, repo.Update(d))
	var sends atomic.Int32
	b.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		method := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		body := `{"ok":true,"result":{"message_id":88}}`
		code := 200
		if method == "editMessageText" {
			body = `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`
			code = 400
		}
		if method == "sendMessage" {
			sends.Add(1)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	require.Error(t, b.refreshPanel(context.Background(), 1234))
	require.Zero(t, sends.Load())
	require.NoError(t, b.sendDownloadStatus(context.Background(), 1234, d.ID))
	require.EqualValues(t, 1, sends.Load())
}
func TestTelegramUnauthorizedChatAndSearchLinkDoNotQueue(t *testing.T) {
	b, repo := newPersistentBot(t)
	calls := recordTelegramAPICalls(b)
	require.NoError(t, b.handleMessage(context.Background(), telegramMessage{Chat: telegramChat{ID: 987}, Text: "https://x.com/example/status/123"}))
	require.Empty(t, *calls)
	require.NoError(t, b.handleMessage(context.Background(), telegramMessage{Chat: telegramChat{ID: 1234}, Text: "find https://x.com/example/status/123"}))
	page, err := repo.QueryTasks(domain.CatalogQuery{})
	require.NoError(t, err)
	require.Zero(t, page.Total)
}

func TestTelegramBusyDeliveryRemainsResponsiveAndDoesNotDuplicate(t *testing.T) {
	b, repo := newPersistentBot(t)
	path := writeTestDownloadFile(t, "clip.mp4")
	d := addBotTask(t, repo, "busy", "Clip")
	d.MarkCompleted(path)
	require.NoError(t, repo.Update(d))
	b.fileManifest = app.NewFileManifestService(filepath.Dir(path), filepath.Dir(path))
	require.NoError(t, b.sendDownloadStatus(context.Background(), 1234, d.ID))
	panelAction(t, b, "available")
	p := b.panel(1234)
	version, message := p.state.Version, p.record.MessageID
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var documents atomic.Int32
	b.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/sendDocument") {
			documents.Add(1)
			close(started)
			<-release
		}
		_, _ = io.Copy(io.Discard, req.Body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":77}}`)), Header: make(http.Header)}, nil
	})}
	callback := telegramCallbackQuery{ID: "send", Message: &telegramMessage{MessageID: message, Chat: telegramChat{ID: 1234}}, Data: "ui:" + version + ":send:all"}
	go func() { finished <- b.handleCallbackQuery(context.Background(), callback) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upload did not start")
	}
	require.NoError(t, b.handleCallbackQuery(context.Background(), callback))
	require.NoError(t, b.handleCommand(context.Background(), 1234, "/tasks"))
	close(release)
	require.NoError(t, <-finished)
	require.EqualValues(t, 1, documents.Load())
	p.mu.Lock()
	require.Equal(t, "tasks", p.state.View)
	require.False(t, p.state.Delivering)
	p.mu.Unlock()
}
func TestTelegramInterruptedDeliveryDoesNotAutomaticallyResend(t *testing.T) {
	b, repo := newPersistentBot(t)
	data, _ := json.Marshal(botPanelState{View: "available", TaskID: "task", Delivering: true, DeliveryTask: "task", Sent: []string{"confirmed"}})
	require.NoError(t, repo.SaveTelegramPanel(&domain.TelegramPanel{ChatID: 1234, MessageID: 77, State: string(data)}))
	calls := recordTelegramAPICalls(b)
	require.NoError(t, b.refreshPanel(context.Background(), 1234))
	require.Empty(t, *calls)
	p := b.panel(1234)
	require.False(t, p.state.Delivering)
	require.Contains(t, p.state.Notice, "interrupted")
	require.Equal(t, []string{"confirmed"}, p.state.Sent)
}
func TestTelegramFailedEditNeverCreatesNoiseOrReusesOldButtons(t *testing.T) {
	b, repo := newPersistentBot(t)
	addBotTask(t, repo, "task", "Caption")
	require.NoError(t, b.sendQueueStatus(context.Background(), 1234))
	version := b.panel(1234).state.Version
	var sends atomic.Int32
	b.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/sendMessage") {
			sends.Add(1)
		}
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":500,"description":"temporary failure"}`)), Header: make(http.Header)}, nil
	})}
	require.Error(t, b.sendDownloadStatus(context.Background(), 1234, "task"))
	require.Zero(t, sends.Load())
	require.NotEqual(t, version, b.panel(1234).state.Version)
}
func TestTelegramLongUnicodeBatchAndCallbackLimits(t *testing.T) {
	b, repo := newPersistentBot(t)
	s := botPanelState{View: "batch"}
	for i := 0; i < 20; i++ {
		d := addBotTask(t, repo, fmt.Sprintf("task-%d", i), strings.Repeat("中文<>&😄", 100))
		s.IDs = append(s.IDs, d.ID)
	}
	calls := recordTelegramAPICalls(b)
	require.NoError(t, b.showPanel(context.Background(), 1234, s))
	call := lastTelegramCall(t, *calls, "sendMessage")
	text := call.Payload["text"].(string)
	require.Less(t, len([]rune(html.UnescapeString(text))), 4096)
	markup := call.Payload["reply_markup"].(map[string]interface{})
	for _, raw := range markup["inline_keyboard"].([]interface{}) {
		for _, value := range raw.([]interface{}) {
			button := value.(map[string]interface{})
			if cb, ok := button["callback_data"].(string); ok {
				require.LessOrEqual(t, len(cb), 64)
			}
		}
	}
}

func TestTelegramTypedTasksAlwaysReplyWhileButtonsStayQuiet(t *testing.T) {
	b, repo := newPersistentBot(t)
	addBotTask(t, repo, "task", "A task")
	calls := recordTelegramAPICalls(b)
	base := b.client.Transport
	var messageID int64 = 100
	b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(r)
		if err == nil && strings.HasSuffix(r.URL.Path, "/sendMessage") {
			messageID++
			resp.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, messageID)))
		}
		return resp, err
	})
	for i, command := range []string{"tasks", "/tasks", "tasks"} {
		require.NoError(t, b.handleMessage(context.Background(), telegramMessage{MessageID: int64(10 + i), Chat: telegramChat{ID: 1234}, Text: command}))
		call := lastTelegramCall(t, *calls, "sendMessage")
		require.Contains(t, call.Payload["text"], "A task")
		require.EqualValues(t, 10+i, call.Payload["reply_parameters"].(map[string]interface{})["message_id"])
		require.EqualValues(t, 101+i, b.panel(1234).record.MessageID)
	}
	sends := 0
	for _, call := range *calls {
		if call.Method == "sendMessage" {
			sends++
		}
	}
	require.Equal(t, 3, sends)
	before := len(*calls)
	panelAction(t, b, "files")
	require.Equal(t, "editMessageText", (*calls)[len(*calls)-1].Method)
	for _, call := range (*calls)[before:] {
		require.NotEqual(t, "sendMessage", call.Method)
	}
}

func TestTelegramTypedSendRepliesOnceThenEditsProgress(t *testing.T) {
	b, repo := newPersistentBot(t)
	path := writeTestDownloadFile(t, "file.jpg")
	d := addBotTask(t, repo, "delivery", "File")
	d.MarkCompleted(path)
	require.NoError(t, repo.Update(d))
	b.fileManifest = app.NewFileManifestService(filepath.Dir(path), filepath.Dir(path))
	calls := recordTelegramAPICalls(b)
	require.NoError(t, b.handleMessage(context.Background(), telegramMessage{MessageID: 55, Chat: telegramChat{ID: 1234}, Text: "/send delivery"}))
	sends, docs, edits := 0, 0, 0
	for _, call := range *calls {
		switch call.Method {
		case "sendMessage":
			sends++
		case "sendDocument":
			docs++
		case "editMessageText":
			edits++
		}
	}
	require.Equal(t, 1, sends)
	require.Equal(t, 1, docs)
	require.Equal(t, 1, edits)
}
