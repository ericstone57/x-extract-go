# X-Extract API Documentation

## Base URL

```
http://localhost:9091/api/v1
```

The host and port come from `server.host` and `server.port` (default
`localhost:9091`). The same server also serves the dashboard at `/`.

## Authentication

With `remote.auth_token` empty (the default), no route needs a token. Once it is
set, every `/api/v1/*` route requires it, in any of these forms:

```text
Authorization: Bearer <token>
X-Remote-Token: <token>
Cookie: x_extract_remote_token=<token>
?token=<token>
```

A missing or wrong token gets `401 {"error": "remote auth token required"}`.
`/health`, `/ready`, the dashboard files and the Shortcuts route below are not
behind the token.

The server refuses to start without a token when `remote.enabled` is true or
when `server.host` is not a loopback address. `remote.allowed_origins` limits
which browser origins get CORS access with credentials; when it is empty, any
origin may call the API, but only with an explicit token.

Telegram bot remote control polls Telegram and does not need the HTTP API to be
reachable. See [TELEGRAM_BOT.md](TELEGRAM_BOT.md) for its setup and commands.

## Apple Shortcuts `sendMessage` Compatibility

#### POST /bot&lt;BOT_TOKEN&gt;/sendMessage

Messages created by calling Telegram's real Bot API `sendMessage` with the same
bot token are outgoing bot messages, so Telegram does not return them to the bot
through polling. For Shortcuts, post the same form body to x-extract instead:

```text
POST http://localhost:9091/bot<BOT_TOKEN>/sendMessage
Content-Type: application/x-www-form-urlencoded

chat_id=<CHAT_ID>&text=<URL>&disable_web_page_preview=false
```

x-extract checks the bot token against `remote.telegram_bot_token` (`401`
otherwise) and `chat_id` against `remote.telegram_allowed_chat_ids` or
`remote.telegram_chat_id` (`403` otherwise), queues any URLs found in `text`,
then forwards the message to Telegram. The response is Telegram-shaped:

```json
{
  "ok": true,
  "result": { "message_id": 42 },
  "queued": [{ "id": "…", "url": "…", "platform": "x", "status": "queued" }],
  "skipped": []
}
```

If forwarding fails, it answers `502` with `"ok": false`, still listing what was
queued.

## Endpoints

### Health Check

#### GET /health

```json
{
  "status": "ok",
  "version": "1.0.0",
  "queue": {
    "running": true
  }
}
```

#### GET /ready

`200 {"status": "ready"}` while the queue is running, otherwise
`503 {"status": "not ready", "reason": "queue manager not running"}`.

### Downloads

A download (task) has these fields:

```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "url": "https://x.com/user/status/123456789",
  "platform": "x",
  "status": "completed",
  "mode": "default",
  "priority": 0,
  "retry_count": 0,
  "error_message": "",
  "file_path": "$HOME/Downloads/x-download/completed/file.mp4",
  "metadata": "{\"files\":[\"file.mp4\"]}",
  "process_log": "…",
  "eagle": { "library": {…}, "import_status": "imported", "caption_status": "synced", "items": […], "checked_at": "…" },
  "created_at": "2026-01-14T10:30:00Z",
  "updated_at": "2026-01-14T10:31:00Z",
  "started_at": "2026-01-14T10:30:05Z",
  "completed_at": "2026-01-14T10:31:00Z"
}
```

`status` is `queued`, `processing`, `completed`, `failed` or `cancelled`.
`platform` is `x`, `telegram`, `instagram`, `threads` or `gallery`. Empty
optional fields (`error_message`, `file_path`, `metadata`, `process_log`,
`eagle`, `started_at`, `completed_at`) are left out.

#### POST /api/v1/downloads

Add a link to the queue.

```json
{
  "url": "https://x.com/user/status/123456789",
  "platform": "x",
  "mode": "default",
  "filters": "key=value|key=value"
}
```

