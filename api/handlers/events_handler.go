package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yourusername/x-extract-go/internal/events"
)

// eventsKeepAlive is how often an idle stream sends a comment, so proxies
// and browsers do not close it.
const eventsKeepAlive = 25 * time.Second

// EventsHandler streams task events to the dashboard.
type EventsHandler struct {
	bus       *events.Bus
	keepAlive time.Duration
}

// NewEventsHandler creates the server-sent events handler.
func NewEventsHandler(bus *events.Bus) *EventsHandler {
	return &EventsHandler{bus: bus, keepAlive: eventsKeepAlive}
}

// Stream handles GET /api/v1/events as a server-sent events stream. Each
// message is a JSON events.Event; clients re-read whatever they show when one
// arrives. A "ready" event is sent first so clients know the stream is live.
func (h *EventsHandler) Stream(c *gin.Context) {
	ch, stop := h.bus.Subscribe(64)
	defer stop()

	w := c.Writer
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // nginx and some tunnels buffer otherwise
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "event: ready\ndata: {}\n\n")
	w.Flush()

	ticker := time.NewTicker(h.keepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprint(w, ": keep-alive\n\n")
		case e, ok := <-ch:
			if !ok {
				return
			}
			data, _ := json.Marshal(e)
			fmt.Fprintf(w, "event: task\ndata: %s\n\n", data)
		}
		w.Flush()
	}
}
