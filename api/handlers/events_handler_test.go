package handlers

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
)

func TestEventsStreamSendsReadyThenTaskEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	bus := events.NewBus()
	h := NewEventsHandler(bus)
	h.keepAlive = 20 * time.Millisecond
	router := gin.New()
	router.GET("/events", h.Stream)
	server := httptest.NewServer(router)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

	lines := bufio.NewScanner(resp.Body)
	next := func() string {
		for lines.Scan() {
			if line := lines.Text(); line != "" && !strings.HasPrefix(line, ":") {
				return line
			}
		}
		return ""
	}
	require.Equal(t, "event: ready", next())
	require.Equal(t, "data: {}", next())

	// The handler subscribed before writing "ready", so this is not lost.
	bus.Publish(events.Event{Kind: events.TaskChanged, TaskID: "t1", Status: domain.StatusCompleted})
	assert.Equal(t, "event: task", next())
	assert.Equal(t, `data: {"kind":"task.changed","task_id":"t1","status":"completed"}`, next())
}
