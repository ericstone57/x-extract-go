// Package eagle is a small client for Eagle's Web API v2
// (http://localhost:41595/api/v2/<path>).
//
// Every call returns Eagle's JSend envelope {"status": "success", "data": ...};
// the client unwraps data and turns anything else into an error. Reads that
// need filters use GET query parameters; writes POST JSON.
//
// Requests from localhost need no token. A token (Eagle → Preferences →
// Developer) is only needed when Eagle runs on another machine; it is sent as
// the ?token= query parameter and never included in error messages.
package eagle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// DefaultEndpoint is Eagle's local API address.
const DefaultEndpoint = "http://localhost:41595"

// MaxPageSize is the largest item/get page Eagle accepts.
const MaxPageSize = 1000

const (
	maxResponseBytes = 16 << 20
	unexpectedReply  = "unexpected reply"
)

var (
	// ErrNotConfigured means no Eagle endpoint is configured.
	ErrNotConfigured = errors.New("eagle api_endpoint is empty")
	// ErrUnreachable wraps transport failures (Eagle not running, refused, timed out).
	ErrUnreachable = errors.New("eagle is not reachable")
	// ErrItemNotFound means item/get returned no item for an ID. Eagle v2 never
	// returns trashed items, so a trashed item is also reported as not found.
	ErrItemNotFound = errors.New("eagle item not found")
)

// APIError is a reply from Eagle that was not a success envelope.
type APIError struct {
	Path       string // API path, e.g. "item/add"
	HTTPStatus int    // HTTP status code of the reply
	Message    string // Eagle's message, or a description of the bad reply
}

func (e *APIError) Error() string {
	return fmt.Sprintf("eagle %s: %s (HTTP %d)", e.Path, e.Message, e.HTTPStatus)
}

// Client calls Eagle's Web API v2.
type Client struct {
	endpoint string
	token    string
	http     *http.Client
}

// NewClient creates a client for endpoint (e.g. http://localhost:41595).
// httpClient may be nil for a client with a 30s timeout.
func NewClient(endpoint, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		token:    strings.TrimSpace(token),
		http:     httpClient,
	}
}

// Endpoint returns the configured base URL without a trailing slash.
func (c *Client) Endpoint() string { return c.endpoint }

// Configured reports whether an endpoint is set.
func (c *Client) Configured() bool { return c != nil && c.endpoint != "" }

// Get performs GET /api/v2/<path>?<query> and decodes data into out (may be nil).
func (c *Client) Get(ctx context.Context, path string, query url.Values, out interface{}) error {
	return c.do(ctx, http.MethodGet, path, query, nil, out)
}

