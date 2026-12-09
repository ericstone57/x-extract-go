// Package telegrambot is a small HTTP client for the Telegram Bot API.
//
// It centralizes Bot API calls (JSON, form-encoded, query GET, and streaming
// multipart document uploads with known Content-Length) and ensures the bot
// token is never leaked in returned errors.
package telegrambot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultBaseURL is the public Telegram Bot API endpoint.
const DefaultBaseURL = "https://api.telegram.org"

// ErrFileChanged means the local file disappeared, is not a regular file, or
// changed between manifest lookup and upload.
var ErrFileChanged = errors.New("file changed or unreadable")

// APIError is an error reply from the Telegram Bot API.
type APIError struct {
	HTTPStatus  int
	Code        int
	Description string
	RetryAfter  int
}

func (e *APIError) Error() string {
	code := e.Code
	if code == 0 {
		code = e.HTTPStatus
	}
	if e.Description != "" {
		return fmt.Sprintf("Telegram %d: %s", code, e.Description)
	}
	return fmt.Sprintf("Telegram API error (HTTP %d)", e.HTTPStatus)
}

// Client calls the Telegram Bot API for one bot token.
type Client struct {
	BaseURL string
	token   string
	HTTP    *http.Client
}

// NewClient creates a Bot API client. httpClient may be nil for a default
// client with a 5-minute timeout.
func NewClient(token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Minute}
	}
	return &Client{
		BaseURL: DefaultBaseURL,
		token:   strings.TrimSpace(token),
		HTTP:    httpClient,
	}
}

// Configured reports whether a bot token is set.
func (c *Client) Configured() bool {
	return c != nil && c.token != ""
}

// Redact replaces the bot token in text with "[redacted]".
func (c *Client) Redact(text string) string {
	if c == nil || c.token == "" {
		return text
	}
	return strings.ReplaceAll(text, c.token, "[redacted]")
}

func (c *Client) endpoint(method string) string {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return fmt.Sprintf("%s/bot%s/%s", base, c.token, method)
}

// redactErr strips *url.Error URLs and raw token occurrences from transport errors.
func (c *Client) redactErr(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	if c != nil && c.token != "" && strings.Contains(err.Error(), c.token) {
		return errors.New(c.Redact(err.Error()))
	}
	return err
}

// Get sends a GET request with query parameters and decodes the "result" field into out.
func (c *Client) Get(ctx context.Context, method string, query url.Values, out any) error {
	rawURL := c.endpoint(method)
	if encoded := query.Encode(); encoded != "" {
		rawURL += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return c.redactErr(err)
	}
	return c.do(req, out)
}

// CallJSON sends a POST JSON request and decodes the "result" field into out (if non-nil).
func (c *Client) CallJSON(ctx context.Context, method string, payload any, out any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), bytes.NewReader(data))
	if err != nil {
		return c.redactErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}

// CallForm sends a POST form-encoded request and decodes the "result" field into out (if non-nil).
func (c *Client) CallForm(ctx context.Context, method string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), strings.NewReader(form.Encode()))
	if err != nil {
		return c.redactErr(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req, out)
}

// DocumentRequest describes one single-file upload (sendDocument, sendPhoto, or sendVideo).
type DocumentRequest struct {
	ChatID              string
	FilePath            string
	FileName            string
	Caption             string
	ReplyToMessageID    int64
	DisableNotification bool
	// Optional integrity checks: when non-zero, the file is rejected if its
	// size or modification time changed since manifest resolution.
	ExpectSize    int64
	ExpectModTime time.Time
}

// MediaGroupItem describes one photo or video inside a SendMediaGroup album.
type MediaGroupItem struct {
	Type          string // "photo" or "video"
	FilePath      string
	FileName      string
	Caption       string
	ExpectSize    int64
	ExpectModTime time.Time
}

// MediaGroupRequest sends 2..10 photos/videos as a single Telegram album.
type MediaGroupRequest struct {
	ChatID              string
	Items               []MediaGroupItem
	ReplyToMessageID    int64
	DisableNotification bool
}

// SendDocument streams a local file to Telegram as an uncompressed document.
func (c *Client) SendDocument(ctx context.Context, doc DocumentRequest) error {
	return c.sendSingleFile(ctx, "sendDocument", "document", doc, nil)
}

// SendPhoto streams a local image to Telegram as a viewable inline photo.
func (c *Client) SendPhoto(ctx context.Context, doc DocumentRequest) error {
	return c.sendSingleFile(ctx, "sendPhoto", "photo", doc, nil)
}

// SendVideo streams a local video to Telegram with inline streaming enabled.
func (c *Client) SendVideo(ctx context.Context, doc DocumentRequest) error {
	return c.sendSingleFile(ctx, "sendVideo", "video", doc, map[string]string{
		"supports_streaming": "true",
	})
}

func openVerifiedFile(ctx context.Context, path string, expectSize int64, expectModTime time.Time) (*os.File, int64, error) {
	input, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		input.Close()
		return nil, 0, ErrFileChanged
	}
	if expectSize > 0 && info.Size() != expectSize {
		input.Close()
		return nil, 0, ErrFileChanged
	}
	if !expectModTime.IsZero() && !info.ModTime().Equal(expectModTime) {
		input.Close()
		return nil, 0, ErrFileChanged
	}
	if err := ctx.Err(); err != nil {
		input.Close()
		return nil, 0, err
	}
	return input, info.Size(), nil
}

