// Package events tells interested parts of the server when a task changes.
//
// The repository publishes an Event after every committed write, so
// subscribers (the dashboard stream, the Telegram panel, desktop
// notifications) see every change no matter which code path made it.
package events

import (
	"sync"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// Kind says what happened to a task.
type Kind string

const (
	// TaskChanged means a task was created or updated.
	TaskChanged Kind = "task.changed"
	// TaskDeleted means a task was removed.
	TaskDeleted Kind = "task.deleted"
)

// Event describes one committed change. Status, URL, Platform and Error are
// set when the writer had the whole task; a write that only touched, say, the
// Eagle state carries just the ID.
type Event struct {
	Kind     Kind                  `json:"kind"`
	TaskID   string                `json:"task_id"`
	Status   domain.DownloadStatus `json:"status,omitempty"`
	Platform domain.Platform       `json:"platform,omitempty"`
	URL      string                `json:"url,omitempty"`
	Error    string                `json:"error,omitempty"`
}

// Changed builds a TaskChanged event from a whole task.
func Changed(d *domain.Download) Event {
	return Event{Kind: TaskChanged, TaskID: d.ID, Status: d.Status, Platform: d.Platform, URL: d.URL, Error: d.ErrorMessage}
}

// Bus fans events out to subscribers. The zero value is not usable; a nil
// *Bus accepts and drops events, so publishers need no checks.
type Bus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

// NewBus returns an empty bus.
func NewBus() *Bus { return &Bus{subs: make(map[chan Event]struct{})} }

// Publish delivers e to every subscriber without waiting. A subscriber whose
// buffer is full misses the event; subscribers treat events as hints to
// re-read state, so a missed one is corrected by the next.
func (b *Bus) Publish(e Event) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribe returns a channel of future events and a function that ends the
// subscription and closes the channel.
func (b *Bus) Subscribe(buffer int) (<-chan Event, func()) {
	ch := make(chan Event, buffer)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			b.mu.Unlock()
			close(ch)
		})
	}
}
