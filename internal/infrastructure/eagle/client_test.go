package eagle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func newTestClient(t *testing.T, token string, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewClient(server.URL+"/", token, nil)
}

func TestClientUnwrapsEnvelopeAndSendsToken(t *testing.T) {
	client := newTestClient(t, "secret", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/api/v2/library/info", r.URL.Path)
		require.Equal(t, "secret", r.URL.Query().Get("token"))
		_, _ = w.Write([]byte(`{"status":"success","data":{"name":"Main","path":"/Volumes/Lib/Main.library/","folders":[]}}`))
	})
	library, err := client.LibraryInfo(context.Background())
	require.NoError(t, err)
	require.Equal(t, domain.EagleLibrary{Name: "Main", Path: "/Volumes/Lib/Main.library"}, library)
}

func TestClientMapsErrors(t *testing.T) {
	t.Run("error envelope is final", func(t *testing.T) {
		client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"error","message":"path is required"}`))
		})
		_, err := client.AddItems(context.Background(), []NewItem{{Name: "x"}})
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, "item/add", apiErr.Path)
		require.Contains(t, err.Error(), "path is required")
		require.False(t, IsRetryable(err))
	})
	t.Run("unknown endpoint means Eagle is too old", func(t *testing.T) {
		client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":"error","code":404,"message":"not found"}`))
		})
		_, err := client.AppInfo(context.Background())
		require.ErrorContains(t, err, "does not support app/info")
	})
	t.Run("non-JSON server error is retryable", func(t *testing.T) {
		client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "busy", http.StatusServiceUnavailable)
		})
		_, err := client.AppInfo(context.Background())
		require.Error(t, err)
		require.True(t, IsRetryable(err))
	})
	t.Run("unreachable never leaks the token", func(t *testing.T) {
		client := NewClient("http://127.0.0.1:1", "secret-token", nil)
		_, err := client.AppInfo(context.Background())
		require.ErrorIs(t, err, ErrUnreachable)
		require.True(t, IsRetryable(err))
		require.NotContains(t, err.Error(), "secret-token")
	})
	t.Run("not configured", func(t *testing.T) {
		_, err := NewClient("  ", "", nil).AppInfo(context.Background())
		require.ErrorIs(t, err, ErrNotConfigured)
		var nilClient *Client
		_, err = nilClient.LibraryInfo(context.Background())
		require.ErrorIs(t, err, ErrNotConfigured)
	})
}

func TestGetItemsSendsFiltersAndGetItemReportsMissing(t *testing.T) {
	client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v2/item/get", r.URL.Path)
		query := r.URL.Query()
		if query.Get("id") != "" {
			require.Equal(t, "1", query.Get("limit"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"data":[],"total":0,"offset":0,"limit":1}}`))
			return
		}
		require.Equal(t, "t.me/example/1", query.Get("url"))
		require.Equal(t, "200", query.Get("offset"))
		require.Equal(t, "100", query.Get("limit"))
		require.Equal(t, "F1,F2", query.Get("folders"))
		_, _ = w.Write([]byte(`{"status":"success","data":{"data":[{"id":"A","name":"n","ext":"jpg","url":"https://t.me/example/1","annotation":"note","tags":["t"],"folders":["F1"]}],"total":201,"offset":200,"limit":100}}`))
	})
	page, err := client.GetItems(context.Background(), ItemQuery{URL: "t.me/example/1", Offset: 200, Limit: 100, Folders: []string{"F1", "F2"}})
	require.NoError(t, err)
	require.Equal(t, 201, page.Total)
	require.Equal(t, []Item{{ID: "A", Name: "n", Ext: "jpg", URL: "https://t.me/example/1", Annotation: "note", Tags: []string{"t"}, Folders: []string{"F1"}}}, page.Items)

	_, err = client.GetItem(context.Background(), "TRASHED")
	require.ErrorIs(t, err, ErrItemNotFound)
	_, err = client.GetItem(context.Background(), "")
	require.ErrorIs(t, err, ErrItemNotFound)
}

func TestAddItemsRequestAndBothReplyShapes(t *testing.T) {
	reply := `{"status":"success","data":{"ids":["I1","I2"]}}`
	var body map[string][]map[string]interface{}
	client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v2/item/add", r.URL.Path)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		_, _ = w.Write([]byte(reply))
	})
	items := []NewItem{
		NewItemFromPath(&domain.EagleItem{Path: "/a.jpg", Name: "a", Website: "https://x.com/u/status/1", Tags: []string{"x"}, Annotation: "text"}, "DEFAULT"),
		NewItemFromPath(&domain.EagleItem{Path: "/b.jpg", Name: "b", FolderID: "OWN"}, "DEFAULT"),
		NewItemFromPath(&domain.EagleItem{Path: "/c.jpg", Name: "c"}, ""),
	}
	ids, err := client.AddItems(context.Background(), items)
	require.NoError(t, err)
	require.Equal(t, []string{"I1", "I2"}, ids)
	require.Equal(t, map[string]interface{}{
		"path": "/a.jpg", "name": "a", "website": "https://x.com/u/status/1",
		"tags": []interface{}{"x"}, "annotation": "text", "folders": []interface{}{"DEFAULT"},
	}, body["items"][0])
	require.Equal(t, []interface{}{"OWN"}, body["items"][1]["folders"])
	require.NotContains(t, body["items"][2], "folders")

	reply = `{"status":"success","data":{"id":"ONLY"}}`
	ids, err = client.AddItems(context.Background(), items[:1])
	require.NoError(t, err)
	require.Equal(t, []string{"ONLY"}, ids)
}

func TestUpdateAnnotationSendsOnlyIDAndAnnotation(t *testing.T) {
	client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v2/item/update", r.URL.Path)
		var payload map[string]interface{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		// item/update replaces tags/folders wholesale, so they must never be sent.
		require.Equal(t, map[string]interface{}{"id": "A", "annotation": "new"}, payload)
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"A","annotation":"new"}}`))
	})
	require.NoError(t, client.UpdateAnnotation(context.Background(), "A", "new"))
}

func TestContextCancellationIsNotReportedAsUnreachable(t *testing.T) {
	client := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.AppInfo(ctx)
	require.True(t, errors.Is(err, context.Canceled))
	require.False(t, errors.Is(err, ErrUnreachable))
}
