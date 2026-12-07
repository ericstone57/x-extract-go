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

// DocumentRequest describes one sendDocument upload.
type DocumentRequest struct {
	ChatID           string
	FilePath         string
	FileName         string
	Caption          string
	ReplyToMessageID int64
	// Optional integrity checks: when non-zero, the file is rejected if its
	// size or modification time changed since manifest resolution.
	ExpectSize    int64
	ExpectModTime time.Time
}

// SendDocument streams a local file to Telegram using a known Content-Length
// so the file is never buffered in RAM and chunked uploads are avoided.
func (c *Client) SendDocument(ctx context.Context, doc DocumentRequest) error {
	input, err := os.Open(doc.FilePath)
	if err != nil {
		return err
	}
	defer input.Close()

	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ErrFileChanged
	}
	if doc.ExpectSize > 0 && info.Size() != doc.ExpectSize {
		return ErrFileChanged
	}
	if !doc.ExpectModTime.IsZero() && !info.ModTime().Equal(doc.ExpectModTime) {
		return ErrFileChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}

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
	if doc.Caption != "" {
		_ = writer.WriteField("caption", doc.Caption)
	}
	if _, err := writer.CreateFormFile("document", doc.FileName); err != nil {
		return err
	}
	prefix := append([]byte(nil), header.Bytes()...)
	header.Reset()
	_ = writer.Close()
	suffix := header.Bytes()

	body := io.MultiReader(bytes.NewReader(prefix), io.LimitReader(input, info.Size()), bytes.NewReader(suffix))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("sendDocument"), body)
	if err != nil {
		return c.redactErr(err)
	}
	req.ContentLength = int64(len(prefix)+len(suffix)) + info.Size()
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
