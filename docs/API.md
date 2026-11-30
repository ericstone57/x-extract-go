# X-Extract API Documentation

## Base URL

```
http://localhost:8080/api/v1
```

## Authentication

Local-only installs do not require HTTP API authentication by default. If you
also expose the HTTP API, set `remote.enabled: true` and `remote.auth_token` in
config. The API then accepts the token in any of these forms:

```bash
Authorization: Bearer <token>
X-Remote-Token: <token>
Cookie: x_extract_remote_token=<token>
?token=<token>
```

Telegram bot remote control does not require exposing the HTTP API.

## Telegram Bot Remote Control

Enable outbound Telegram polling to control a home server without opening an
inbound port:

```yaml
queue:
  auto_exit_on_empty: false

remote:
  send_provider: telegram
  telegram_bot_enabled: true
  telegram_bot_token: "123456:bot-token"
  telegram_chat_id: "123456789"
  telegram_allowed_chat_ids:
    - 123456789
```

Supported bot actions:

```text
Forward a post/link       Queue any URLs found in the message
/add <url>                Queue a link
/crawl <account_url>      Queue an account or timeline URL
/tasks                    Browse all task history with Previous/Next
/active                   Show active downloads
/search <text>            Search captions, source URLs, and task IDs
/status                   Alias for /tasks
/status <id>              Show one task
/files [text or task_id]   Browse durable file history
/send <id> [file_id ...]  Send files back through Telegram
/cancel <id>              Cancel queued/running task
/retry <id>               Retry failed/cancelled task
```

Only configured chat IDs can control the bot. Unauthorized chats are ignored.

### Apple Shortcuts `sendMessage` Compatibility

Messages created by calling Telegram's real Bot API `sendMessage` with the same
bot token are outgoing bot messages, so Telegram does not return them to the bot
through polling. For Shortcuts, post the same form body to x-extract instead:

```text
POST http://localhost:9091/bot<BOT_TOKEN>/sendMessage
Content-Type: application/x-www-form-urlencoded

chat_id=<CHAT_ID>&text=<URL>&disable_web_page_preview=false
```

x-extract validates the bot token and allowed `chat_id`, queues any URLs found
in `text`, then forwards the visible message to Telegram.

## Endpoints

### Health Check

#### GET /health

Returns the health status of the application.

**Response:**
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

Returns readiness status for load balancers.

**Response:**
```json
{
  "status": "ready"
}
```

### Downloads

#### POST /api/v1/downloads

Add a new download to the queue.

**Request Body:**
```json
{
  "url": "https://x.com/user/status/123456789",
  "platform": "x",
  "mode": "default"
}
```

**Parameters:**
- `url` (required): The URL to download
- `platform` (optional): Platform type (`x`, `telegram`, `instagram`, `threads`, or `gallery`). Auto-detected if not provided.
- `mode` (optional): Download mode (`default`, `single`, `group`). Default: `default`

Note: `threads` currently supports individual post URLs like `https://www.threads.com/@user/post/SHORTCODE`.

**Response:** `201 Created`
```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "url": "https://x.com/user/status/123456789",
  "platform": "x",
  "status": "queued",
  "mode": "default",
  "priority": 0,
  "retry_count": 0,
  "created_at": "2024-01-14T10:30:00Z",
  "updated_at": "2024-01-14T10:30:00Z"
}
```

#### GET /api/v1/downloads

List all downloads with optional filtering.

**Query Parameters:**
- `status` (optional): Filter by status (`queued`, `processing`, `completed`, `failed`, `cancelled`)
- `platform` (optional): Filter by platform (`x`, `telegram`, `instagram`, `threads`, `gallery`)

**Response:** `200 OK`
```json
[
  {
    "id": "550e8400-e29b-41d4-a716-446655440000",
    "url": "https://x.com/user/status/123456789",
    "platform": "x",
    "status": "completed",
    "mode": "default",
    "file_path": "/path/to/downloaded/file.mp4",
    "created_at": "2024-01-14T10:30:00Z",
    "completed_at": "2024-01-14T10:31:00Z"
  }
]
```

#### GET /api/v1/downloads/:id

Get details of a specific download.