- `url` (required)
- `platform` (optional): chosen from the URL when omitted
- `mode` (optional): `default`, `single` or `group` (Telegram album handling)
- `filters` (optional): gallery-dl options

**Response:** `201 Created` with the task. A link that is already queued or
processing, or already downloaded with its files still present (or in Eagle),
returns the existing task instead of a new one. An unsupported link, platform or
mode gets `400`.

#### GET /api/v1/downloads

List all tasks as a JSON array. Optional filters: `status`, `platform`.

#### GET /api/v1/downloads/stats

```json
{
  "total": 100,
  "queued": 5,
  "processing": 2,
  "completed": 85,
  "failed": 7,
  "cancelled": 1
}
```

#### GET /api/v1/downloads/:id

One task, or `404 {"error": "download not found"}`. Add `?include_log=false` to
leave out `process_log`.

#### GET /api/v1/downloads/:id/progress

Progress parsed from the task's log (`dl-<id>.log`). Values are strings as the
tool printed them; `files` is gallery-dl's file count.

```json
{
  "id": "550e8400-…",
  "percent": "31.7",
  "downloaded": "196.00 MB",
  "speed": "5.00 MB/s",
  "eta": "1m27s",
  "elapsed": "39s",
  "files": 0,
  "message": "…"
}
```

Before anything is logged, only `id` is returned.

#### GET /api/v1/downloads/:id/logs

The task's raw log as `text/plain`.

#### POST /api/v1/downloads/:id/cancel

Cancel a queued or processing task; a running tool is stopped.
`200 {"message": "download cancelled"}`; a task already completed or cancelled
gets `500` with the reason.

#### POST /api/v1/downloads/:id/retry

Queue a failed or cancelled task again. `200 {"message": "download queued for retry"}`;
a queued, processing or completed task gets `500` with the reason.

#### DELETE /api/v1/downloads/:id

Delete a task (not its files). A processing task cannot be deleted.
`200 {"message": "download deleted"}`.

#### POST /api/v1/downloads/:id/refresh-caption

For a completed Telegram task: fetch the message text again, update the caption
in the task metadata and fix the annotations of its Eagle items.

```json
{ "message": "…", "updated": 1, "unchanged": 0, "skipped": 0 }
```

`404` unknown task, `400` not a completed Telegram task, `409` another refresh
or Eagle job is running, `504` timeout, `502` other failures.

#### POST /api/v1/downloads/:id/eagle-link

For a completed task: find its files in Eagle and record the items on the task,
without importing anything. Returns
`{"message": "Eagle items linked and verified.", "eagle": {…}}`. `404` unknown
task, `409` an Eagle job is running, `502` other failures.

### Files of a Download

These routes work only for completed tasks (`400` otherwise).

#### GET /api/v1/downloads/:id/files

```json
{
  "download_id": "550e8400-…",
  "files": [
    {
      "id": "0",
      "name": "file.mp4",
      "path": "$HOME/Downloads/x-download/completed/file.mp4",
      "size": 1048576,
      "content_type": "video/mp4",
      "previewable": true,
      "preview_url": "/api/v1/downloads/550e8400-…/files/0/preview",
      "download_url": "/api/v1/downloads/550e8400-…/files/0/download",
      "modified_at": "2026-06-29T10:30:00Z"
    }
  ]
}
```

#### GET /api/v1/downloads/:id/files/:file_id/preview

Serve an image, video, audio, text or JSON file inline. `415` when it is not
previewable, `413` when larger than `remote.max_preview_size` (default 200 MiB).

#### GET /api/v1/downloads/:id/files/:file_id/download

Serve the file as an attachment.

#### POST /api/v1/downloads/:id/send

Send files through the configured sender. Only `remote.send_provider: telegram`
exists: files go to `remote.telegram_chat_id` (or, if that is empty, the first
of `remote.telegram_allowed_chat_ids`) as documents through the Bot API,
each up to `remote.send_max_file_size` (default 50 MiB).

```json
{ "file_ids": ["0", "1"] }
```

