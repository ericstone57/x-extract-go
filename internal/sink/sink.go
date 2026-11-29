// Package sink defines where finished downloads are delivered.
//
// A Sink receives each task once it has completed and its files are in the
// library folder. Eagle is one; a folder sync, cloud storage or a chat
// upload would be others. Sinks are registered in cmd/server and run in the
// order given, after the task is already marked completed, so a failing sink
// never fails the download.
package sink

import (
	"context"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// Sink delivers a completed task's files.
type Sink interface {
	// Name identifies the sink in logs.
	Name() string
	// Deliver sends the task's files. It must be safe to call from several
	// goroutines; a sink that needs exclusive access serializes internally.
	// ctx has no deadline: a sink bounds its own work, so that time spent
	// waiting for its turn does not count against it.
	Deliver(ctx context.Context, task *domain.Download) error
}