// Post performs POST /api/v2/<path> with a JSON payload and decodes data into out (may be nil).
func (c *Client) Post(ctx context.Context, path string, payload, out interface{}) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("eagle %s: encode request: %w", path, err)
	}
	return c.do(ctx, http.MethodPost, path, nil, body, out)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body []byte, out interface{}) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	params := url.Values{}
	for key, values := range query {
		params[key] = values
	}
	if c.token != "" {
		params.Set("token", c.token)
	}
	reqURL := c.endpoint + "/api/v2/" + strings.TrimLeft(path, "/")
	if encoded := params.Encode(); encoded != "" {
		reqURL += "?" + encoded
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return fmt.Errorf("eagle %s: %w", path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error repeats the full URL, which may carry the token.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("eagle %s: %w", path, ctxErr)
		}
		return fmt.Errorf("%w at %s: %v", ErrUnreachable, c.endpoint, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("%w at %s: read reply: %v", ErrUnreachable, c.endpoint, err)
	}
	var envelope struct {
		Status  string          `json:"status"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Status == "" {
		return &APIError{Path: path, HTTPStatus: resp.StatusCode, Message: unexpectedReply}
	}
	if envelope.Status != "success" {
		message := strings.TrimSpace(envelope.Message)
		switch {
		case resp.StatusCode == http.StatusNotFound:
			message = "this version of Eagle does not support " + path + "; update Eagle (Web API v2 needs Eagle 4.0 build 21 or later)"
		case resp.StatusCode == http.StatusUnauthorized || strings.Contains(strings.ToLower(message), "token"):
			message = "Eagle rejected the API token (" + message + "); check eagle.api_token"
		case message == "":
			message = "request failed"
		}
		return &APIError{Path: path, HTTPStatus: resp.StatusCode, Message: message}
	}
	if out == nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return nil
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return &APIError{Path: path, HTTPStatus: resp.StatusCode, Message: "unexpected data: " + err.Error()}
	}
	return nil
}

// AppInfo is the reply of app/info.
type AppInfo struct {
	Version           string `json:"version"`
	PrereleaseVersion string `json:"prereleaseVersion"`
	BuildVersion      string `json:"buildVersion"`
	Platform          string `json:"platform"`
}

// AppInfo calls app/info. It doubles as the availability check.
func (c *Client) AppInfo(ctx context.Context) (AppInfo, error) {
	var info AppInfo
	err := c.Get(ctx, "app/info", nil, &info)
	return info, err
}

// LibraryInfo calls library/info and returns the open library's name and path.
// The path is cleaned so it compares equal to paths saved from the v1 API.
func (c *Client) LibraryInfo(ctx context.Context) (domain.EagleLibrary, error) {
	var library domain.EagleLibrary
	if err := c.Get(ctx, "library/info", nil, &library); err != nil {
		return library, err
	}
	if strings.TrimSpace(library.Path) != "" {
		library.Path = filepath.Clean(library.Path)
	}
	return library, nil
}

// Item is the subset of an Eagle item this program reads.
type Item struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Ext         string   `json:"ext"`
	URL         string   `json:"url"`
	Annotation  string   `json:"annotation"`
	Tags        []string `json:"tags"`
	Folders     []string `json:"folders"`
	IsDeleted   bool     `json:"isDeleted"`
	NoThumbnail bool     `json:"noThumbnail"`
	Size        int64    `json:"size"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
}

// ItemQuery filters item/get. Zero values are omitted.
type ItemQuery struct {
	ID      string   // a single item ID
	URL     string   // case-insensitive substring of the item's source URL
	Folders []string // folder IDs
	Offset  int      // item offset (not a page number)
	Limit   int      // page size; Eagle's default is 50, maximum MaxPageSize
}

// ItemPage is one page of item/get.
type ItemPage struct {
	Items  []Item `json:"data"`
	Total  int    `json:"total"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

// GetItems calls item/get. Eagle v2 never returns trashed items.
func (c *Client) GetItems(ctx context.Context, q ItemQuery) (ItemPage, error) {
	params := url.Values{}
	if q.ID != "" {
		params.Set("id", q.ID)
	}
	if q.URL != "" {
		params.Set("url", q.URL)
	}
	if len(q.Folders) > 0 {
		params.Set("folders", strings.Join(q.Folders, ","))
	}
	if q.Offset > 0 {
		params.Set("offset", strconv.Itoa(q.Offset))
	}
	if q.Limit > 0 {
		params.Set("limit", strconv.Itoa(q.Limit))
	}
	var page ItemPage
	err := c.Get(ctx, "item/get", params, &page)
	return page, err
}

// GetItem returns one item, or ErrItemNotFound when it does not exist or is in
// the trash.
func (c *Client) GetItem(ctx context.Context, id string) (Item, error) {
	if strings.TrimSpace(id) == "" {
		return Item{}, ErrItemNotFound
	}
	page, err := c.GetItems(ctx, ItemQuery{ID: id, Limit: 1})
	if err != nil {
		return Item{}, err
	}
	for _, item := range page.Items {
		if item.ID == id {
			return item, nil
		}
	}
	return Item{}, fmt.Errorf("%w: %s", ErrItemNotFound, id)
}

// NewItem is one entry of an item/add request.
type NewItem struct {
	Path       string   `json:"path,omitempty"`
	URL        string   `json:"url,omitempty"`
	Name       string   `json:"name,omitempty"`
	Website    string   `json:"website,omitempty"`
	Annotation string   `json:"annotation,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Folders    []string `json:"folders,omitempty"`
}

// NewItemFromPath converts an import sidecar item (the v1 addFromPaths shape
// kept in .eagle.json files) into an item/add entry. folderID, when set, is
// used if the item names no folder of its own.
func NewItemFromPath(item *domain.EagleItem, folderID string) NewItem {
	folder := item.FolderID
	if folder == "" {
		folder = folderID
	}
	entry := NewItem{
		Path:       item.Path,
		Name:       item.Name,
		Website:    item.Website,
		Annotation: item.Annotation,
		Tags:       item.Tags,
	}
	if folder != "" {
		entry.Folders = []string{folder}
	}
	return entry
}

// AddItems calls item/add with a batch and returns the created IDs in request
// order. Eagle queues the import and replies before it finishes; poll GetItem
// to confirm each item exists.
func (c *Client) AddItems(ctx context.Context, items []NewItem) ([]string, error) {
	var data struct {
		ID  string   `json:"id"`
		IDs []string `json:"ids"`
	}
	if err := c.Post(ctx, "item/add", map[string]interface{}{"items": items}, &data); err != nil {
		return nil, err
	}
	if len(data.IDs) > 0 {
		return data.IDs, nil
	}
	if data.ID != "" {
		return []string{data.ID}, nil
	}
	return []string{}, nil
}

// UpdateAnnotation sets an item's annotation through item/update. Only the
// annotation is sent; tags and folders, which item/update replaces wholesale,
// are left untouched.
func (c *Client) UpdateAnnotation(ctx context.Context, id, annotation string) error {
	return c.Post(ctx, "item/update", map[string]string{"id": id, "annotation": annotation}, nil)
}

// IsRetryable reports failures worth retrying: Eagle unreachable, a server
// error, or a reply that was not a JSON envelope (Eagle busy or restarting).
// An explicit {"status":"error"} reply for a valid request is final.
func IsRetryable(err error) bool {
	if errors.Is(err, ErrUnreachable) {
		return true
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.HTTPStatus >= http.StatusInternalServerError || apiErr.Message == unexpectedReply
}
