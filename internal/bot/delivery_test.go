package bot

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestTelegramUploadContainsOriginalAndKnownLength(t *testing.T) {
	b, _ := newPersistentBot(t)
	path := writeTestDownloadFile(t, "original.jpg")
	info, err := os.Stat(path)
	require.NoError(t, err)
	want, err := os.ReadFile(path)
	require.NoError(t, err)

	b.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.EqualValues(t, len(body), req.ContentLength)
		boundary := strings.Split(req.Header.Get("Content-Type"), "boundary=")[1]
		reader := multipart.NewReader(strings.NewReader(string(body)), boundary)
		form, err := reader.ReadForm(1 << 20)
		require.NoError(t, err)
		defer form.RemoveAll()
		require.Contains(t, form.Value["reply_parameters"][0], `"message_id":77`)
		require.Equal(t, "original.jpg", form.File["document"][0].Filename)
		f, err := form.File["document"][0].Open()
		require.NoError(t, err)
		defer f.Close()
		got, err := io.ReadAll(f)
		require.NoError(t, err)
		require.Equal(t, want, got)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})
	require.NoError(t, b.uploadFile(context.Background(), 1234, 77, domain.DownloadFile{
		Path:       path,
		Name:       "original.jpg",
		Size:       info.Size(),
		ModifiedAt: info.ModTime(),
	}, mediaKindDocument))
}

func TestTelegramUploadPreservesEarlyRejection(t *testing.T) {
	b, _ := newPersistentBot(t)
	path := writeTestDownloadFile(t, "original.mp4")
	info, err := os.Stat(path)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`)
	}))
	defer server.Close()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	b.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req.URL.Scheme = "http"
		req.URL.Host = strings.TrimPrefix(server.URL, "http://")
		return transport.RoundTrip(req)
	})
	err = b.uploadFile(context.Background(), 1234, 0, domain.DownloadFile{
		Path:       path,
		Name:       "original.mp4",
		Size:       info.Size(),
		ModifiedAt: info.ModTime(),
	}, mediaKindDocument)
	var failure *botDeliveryError
	require.ErrorAs(t, err, &failure)
	require.True(t, failure.Certain)
	require.Contains(t, botDeliveryNotice(0, err), "bot can send documents")
	require.NotContains(t, botDeliveryNotice(0, err), "uncertain")
}

func TestTelegramUploadMissingFileDoesNotContactAPI(t *testing.T) {
	b, _ := newPersistentBot(t)
	b.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("missing file must not be uploaded")
		return nil, errors.New("unexpected")
	})
	err := b.uploadFile(context.Background(), 1234, 0, domain.DownloadFile{Path: "/missing-original", Name: "original.mp4"}, mediaKindDocument)
	var failure *botDeliveryError
	require.ErrorAs(t, err, &failure)
	require.True(t, failure.Certain)
	require.Contains(t, err.Error(), "original file could not be opened")
}

func TestTelegramUploadTimeoutAndErrorRedaction(t *testing.T) {
	b, _ := newPersistentBot(t)
	path := writeTestDownloadFile(t, "original.jpg")
	info, err := os.Stat(path)
	require.NoError(t, err)
	file := domain.DownloadFile{Path: path, Name: "original.jpg", Size: info.Size(), ModifiedAt: info.ModTime()}
	b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("secret-token-url " + r.URL.String())
	})
	err = b.uploadFile(context.Background(), 1234, 0, file, mediaKindDocument)
	require.NotContains(t, err.Error(), "test-token")
	require.NotContains(t, err.Error(), "api.telegram.org")
	require.Contains(t, botDeliveryNotice(0, err), "uncertain")

	done := make(chan struct{})
	b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer close(done)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err = b.uploadFile(ctx, 1234, 0, file, mediaKindDocument)
	require.Error(t, err)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("upload not canceled")
	}
}

func TestOversizedFilesAreSkippedWithNoticeAndEagleLink(t *testing.T) {
	b, repo := newPersistentBot(t)
	b.config.SendMaxFileSize = 3
	b.config.EagleWebURL = "https://eagle.example.com"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "big.mp4"), []byte("1234567890"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "small.jpg"), []byte("ok"), 0600))
	b.fileManifest = app.NewFileManifestService(dir, dir)

	d := domain.NewDownload("https://x.com/user/status/777", domain.PlatformX, domain.ModeDefault)
	d.MarkCompleted(dir)
	require.NoError(t, repo.Create(d))

	calls := recordTelegramAPICalls(b)
	require.NoError(t, b.sendTaskMedia(context.Background(), 1234, 55, d.ID, sendModeMedia, -1))
	require.Len(t, findTelegramCalls(*calls, "sendPhoto"), 1)
	notice := lastTelegramCall(t, *calls, "sendMessage")
	require.Contains(t, notice.Payload["text"], "big.mp4")
	require.Contains(t, notice.Payload["text"], "https://eagle.example.com")
}
