# Hosted Queue and Relay

Run a small hosted queue (the *control plane*) so links can be added from anywhere, while downloads still run on your Mac. The Mac's server *relays*: it claims tasks from the hosted queue, downloads them in its normal local queue (Eagle import, dashboard and all), and reports the result back. It only makes outbound HTTPS requests, so nothing on the Mac is exposed to the internet.

```
 phone / Shortcut / script                      your Mac (x-extract-server, relay enabled)
          │  POST /api/tasks                                   │
          ▼                                                    │  POST /api/worker/claim     (lease)
 ┌───────────────────────┐   ◀──────────────────────────────────┤  POST /api/worker/tasks/:id/renew
 │ control plane         │                                     │  POST /api/worker/tasks/:id/complete
 │ (Cloudflare Worker+D1)│   ──────────────────────────────────▶  local queue → yt-dlp/tdl/gallery-dl → Eagle
 └───────────────────────┘
          ▲  GET /api/tasks/:id  (status and result)
```

`deployments/cloudflare/` is a ready-to-deploy control plane. Any server that implements the protocol below works too.

## Setup

1. Deploy the control plane (see `deployments/cloudflare/README.md`). Choose two secrets: a **client token** for adding links and a **worker token** for the Mac.
2. On the Mac, enable the relay in `config.yaml` (or with `XEXTRACT_RELAY_*` environment variables):

   ```yaml
   relay:
     enabled: true
     url: "https://x-extract-queue.<you>.workers.dev"
     worker_token: "<worker token>"
     worker_name: "mac"      # shown on claimed tasks; empty = host name
     poll_interval: 30s      # how often to ask for work when idle
     lease: 5m               # how long a claim lasts without renewal
     max_in_flight: 4        # tasks claimed but not yet finished
   ```

3. Restart the server. With the relay enabled it no longer exits when the local queue is empty. Add links from anywhere:

   ```bash
   curl -X POST https://x-extract-queue.<you>.workers.dev/api/tasks \
     -H "Authorization: Bearer <client token>" -H "Content-Type: application/json" \
     -d '{"url":"https://x.com/user/status/123"}'
   ```

## Protocol

All requests and responses are JSON. Every request carries `Authorization: Bearer <token>`: the client token for `/api/tasks*`, the worker token for `/api/worker/*`. A wrong or missing token gets `401 {"error": "..."}`. Errors always have the shape `{"error": "message"}`; a `409` also carries the task's current `"status"`. A body that is not a JSON object gets `400`; an unknown path gets `404`.

### Task

```json
{
  "id": "6f1c…",                  // assigned by the control plane
  "url": "https://x.com/user/status/123",
  "platform": "",                 // optional, as for the local API ("" = from the URL)
  "mode": "",                     // optional Telegram mode: "", "default", "single", "group"
  "filters": "",                  // optional gallery-dl options "key=value|key=value"
  "status": "queued",             // queued | processing | completed | failed | cancelled
  "worker": "",                   // name of the worker holding or last holding the task
  "lease_expires_at": null,       // RFC 3339, while processing
  "attempts": 0,                  // number of claims so far
  "error": "",                    // set when failed
  "result": null,                 // set on completion, see below
  "created_at": "2026-11-29T10:00:00Z",
  "updated_at": "2026-11-29T10:00:00Z"
}
```

`result` is what the worker reported: `{"local_id": "…", "title": "…", "files": ["user_123.mp4"]}`. Files stay on the worker; the result names them.

### Client endpoints (client token)

| Request | Response |
|---|---|
| `POST /api/tasks` with `{url, platform?, mode?, filters?}` | `201` the new task. `400` if `url` is not an http(s) URL. A URL that is already `queued` or `processing` returns that task with `200` instead of a duplicate. |
| `GET /api/tasks/:id` | `200` the task, `404` if unknown |
| `GET /api/tasks?status=&limit=` | `200 {"tasks": [...]}`, newest first, `limit` default 50, max 200. `400` for an unknown `status`. |
| `POST /api/tasks/:id/cancel` | `200` the task, now `cancelled`. `409 {"error", "status"}` if it already finished (`completed`, `failed`, `cancelled`). `404` if unknown. |

### Worker endpoints (worker token)

| Request | Response |
|---|---|
| `POST /api/worker/claim` with `{"worker": "mac", "lease_seconds": 300}` | `200 {"task": {...}}` with the task now `processing`, `worker` set, `lease_expires_at` = now + lease, `attempts` + 1. `204` (no body) when nothing is available. Claims the oldest `queued` task, or a `processing` task whose lease has expired (its worker vanished). Two claims never get the same task. |
| `POST /api/worker/tasks/:id/renew` with `{"worker", "lease_seconds"}` | `200 {"task": {...}}` with the lease extended. `409 {"error", "status"}` when the task is no longer `processing` under this worker (cancelled, or reclaimed after the lease expired); `status` is the task's current status, so a worker seeing `"cancelled"` stops the download. `404` if unknown. |
| `POST /api/worker/tasks/:id/complete` with `{"worker", "status": "completed" \| "failed", "error"?, "result"?}` | `200 {"task": {...}}` with the final state. Same `409`/`404` rules as renew. |

`worker` is required on every worker request (`400` without it). `complete` answers `400` when `status` is not `completed` or `failed`, or `result` is not an object. `lease_seconds` defaults to 300 and is clamped to 30–3600.

The worker renews each claimed task about every third of its lease. If it stops (crash, sleep, network loss), the lease runs out and another claim picks the task up again, so a task is never stranded. Claiming the same URL twice is safe for x-extract: the local queue recognises a URL it already has and returns that task.

## How x-extract works as a worker

`internal/app/relay.go` is the worker side; `deployments/cloudflare/src/index.ts` is the control plane. Keep both in step with this document.

- **Claiming.** On start, every `poll_interval`, and whenever a local task finishes, the server claims tasks until it gets `204` or holds `max_in_flight` of them. Each claimed task goes through the local queue's normal entry point with its `platform`, `mode` and `filters`, so a URL the server already has maps to that local task.
- **Renewing.** Every `lease / 3` it renews each task it holds. A `409` or `404` means the task is no longer its own, and it stops tracking it; if the `status` is `cancelled`, it also cancels the local download. The server only accepts a `lease` between 30s and 1h, matching the control plane's clamp.
- **Reporting.** When the local task ends it calls `complete`: `completed` with `result` = `{local_id, title, files}` (file names only), or `failed` with an `error`. A local task that failed, was cancelled on the Mac, or was deleted is reported as `failed`; so is a link the local queue rejects as unsupported. If queuing fails for another reason (say, the database is busy), the task is left alone and claimed again once its lease runs out. A report that fails on the network is retried on the next tick.
- **Restarts.** Which hosted task maps to which local task is kept in memory only. After a restart the leases run out, the tasks are claimed again, and the local queue's duplicate check returns the local task it already has.
