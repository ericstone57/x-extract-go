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
	b.panel(1234).record.MessageID = 77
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
	require.NoError(t, b.sendDocument(context.Background(), 1234, domain.DownloadFile{Path: path, Name: "original.jpg", Size: info.Size(), ModifiedAt: info.ModTime()}))
}

func TestTelegramUploadPreservesEarlyRejection(t *testing.T) {
	b, _ := newPersistentBot(t)
	path := writeTestDownloadFile(t, "original.mp4")
	info, err := os.Stat(path)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reject without consuming the multipart body.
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
	err = b.sendDocument(context.Background(), 1234, domain.DownloadFile{Path: path, Name: "original.mp4", Size: info.Size(), ModifiedAt: info.ModTime()})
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
	err := b.sendDocument(context.Background(), 1234, domain.DownloadFile{Path: "/missing-original", Name: "original.mp4"})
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
	err = b.sendDocument(context.Background(), 1234, file)
	require.NotContains(t, err.Error(), "secret-token")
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
	err = b.sendDocument(ctx, 1234, file)
	require.Error(t, err)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("upload not canceled")
	}
}

func TestTelegramDeliveryErrorPersistsInControlMessage(t *testing.T) {
	b, repo := newPersistentBot(t)
	path := writeTestDownloadFile(t, "original.jpg")
	d := addBotTask(t, repo, "failed-upload", "Original file")
	d.MarkCompleted(path)
	require.NoError(t, repo.Update(d))
	b.fileManifest = app.NewFileManifestService(filepath.Dir(path), filepath.Dir(path))
	base := b.client.Transport
	b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/sendDocument") {
			return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":429,"parameters":{"retry_after":30}}`))}, nil
		}
		return base.RoundTrip(r)
	})
	require.NoError(t, b.sendFiles(context.Background(), 1234, d.ID, nil))
	p := b.panel(1234)
	require.Contains(t, p.state.Notice, "Wait 30 seconds")
	require.False(t, p.state.Delivering)
	require.Empty(t, p.state.Sent)
	saved, err := repo.LoadTelegramPanel(1234)
	require.NoError(t, err)
	require.Contains(t, saved.State, "Wait 30 seconds")
}
