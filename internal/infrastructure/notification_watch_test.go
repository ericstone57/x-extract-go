package infrastructure

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

func TestWatchNotifiesOncePerTransition(t *testing.T) {
	bus := events.NewBus()
	n := NewNotificationService(&domain.NotificationConfig{}, logger.Nop())
	sent := make(chan string, 10)
	n.send = func(title, _ string) error { sent <- title; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { n.Watch(ctx, bus); close(done) }()

	task := func(status domain.DownloadStatus) events.Event {
		return events.Event{Kind: events.TaskChanged, TaskID: "t1", Status: status, URL: "https://x.com/a/status/1", Platform: domain.PlatformX}
	}
	// Wait until Watch has subscribed: publish until the first event lands.
	require.Eventually(t, func() bool {
		bus.Publish(task(domain.StatusProcessing))
		return len(sent) > 0
	}, 2*time.Second, 10*time.Millisecond)
	bus.Publish(task(domain.StatusProcessing))                        // retry: same status, no repeat
	bus.Publish(events.Event{Kind: events.TaskChanged, TaskID: "t1"}) // Eagle state: no status
	bus.Publish(task(domain.StatusCompleted))
	bus.Publish(task(domain.StatusQueued)) // queued is silent

	got := []string{<-sent, <-sent}
	assert.Equal(t, []string{"Download Started", "Download Completed"}, got)
	cancel()
	<-done
	assert.Len(t, sent, 0)
}

func TestWatchSkipsRecordsCreatedAlreadyCompleted(t *testing.T) {
	bus := events.NewBus()
	n := NewNotificationService(&domain.NotificationConfig{}, logger.Nop())
	sent := make(chan string, 10)
	n.send = func(title, _ string) error { sent <- title; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go n.Watch(ctx, bus)

	probe := events.Event{Kind: events.TaskChanged, TaskID: "probe", Status: domain.StatusProcessing}
	require.Eventually(t, func() bool { bus.Publish(probe); return len(sent) > 0 }, 2*time.Second, 10*time.Millisecond)
	<-sent
	bus.Publish(events.Event{Kind: events.TaskChanged, TaskID: "found-on-disk", Status: domain.StatusCompleted})
	bus.Publish(events.Event{Kind: events.TaskChanged, TaskID: "probe", Status: domain.StatusFailed})
	assert.Equal(t, "Download Failed", <-sent)
	assert.Len(t, sent, 0)
}