// sendSingleFile streams one local file using a known Content-Length so the
// file is never buffered in RAM and chunked uploads are avoided.
func (c *Client) sendSingleFile(ctx context.Context, method, fieldName string, doc DocumentRequest, extraFields map[string]string) error {
	input, size, err := openVerifiedFile(ctx, doc.FilePath, doc.ExpectSize, doc.ExpectModTime)
	if err != nil {
		return err
	}
	defer input.Close()

	var header bytes.Buffer
	writer := multipart.NewWriter(&header)
	_ = writer.WriteField("chat_id", doc.ChatID)
	if doc.ReplyToMessageID != 0 {
		reply, _ := json.Marshal(map[string]any{
			"message_id":                  doc.ReplyToMessageID,
			"allow_sending_without_reply": true,
		})
		_ = writer.WriteField("reply_parameters", string(reply))
	}
	if doc.DisableNotification {
		_ = writer.WriteField("disable_notification", "true")
	}
	if doc.Caption != "" {
		_ = writer.WriteField("caption", doc.Caption)
	}
	for k, v := range extraFields {
		_ = writer.WriteField(k, v)
	}
	if _, err := writer.CreateFormFile(fieldName, doc.FileName); err != nil {
		return err
	}
	prefix := append([]byte(nil), header.Bytes()...)
	header.Reset()
	_ = writer.Close()
	suffix := header.Bytes()

	body := io.MultiReader(bytes.NewReader(prefix), io.LimitReader(input, size), bytes.NewReader(suffix))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), body)
	if err != nil {
		return c.redactErr(err)
	}
	req.ContentLength = int64(len(prefix)+len(suffix)) + size
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return c.do(req, nil)
}

// SendMediaGroup streams 2..10 photos/videos in one multipart sendMediaGroup
// request with known Content-Length so no file bytes are buffered in memory.
func (c *Client) SendMediaGroup(ctx context.Context, group MediaGroupRequest) error {
	if len(group.Items) == 0 {
		return fmt.Errorf("media group requires at least one item")
	}

	type openedItem struct {
		file *os.File
		size int64
		item MediaGroupItem
		part string
	}
	opened := make([]openedItem, 0, len(group.Items))
	defer func() {
		for _, o := range opened {
			_ = o.file.Close()
		}
	}()

	mediaSpecs := make([]map[string]any, 0, len(group.Items))
	for i, item := range group.Items {
		f, size, err := openVerifiedFile(ctx, item.FilePath, item.ExpectSize, item.ExpectModTime)
		if err != nil {
			return err
		}
		part := fmt.Sprintf("file%d", i)
		opened = append(opened, openedItem{file: f, size: size, item: item, part: part})
		spec := map[string]any{
			"type":  item.Type,
			"media": "attach://" + part,
		}
		if item.Caption != "" {
			spec["caption"] = item.Caption
		}
		if item.Type == "video" {
			spec["supports_streaming"] = true
		}
		mediaSpecs = append(mediaSpecs, spec)
	}

	mediaJSON, err := json.Marshal(mediaSpecs)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("chat_id", group.ChatID)
	if group.ReplyToMessageID != 0 {
		reply, _ := json.Marshal(map[string]any{
			"message_id":                  group.ReplyToMessageID,
			"allow_sending_without_reply": true,
		})
		_ = writer.WriteField("reply_parameters", string(reply))
	}
	if group.DisableNotification {
		_ = writer.WriteField("disable_notification", "true")
	}
	_ = writer.WriteField("media", string(mediaJSON))

	readers := make([]io.Reader, 0, len(opened)*2+1)
	var totalLen int64
	for _, o := range opened {
		if _, err := writer.CreateFormFile(o.part, o.item.FileName); err != nil {
			return err
		}
		hdr := append([]byte(nil), buf.Bytes()...)
		buf.Reset()
		readers = append(readers, bytes.NewReader(hdr), io.LimitReader(o.file, o.size))
		totalLen += int64(len(hdr)) + o.size
	}
	if err := writer.Close(); err != nil {
		return err
	}
	trailer := append([]byte(nil), buf.Bytes()...)
	readers = append(readers, bytes.NewReader(trailer))
	totalLen += int64(len(trailer))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("sendMediaGroup"), io.MultiReader(readers...))
	if err != nil {
		return c.redactErr(err)
	}
	req.ContentLength = totalLen
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return c.do(req, nil)
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return c.redactErr(err)
	}
	defer resp.Body.Close()

	var envelope struct {
		OK          bool   `json:"ok"`
		Code        int    `json:"error_code"`
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&envelope); err != nil {
		return &APIError{HTTPStatus: resp.StatusCode, Description: "unreadable response"}
	}
	if !envelope.OK || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{
			HTTPStatus:  resp.StatusCode,
			Code:        envelope.Code,
			Description: c.Redact(envelope.Description),
			RetryAfter:  envelope.Parameters.RetryAfter,
		}
	}
	if out == nil || len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, out); err != nil {
		return fmt.Errorf("decode Telegram result: %w", err)
	}
	return nil
}
