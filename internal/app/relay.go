package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
)

// Relay pulls tasks from a hosted queue into the local queue and reports
// their results back (protocol: docs/RELAY.md). It only makes outbound
// requests. A claimed task becomes an ordinary local task through Submit,
// so dedup, Eagle import and the dashboard work as for any other link.
//
// Which hosted task maps to which local task is kept in memory only. After
// a restart the hosted leases run out, the tasks are claimed again, and
// Submit maps each URL back to the local task it already has.
type Relay struct {
	config *domain.RelayConfig
	worker string
	http   *http.Client
	queue  *QueueManager
	tasks  *DownloadManager
	repo   domain.DownloadRepository
	bus    *events.Bus
	log    *slog.Logger

	mu       sync.Mutex
	inFlight map[string]string // hosted task ID -> local task ID
}

// NewRelay creates a relay for config; worker names this machine to the
// hosted queue.
func NewRelay(config *domain.RelayConfig, worker string, queue *QueueManager, tasks *DownloadManager, repo domain.DownloadRepository, bus *events.Bus, log *slog.Logger) *Relay {
	return &Relay{
		config:   config,
		worker:   worker,
		http:     &http.Client{Timeout: 30 * time.Second},
		queue:    queue,
		tasks:    tasks,
		repo:     repo,
		bus:      bus,
		log:      log,
		inFlight: make(map[string]string),
	}
}

// remoteTask is the part of a hosted task the relay uses.
type remoteTask struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Platform string `json:"platform"`
	Mode     string `json:"mode"`
	Filters  string `json:"filters"`
	Status   string `json:"status"`
}

type relayResult struct {
	LocalID string   `json:"local_id"`
	Title   string   `json:"title"`
	Files   []string `json:"files"`
}

// errLeaseLost is a 409 or 404 from the hosted queue: the task is no
// longer ours (or no longer exists).
type errLeaseLost struct{ status string }

func (e errLeaseLost) Error() string {
	return "task is no longer held by this worker (now " + e.status + ")"
}

// Run relays until ctx ends.
func (r *Relay) Run(ctx context.Context) {
	changes, stop := r.bus.Subscribe(256)
	defer stop()
	poll := time.NewTicker(r.config.PollInterval)
	defer poll.Stop()
	renew := time.NewTicker(r.config.Lease / 3)
	defer renew.Stop()
	r.log.Info("Relay started", slog.String("url", r.config.URL), slog.String("worker", r.worker))

	r.claim(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			r.finishDone(ctx) // in case an event was missed
			r.claim(ctx)
		case <-renew.C:
			r.renewAll(ctx)
		case e := <-changes:
			if e.Kind == events.TaskChanged && isFinal(e.Status) {
				r.finishDone(ctx)
				r.claim(ctx) // a slot may have opened
			}
		}
	}
}

func isFinal(s domain.DownloadStatus) bool {
	return s == domain.StatusCompleted || s == domain.StatusFailed || s == domain.StatusCancelled
}

// claim takes hosted tasks until none is left or max_in_flight is reached.
func (r *Relay) claim(ctx context.Context) {
	for ctx.Err() == nil && r.count() < r.config.MaxInFlight {
		var reply struct {
			Task *remoteTask `json:"task"`
		}
		status, err := r.post(ctx, "/api/worker/claim", r.leaseBody(), &reply)
		if err != nil {
			r.log.Warn("Relay claim failed", slog.Any("error", err))
			return
		}
		if status == http.StatusNoContent || reply.Task == nil {
			return
		}
		t := reply.Task
		local, err := r.queue.Submit(SubmitRequest{URL: t.URL, Platform: domain.Platform(t.Platform), Mode: domain.DownloadMode(t.Mode), Filters: t.Filters})
		if errors.Is(err, ErrInvalidLink) {
			r.log.Warn("Relay task rejected", slog.String("remote_id", t.ID), slog.String("url", t.URL), slog.Any("error", err))
			r.complete(ctx, t.ID, map[string]interface{}{"status": "failed", "error": err.Error()})
			continue
		}
		if err != nil {
			// Not the link's fault (say, the database is busy): leave it; the
			// lease runs out and the task is claimed again later.
			r.log.Warn("Relay could not queue task, will retry", slog.String("remote_id", t.ID), slog.Any("error", err))
			return
		}
		r.log.Info("Relay task claimed", slog.String("remote_id", t.ID), slog.String("local_id", local.ID), slog.String("url", t.URL))
		r.mu.Lock()
		r.inFlight[t.ID] = local.ID
		r.mu.Unlock()
	}
	r.finishDone(ctx) // a duplicate URL may already be complete locally
}