Without `file_ids`, all files are sent. `200 {"message": "files sent", "sent": 2}`;
`400` when no sender is configured or no file matches; `502` when Telegram
fails (with the count sent so far).

### Catalog (History)

The catalog keeps task and file history apart from whether the files are still
on disk.

#### GET /api/v1/catalog/tasks

#### GET /api/v1/catalog/files

Query parameters (all optional):

- `search`: up to 200 characters; tasks match title, link, uploader, caption and
  ID; files match name and source link
- `platform`: one of the registered platforms
- `view` (tasks only): `all` (default), `active`, `attention`, `finished` or
  `archived`; only `archived` shows archived tasks
- `task_id` (files only)
- `limit`: 1–100, default 50
- `cursor`: the `next_cursor` of the previous page

```json
{
  "items": [
    {
      "id": "…",
      "url": "…",
      "platform": "x",
      "title": "…",
      "status": "completed",
      "file_count": 1,
      "destination": "eagle",
      "caption_status": "synced",
      "import_status": "imported",
      "needs_attention": false,
      "archived": false,
      "created_at": "…",
      "updated_at": "…"
    }
  ],
  "next_cursor": "…",
  "total": 732
}
```

File items have `id`, `task_id`, `name`, `original_path`, `size`,
`content_type`, `source_url`, `platform`, `recorded_at`, `evidence` and
`destinations` (each with `id`, `file_id`, `kind`, `name`, `location`,
`external_id`, `status`, `imported_at`, `checked_at`).

#### POST /api/v1/catalog/tasks/:id/archive

Hide or show a finished task in the default views; file history is kept.
Body: `{"archived": true}` (required). A queued or processing task cannot be
archived (`409`).

#### POST /api/v1/catalog/files/:id/destinations

Record where a file was put by hand. This does not move or check the file.
Body: `{"name": "NAS", "location": "/Volumes/…", "external_id": "optional"}`;
`name` and `location` are required.

#### GET /api/v1/catalog/files/:id/thumbnail

Returns a raster preview for a file record with a linked or imported Eagle
destination. The backend checks the recorded library and item through Eagle Web
API v2 (`library/info`, `item/get`). v2 has no thumbnail endpoint, so it then
lists only that item's own folder (`<library>/images/<id>.info/`) and reads
Eagle's generated `<name>_thumbnail.png`, or the original image when Eagle made
no preview. It never scans other Eagle storage or substitutes an original video
for a thumbnail.

Successful previews are cached under `$base_dir/cache/eagle-thumbnails` (at most
256 MiB / 4096 entries; oldest entries evicted). Cached previews remain
available without Eagle and after task/local-file deletion while the file record
remains. PNG, JPEG, GIF and WebP previews (Eagle writes its `_thumbnail.png`
files as WebP) up to 8 MiB / 40 million pixels are supported. Two workers and an
eight-second deadline keep stalled storage from piling up reads.

Responses: `200` image (with an `ETag`), `304` unchanged, `404` no linked file,
`403` with `"code": "thumbnail_access_denied"` when the OS blocks the file, `503`
library or image unavailable, `504` storage timeout. Errors never include raw
storage paths.

### Maintenance

These are the server side of the CLI's `eagle-import` and `regenerate-metadata`.

#### POST /api/v1/eagle/import-pending

Imports what never reached Eagle: completed tasks that have no Eagle record and whose files are all still at the top of `completed/`, and media files there that no task refers to and that have an `.info.json` (files in the imported subfolder are never sent again). Eagle is searched for each source link first; existing items are recorded on the task (`linked`) or, for task-less files, counted as `already_in_eagle`: a file whose type and size match one of those items is moved to the imported subfolder (when `move_on_success` is on) and not sent again, and any other file stays and is named in `errors`.

Body (all optional): `{"dry_run": true, "batch_size": 5}`. `dry_run` only lists, without contacting Eagle; `batch_size` is the number of files per Eagle `item/add` call (default `eagle.batch_size`).

