//go:build unix

package source

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCancelKillsTheToolAndItsChildren(t *testing.T) {
	for name, onLine := range map[string]func(string){"logged": nil, "streamed": func(string) {}} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			job := &Job{Log: &log}
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(200*time.Millisecond, cancel)
			start := time.Now()
			// The child sleep keeps the output open if only sh is killed.
			err := job.Exec(ctx, onLine, "sh", "-c", "sleep 30; echo done")
			require.Error(t, err)
			assert.Less(t, time.Since(start), 3*time.Second, "cancel waited for the child")
		})
	}
}