**Response:** `200 OK`
```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "url": "https://x.com/user/status/123456789",
  "platform": "x",
  "status": "completed",
  "mode": "default",
  "priority": 0,
  "retry_count": 0,
  "file_path": "/path/to/downloaded/file.mp4",
  "metadata": "{\"files\":[\"file.mp4\"]}",
  "created_at": "2024-01-14T10:30:00Z",
  "started_at": "2024-01-14T10:30:05Z",
  "completed_at": "2024-01-14T10:31:00Z"
}
```

#### GET /api/v1/downloads/:id/files

List files produced by a completed download.

**Response:** `200 OK`
```json
{
  "download_id": "550e8400",
  "files": [
    {
      "id": "0",
      "name": "file.mp4",
      "path": "/Users/me/Downloads/x-download/completed/file.mp4",
      "size": 1048576,
      "content_type": "video/mp4",
      "previewable": true,
      "preview_url": "/api/v1/downloads/550e8400/files/0/preview",
      "download_url": "/api/v1/downloads/550e8400/files/0/download",
      "modified_at": "2026-06-29T10:30:00Z"
    }
  ]
}
```

#### GET /api/v1/downloads/:id/files/:file_id/preview

Preview an image, video, audio, text, or JSON file in the browser. Preview
responses are limited by `remote.max_preview_size`.

#### GET /api/v1/downloads/:id/files/:file_id/download

Download a completed file as an attachment.

#### POST /api/v1/downloads/:id/send

Send completed files through the configured remote sender. When
`remote.send_provider: telegram`, the server sends documents through Telegram
Bot API using `remote.telegram_bot_token` and `remote.telegram_chat_id`.

**Request Body:**
```json
{
  "file_ids": ["0", "1"]
}
```

If `file_ids` is omitted, all files for the download are sent.

**Response:** `200 OK`
```json
{
  "message": "files sent",
  "sent": 2
}
```

#### GET /api/v1/downloads/stats

Get download statistics.

**Response:** `200 OK`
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

#### POST /api/v1/downloads/:id/cancel

Cancel a queued or processing download.

**Response:** `200 OK`
```json
{
  "message": "download cancelled"
}
```

#### POST /api/v1/downloads/:id/retry

Retry a failed download.

**Response:** `200 OK`
```json
{
  "message": "download queued for retry"
}
```

### Maintenance

#### POST /api/v1/eagle/import-pending

Imports what never reached Eagle: completed tasks that have no Eagle record and whose files are all still at the top of `completed/`, and media files there that no task refers to and that have an `.info.json` (files in the imported subfolder are never sent again). Eagle is searched for each source link first; existing items are recorded on the task (`linked`) or, for task-less files, counted as `already_in_eagle`: a file whose type and size match one of those items is moved to the imported subfolder (when `move_on_success` is on) and not sent again, and any other file stays and is named in `errors`.

Body (all optional): `{"dry_run": true, "batch_size": 5}`. `dry_run` only lists, without contacting Eagle; `batch_size` is the number of files per Eagle `item/add` call (default `eagle.batch_size`).

The response lists `pending` entries, each with `kind` (`task`; `shared`: its files are in Eagle through task `shared_with`, whose items get recorded; `files`: task-less files grouped by source link, no `id`; `conflict`: shares only some files with an imported task, left alone), `id`, `url` and `files`. A real run adds the counts `imported`, `linked`, `already_in_eagle`, `skipped`, `failed`, and `errors`. The request lasts until the imports finish.

#### POST /api/v1/maintenance/telegram-captions

Fills empty captions of completed Telegram downloads from the message cache, in the `.info.json` sidecars (`sidecars`) and task metadata (`tasks`). Body `{"dry_run": true}` reports without writing.

### Events

#### GET /api/v1/events

