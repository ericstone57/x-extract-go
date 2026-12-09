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

func TestSendPhotoVideoAndMediaGroupStreamWithContentLength(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "pic.jpg")
	vidPath := filepath.Join(dir, "clip.mp4")
	require.NoError(t, os.WriteFile(imgPath, []byte("jpeg-bytes"), 0600))
	require.NoError(t, os.WriteFile(vidPath, []byte("mp4-bytes-longer"), 0600))

	var seenMethods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		seenMethods = append(seenMethods, method)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.EqualValues(t, len(body), r.ContentLength)
		boundary := strings.Split(r.Header.Get("Content-Type"), "boundary=")[1]
		form, err := multipart.NewReader(strings.NewReader(string(body)), boundary).ReadForm(1 << 20)
		require.NoError(t, err)
		defer form.RemoveAll()

		switch method {
		case "sendPhoto":
			require.Len(t, form.File["photo"], 1)
		case "sendVideo":
			require.Len(t, form.File["video"], 1)
			require.Equal(t, "true", form.Value["supports_streaming"][0])
		case "sendMediaGroup":
			require.Contains(t, form.Value["media"][0], `"attach://file0"`)
			require.Contains(t, form.Value["media"][0], `"attach://file1"`)
			require.Contains(t, form.Value["media"][0], `"supports_streaming":true`)
			f0, err := form.File["file0"][0].Open()
			require.NoError(t, err)
			b0, _ := io.ReadAll(f0)
			_ = f0.Close()
			require.Equal(t, "jpeg-bytes", string(b0))
			f1, err := form.File["file1"][0].Open()
			require.NoError(t, err)
			b1, _ := io.ReadAll(f1)
			_ = f1.Close()
			require.Equal(t, "mp4-bytes-longer", string(b1))
		default:
			t.Fatalf("unexpected method: %s", method)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	client := NewClient("tok", server.Client())
	client.BaseURL = server.URL

	require.NoError(t, client.SendPhoto(context.Background(), DocumentRequest{ChatID: "9", FilePath: imgPath, FileName: "pic.jpg"}))
	require.NoError(t, client.SendVideo(context.Background(), DocumentRequest{ChatID: "9", FilePath: vidPath, FileName: "clip.mp4"}))
	require.NoError(t, client.SendMediaGroup(context.Background(), MediaGroupRequest{
		ChatID: "9",
		Items: []MediaGroupItem{
			{Type: "photo", FilePath: imgPath, FileName: "pic.jpg", Caption: "Album"},
			{Type: "video", FilePath: vidPath, FileName: "clip.mp4"},
		},
	}))
	require.Equal(t, []string{"sendPhoto", "sendVideo", "sendMediaGroup"}, seenMethods)
}
