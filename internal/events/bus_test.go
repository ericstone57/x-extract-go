package events

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestBusFansOutAndDropsForSlowSubscribers(t *testing.T) {
	b := NewBus()
	fast, stopFast := b.Subscribe(4)
	slow, stopSlow := b.Subscribe(1)
	defer stopSlow()

	d := domain.NewDownload("https://x.com/a/status/1", domain.PlatformX, domain.ModeDefault)
	b.Publish(Changed(d))
	b.Publish(Event{Kind: TaskDeleted, TaskID: d.ID})

	assert.Equal(t, Event{Kind: TaskChanged, TaskID: d.ID, Status: domain.StatusQueued, Platform: domain.PlatformX, URL: d.URL}, <-fast)
	assert.Equal(t, TaskDeleted, (<-fast).Kind)
	assert.Equal(t, TaskChanged, (<-slow).Kind) // the second event was dropped, not blocked on
	assert.Len(t, slow, 0)

	stopFast()
	stopFast() // safe twice
	_, open := <-fast
	assert.False(t, open)
	b.Publish(Event{Kind: TaskChanged}) // no panic after unsubscribe
	var nilBus *Bus
	nilBus.Publish(Event{})
}