A [server-sent events](https://developer.mozilla.org/docs/Web/API/Server-sent_events) stream of task changes. It opens with a `ready` event, then sends one `task` event per committed change. A comment line is sent every 25 seconds to keep idle connections open. With `remote.auth_token` set, pass the token as `?token=` because `EventSource` cannot send headers.

```
event: ready
data: {}

event: task
data: {"kind":"task.changed","task_id":"0b6f…","status":"completed","platform":"x","url":"https://x.com/user/status/123"}

event: task
data: {"kind":"task.deleted","task_id":"0b6f…"}
```

`status`, `platform` and `url` are present when the change came with the whole task; changes that only touch Eagle state or caption metadata carry just `task_id`. Treat each event as a hint to re-read what you display: a client that falls behind may miss events.

```bash
curl -N http://localhost:9091/api/v1/events
```

### Logs

#### GET /api/v1/logs/categories

Get available log categories.

**Response:** `200 OK`
```json
{
  "categories": ["app", "download", "stderr", "queue", "error"]
}
```

#### GET /api/v1/logs/:category

Get logs for a specific category.

**Query Parameters:**
- `date` (optional): Date in YYYYMMDD format (default: today)
- `limit` (optional): Maximum number of entries (default: 100)

**Response:** `200 OK`
```json
{
  "category": "general",
  "date": "20260127",
  "entries": [
    {
      "timestamp": "2026-01-27T10:30:00Z",
      "level": "info",
      "message": "Server started",
      "caller": "main.go:45"
    }
  ]
}
```

#### GET /api/v1/logs/:category/search

Search logs for a specific term.

**Query Parameters:**
- `q` (required): Search query
- `date` (optional): Date in YYYYMMDD format

**Response:** `200 OK`
```json
{
  "category": "error",
  "query": "failed",
  "matches": [...]
}
```

#### GET /api/v1/logs/:category/export

Export logs as a downloadable file.

**Query Parameters:**
- `date` (optional): Date in YYYYMMDD format

**Response:** `200 OK` (text/plain file download)

## Error Responses

All endpoints may return the following error responses:

### 400 Bad Request
```json
{
  "error": "invalid request parameters"
}
```

### 404 Not Found
```json
{
  "error": "download not found"
}
```

### 500 Internal Server Error
```json
{
  "error": "internal server error"
}
```

## Rate Limiting

Currently, there is no rate limiting. This may be added in future versions.

## Webhooks

There are no outgoing webhooks. Follow `GET /api/v1/events` to react to task changes.

## Examples

### cURL Examples

```bash
# Add a download
curl -X POST http://localhost:8080/api/v1/downloads \
  -H "Content-Type: application/json" \
  -d '{"url": "https://x.com/user/status/123"}'

# List all downloads
curl http://localhost:8080/api/v1/downloads

# List completed downloads
curl http://localhost:8080/api/v1/downloads?status=completed

# Get download details
curl http://localhost:8080/api/v1/downloads/550e8400-e29b-41d4-a716-446655440000

# Get statistics
curl http://localhost:8080/api/v1/downloads/stats

# Cancel download
curl -X POST http://localhost:8080/api/v1/downloads/550e8400-e29b-41d4-a716-446655440000/cancel

# Retry download
curl -X POST http://localhost:8080/api/v1/downloads/550e8400-e29b-41d4-a716-446655440000/retry
```

### Eagle thumbnail previews

`GET /api/v1/catalog/files/:id/thumbnail` returns a raster preview for a persistent file record with a linked/imported Eagle destination. It uses the same remote authentication as other API routes. The backend checks the recorded library and item through Eagle Web API v2 (`library/info`, `item/get`). v2 has no thumbnail endpoint, so it then lists only that item's own folder (`<library>/images/<id>.info/`) and reads Eagle's generated `<name>_thumbnail.png`, or the original image when Eagle made no preview. It never scans other Eagle storage or substitutes an original video for a thumbnail.

Successful previews are cached under `$base_dir/cache/eagle-thumbnails` (at most 256 MiB / 4096 entries; oldest entries evicted). Cached previews remain available without Eagle and after task/local-file deletion while the file record remains. PNG, JPEG, GIF, and WebP previews (Eagle writes its `_thumbnail.png` files as WebP) up to 8 MiB / 40 million pixels are supported. Two bounded workers and an eight-second response deadline prevent stalled storage from accumulating unbounded reads.

Responses: 200 image, 304 unchanged, 404 no linked file, 403 with `thumbnail_access_denied` when the OS blocks the file, 503 unavailable library/image, or 504 storage timeout. No raw storage paths are exposed in errors.
