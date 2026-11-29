package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestClientSendsTokenAndReportsServerErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"missing or invalid token"}`))
			return
		}
		switch r.URL.Path {
		case "/api/v1/downloads":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"abc","status":"queued"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid link: unsupported URL"}`))
		}
	}))
	defer server.Close()

	c := &apiClient{base: server.URL, token: "secret", http: server.Client()}
	var task domain.Download
	require.NoError(t, c.call(http.MethodPost, "/api/v1/downloads", map[string]string{"url": "https://x.com/a/status/1"}, &task))
	assert.Equal(t, "abc", task.ID)

	err := c.call(http.MethodPost, "/api/v1/other", nil, nil)
	assert.EqualError(t, err, "server returned 400: invalid link: unsupported URL")

	c.token = ""
	err = c.call(http.MethodGet, "/api/v1/downloads", nil, nil)
	var apiErr *apiError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusUnauthorized, apiErr.Status)
}
