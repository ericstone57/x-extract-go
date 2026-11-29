package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// fakeHostedQueue hands out its tasks once each and records what the
// worker sends back.
type fakeHostedQueue struct {
	mu        sync.Mutex
	tasks     []remoteTask
	renewals  map[string]int
	completed map[string]map[string]interface{}
	cancelled map[string]bool
}

func newFakeHostedQueue(tasks ...remoteTask) *fakeHostedQueue {
	return &fakeHostedQueue{tasks: tasks, renewals: map[string]int{}, completed: map[string]map[string]interface{}{}, cancelled: map[string]bool{}}
}

func (q *fakeHostedQueue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer worker-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body map[string]interface{}
	_ = json.NewDecoder(r.Body).Decode(&body)
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // api worker tasks <id> <action>
	switch {
	case r.URL.Path == "/api/worker/claim":
		if len(q.tasks) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		task := q.tasks[0]
		q.tasks = q.tasks[1:]
		task.Status = "processing"
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"task": task})
	case len(parts) == 5 && parts[4] == "renew":
		if q.cancelled[parts[3]] {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"not held","status":"cancelled"}`))
			return
		}
		q.renewals[parts[3]]++
		_, _ = w.Write([]byte(`{"task":{}}`))
	case len(parts) == 5 && parts[4] == "complete":
		q.completed[parts[3]] = body
		_, _ = w.Write([]byte(`{"task":{}}`))
	default:
		http.NotFound(w, r)
	}
}

func (q *fakeHostedQueue) report(id string) map[string]interface{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.completed[id]
}

func startRelay(t *testing.T, hosted http.Handler, src fileSource) (*DownloadManager, domain.DownloadRepository) {
	t.Helper()
	server := httptest.NewServer(hosted)
	t.Cleanup(server.Close)
	qm, dm, repo := startQueue(t, src)
	config := &domain.RelayConfig{URL: server.URL, WorkerToken: "worker-token", PollInterval: 20 * time.Millisecond, Lease: 60 * time.Millisecond, MaxInFlight: 2}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go NewRelay(config, "mac", qm, dm, repo, repo.Events, logger.Nop()).Run(ctx)
	return dm, repo
}

func TestRelayDownloadsClaimedTasksAndReportsResults(t *testing.T) {
	hosted := newFakeHostedQueue(
		remoteTask{ID: "r1", URL: "https://example.com/a"},
		remoteTask{ID: "r2", URL: "notaurl"},
	)
	startRelay(t, hosted, fileSource{})

	require.Eventually(t, func() bool { return hosted.report("r1") != nil && hosted.report("r2") != nil }, 5*time.Second, 10*time.Millisecond)
	ok := hosted.report("r1")
	assert.Equal(t, "completed", ok["status"])
	assert.Equal(t, "mac", ok["worker"])
	result := ok["result"].(map[string]interface{})
	assert.Equal(t, []interface{}{"a.jpg"}, result["files"])
	assert.NotEmpty(t, result["local_id"])

	bad := hosted.report("r2")
	assert.Equal(t, "failed", bad["status"])
	assert.Contains(t, bad["error"], "invalid link")
}

func TestRelayRenewsLeasesAndHonoursRemoteCancel(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	hosted := newFakeHostedQueue(remoteTask{ID: "r1", URL: "https://example.com/slow"})
	_, repo := startRelay(t, hosted, fileSource{block: block})

	require.Eventually(t, func() bool {
		hosted.mu.Lock()
		defer hosted.mu.Unlock()
		return hosted.renewals["r1"] >= 2
	}, 5*time.Second, 10*time.Millisecond, "the lease is renewed while the download runs")

	hosted.mu.Lock()
	hosted.cancelled["r1"] = true
	hosted.mu.Unlock()

	var local *domain.Download
	require.Eventually(t, func() bool {
		all, _ := repo.FindAll(map[string]interface{}{"url": "https://example.com/slow"})
		if len(all) == 1 {
			local = all[0]
		}
		return local != nil && local.Status == domain.StatusCancelled
	}, 5*time.Second, 10*time.Millisecond, "a remote cancel cancels the local task")
	assert.Nil(t, hosted.report("r1"), "nothing is reported for a task the queue took back")
}