The response lists `pending` entries, each with `kind` (`task`; `shared`: its files are in Eagle through task `shared_with`, whose items get recorded; `files`: task-less files grouped by source link, no `id`; `conflict`: shares only some files with an imported task, left alone), `id`, `url` and `files`. A real run adds the counts `imported`, `linked`, `already_in_eagle`, `skipped`, `failed`, and `errors`. The request lasts until the imports finish; it fails with `503` if Eagle cannot be used.

#### POST /api/v1/maintenance/telegram-captions

Fills empty captions of completed Telegram downloads from the message cache, in the `.info.json` sidecars and the task metadata. Body `{"dry_run": true}` reports without writing. The response has `dry_run`, `sidecars` (files given a caption), `tasks` (task IDs updated) and, if any, `errors`.

### Events

#### GET /api/v1/events

A [server-sent events](https://developer.mozilla.org/docs/Web/API/Server-sent_events) stream of task changes. It opens with a `ready` event, then sends one `task` event per committed change. A comment line is sent every 25 seconds to keep idle connections open. With `remote.auth_token` set, pass the token as `?token=` (or the cookie) because `EventSource` cannot send headers.

```
event: ready
data: {}

event: task
data: {"kind":"task.changed","task_id":"0b6f…","status":"completed","platform":"x","url":"https://x.com/user/status/123"}

event: task
data: {"kind":"task.deleted","task_id":"0b6f…"}
```

`status`, `platform`, `url` and `error` are present when the change came with the whole task; changes that only touch Eagle state or caption metadata carry just `task_id`. Treat each event as a hint to re-read what you display: a client that falls behind may miss events.

```bash
curl -N http://localhost:9091/api/v1/events
```

### Logs

These read the daily files in `$base_dir/logs/` (see
[TROUBLESHOOTING.md](TROUBLESHOOTING.md#log-files)). Unknown categories get `400`.

#### GET /api/v1/logs/categories

```json
{
  "categories": ["app", "queue", "error"]
}
```

All three are JSON logs. A task's tool output is in its own `dl-<id>.log`
(see `GET /api/v1/downloads/:id/logs`).

#### GET /api/v1/logs/:category

- `date` (optional): `YYYY-MM-DD`, default today
- `limit` (optional): default 100, at most 1000

```json
{
  "category": "app",
  "date": "2026-01-27",
  "count": 1,
  "entries": [
    {
      "timestamp": "2026-01-27T10:30:00+08:00",
      "level": "info",
      "message": "Eagle auto-import completed",
      "category": "app",
      "fields": { "download_id": "…", "imported": 1 }
    }
  ]
}
```

#### GET /api/v1/logs/:category/search

- `q` (required)
- `date` (optional): `YYYY-MM-DD`
- `limit` (optional): default 100

Returns `{"category", "query", "count", "entries"}`.

#### GET /api/v1/logs/:category/export

Download that day's file (`date` as above) as `<category>-YYYYMMDD.log`.

## Error Responses

Errors are JSON with an `error` field, for example:

```json
{
  "error": "download not found"
}
```

Unknown `/api/*` paths get `404 {"error": "not found"}`. There is no rate
limiting and there are no outgoing webhooks; follow `GET /api/v1/events` to
react to task changes.

## Examples

```bash
# Add a download
curl -X POST http://localhost:9091/api/v1/downloads \
  -H "Content-Type: application/json" \
  -d '{"url": "https://x.com/user/status/123"}'

# List completed downloads
curl "http://localhost:9091/api/v1/downloads?status=completed"

# Get download details without the process log
curl "http://localhost:9091/api/v1/downloads/<id>?include_log=false"

# Statistics
curl http://localhost:9091/api/v1/downloads/stats

# Cancel, retry
curl -X POST http://localhost:9091/api/v1/downloads/<id>/cancel
curl -X POST http://localhost:9091/api/v1/downloads/<id>/retry

# With remote.auth_token set
curl -H "Authorization: Bearer $TOKEN" http://localhost:9091/api/v1/downloads/stats
```
