package telegrambot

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

	"github.com/stretchr/testify/require"
)

func TestSendDocumentStreamsWithContentLengthAndRedactsToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	require.NoError(t, os.WriteFile(path, []byte("hello video"), 0600))
	info, err := os.Stat(path)
	require.NoError(t, err)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/botsecret:TOKEN/sendDocument", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.EqualValues(t, len(body), r.ContentLength)
		boundary := strings.Split(r.Header.Get("Content-Type"), "boundary=")[1]
		form, err := multipart.NewReader(strings.NewReader(string(body)), boundary).ReadForm(1 << 20)
		require.NoError(t, err)
		defer form.RemoveAll()
		require.Equal(t, "42", form.Value["chat_id"][0])
		require.Equal(t, "clip.mp4", form.Value["caption"][0])
		f, err := form.File["document"][0].Open()
		require.NoError(t, err)
		defer f.Close()
		got, err := io.ReadAll(f)
		require.NoError(t, err)
		require.Equal(t, "hello video", string(got))
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	client := NewClient("secret:TOKEN", server.Client())
	client.BaseURL = server.URL
	require.NoError(t, client.SendDocument(context.Background(), DocumentRequest{
		ChatID:        "42",
		FilePath:      path,
		FileName:      "clip.mp4",
		Caption:       "clip.mp4",
		ExpectSize:    info.Size(),
		ExpectModTime: info.ModTime(),
	}))

	// Transport errors must never expose the bot token.
	server.Close()
	err = client.SendDocument(context.Background(), DocumentRequest{
		ChatID:   "42",
		FilePath: path,
		FileName: "clip.mp4",
	})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret:TOKEN")
}

func TestSendDocumentReturnsAPIErrorWithRetryAfter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jpg")
	require.NoError(t, os.WriteFile(path, []byte("img"), 0600))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":12}}`)
	}))
	defer server.Close()

	client := NewClient("tok", server.Client())
	client.BaseURL = server.URL
	err := client.SendDocument(context.Background(), DocumentRequest{ChatID: "1", FilePath: path, FileName: "a.jpg"})
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	require.Equal(t, 429, apiErr.Code)
	require.Equal(t, 12, apiErr.RetryAfter)
}