// finishDone reports every relayed task whose local task has finished.
func (r *Relay) finishDone(ctx context.Context) {
	for remoteID, localID := range r.snapshot() {
		local, err := r.repo.FindByID(localID)
		if errors.Is(err, domain.ErrNotFound) {
			r.forget(remoteID)
			r.complete(ctx, remoteID, map[string]interface{}{"status": "failed", "error": "the task was deleted on " + r.worker})
			continue
		}
		if err != nil || local == nil {
			continue // try again on the next tick
		}
		if !isFinal(local.Status) {
			continue
		}
		body := map[string]interface{}{"status": "completed", "result": resultOf(local)}
		switch local.Status {
		case domain.StatusFailed:
			body = map[string]interface{}{"status": "failed", "error": local.ErrorMessage}
		case domain.StatusCancelled:
			body = map[string]interface{}{"status": "failed", "error": "cancelled on " + r.worker}
		}
		if r.complete(ctx, remoteID, body) {
			r.forget(remoteID)
		}
	}
}

// complete reports a final state. It returns false when the report should
// be retried later (network or server error).
func (r *Relay) complete(ctx context.Context, remoteID string, body map[string]interface{}) bool {
	body["worker"] = r.worker
	_, err := r.post(ctx, "/api/worker/tasks/"+remoteID+"/complete", body, nil)
	var lost errLeaseLost
	switch {
	case err == nil:
		r.log.Info("Relay task reported", slog.String("remote_id", remoteID), slog.Any("status", body["status"]))
		return true
	case errors.As(err, &lost):
		return true // someone else holds it now; nothing to report
	default:
		r.log.Warn("Relay report failed, will retry", slog.String("remote_id", remoteID), slog.Any("error", err))
		return false
	}
}

// renewAll extends the lease of every task still running. A task cancelled
// on the hosted queue is cancelled here too.
func (r *Relay) renewAll(ctx context.Context) {
	for remoteID, localID := range r.snapshot() {
		_, err := r.post(ctx, "/api/worker/tasks/"+remoteID+"/renew", r.leaseBody(), nil)
		var lost errLeaseLost
		if !errors.As(err, &lost) {
			if err != nil {
				r.log.Warn("Relay renew failed", slog.String("remote_id", remoteID), slog.Any("error", err))
			}
			continue
		}
		r.forget(remoteID)
		if lost.status == "cancelled" {
			if err := r.tasks.CancelDownload(localID); err == nil {
				r.log.Info("Relay task cancelled remotely", slog.String("remote_id", remoteID), slog.String("local_id", localID))
			}
		}
	}
}

func resultOf(d *domain.Download) relayResult {
	result := relayResult{LocalID: d.ID, Title: infrastructure.DisplayTitle(d), Files: []string{}}
	var meta struct {
		Files []string `json:"files"`
	}
	_ = json.Unmarshal([]byte(d.Metadata), &meta)
	if len(meta.Files) == 0 && d.FilePath != "" {
		meta.Files = []string{d.FilePath}
	}
	for _, f := range meta.Files {
		result.Files = append(result.Files, filepath.Base(f))
	}
	return result
}

func (r *Relay) leaseBody() map[string]interface{} {
	return map[string]interface{}{"worker": r.worker, "lease_seconds": int(r.config.Lease.Seconds())}
}

func (r *Relay) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.inFlight)
}

func (r *Relay) snapshot() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.inFlight))
	for k, v := range r.inFlight {
		out[k] = v
	}
	return out
}

func (r *Relay) forget(remoteID string) {
	r.mu.Lock()
	delete(r.inFlight, remoteID)
	r.mu.Unlock()
}

// post sends a worker request. A 409 becomes errLeaseLost; other non-2xx
// statuses are errors.
func (r *Relay) post(ctx context.Context, path string, body, out interface{}) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(r.config.URL, "/")+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.config.WorkerToken)
	resp, err := r.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusNotFound {
		conflict := struct {
			Status string `json:"status"`
		}{Status: "missing"} // a 404 means the hosted task is gone
		_ = json.Unmarshal(payload, &conflict)
		return resp.StatusCode, errLeaseLost{status: conflict.Status}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("%s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.Unmarshal(payload, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s: unexpected response: %w", path, err)
		}
	}
	return resp.StatusCode, nil
}
