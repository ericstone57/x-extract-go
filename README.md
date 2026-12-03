# X-Extract Go

A download manager for X/Twitter, Telegram, Instagram, Threads and anything
else gallery-dl supports, built with Go. One local server owns the download
queue; a web dashboard, a CLI, a Telegram bot, Apple Shortcuts and a browser
extension all queue links through it. It replaces the legacy bash script
system.

## Features

- **Platform plugins**: X/Twitter posts via yt-dlp (photo-only posts fall back
  to gallery-dl), Telegram messages via tdl, Threads posts over plain HTTP,
  Instagram and X account timelines via gallery-dl, and gallery-dl as a
  catch-all for other sites
- **Persistent queue**: SQLite-backed; each platform runs one task at a time
  while platforms run in parallel; links are deduplicated
- **Web dashboard**: Next.js dashboard embedded in the server binary, updated
  live from a server-sent event stream
- **REST API** and a thin **CLI** that only talks to the server and starts it
  when needed
- **Eagle import**: optional automatic import of completed downloads into the
  Eagle app, plus a backfill command
- **Remote control**: Telegram bot (outbound polling, no open ports) and an
  optional hosted queue relay
- **Notifications**: desktop notifications (osascript on macOS, notify-send on
  Linux) when downloads finish
- **Managed tools**: yt-dlp, tdl and gallery-dl are installed automatically
  when missing
- **Logging**: `log/slog`, written to daily files under `$base_dir/logs/`

## Architecture

```
┌──────────────────────────────────────────────────────────────────┐
│ Clients: dashboard · CLI · REST API · Telegram bot · Shortcuts   │
│          · browser extension · hosted queue relay                │
└──────────────────────────────────────────────────────────────────┘
                               │  QueueManager.Submit
┌──────────────────────────────────────────────────────────────────┐
│ App: QueueManager (one runner loop per platform)                 │
│      DownloadManager → sinks (Eagle import)                      │
│      event bus → dashboard SSE, Telegram panel, notifications    │
└──────────────────────────────────────────────────────────────────┘
                               │
┌──────────────────────────────────────────────────────────────────┐
│ Sources: x (yt-dlp) · telegram (tdl) · threads (HTTP)            │
│          · instagram / catch-all (gallery-dl)                    │
│ Infrastructure: SQLite (GORM) · Eagle client · tool manager      │
└──────────────────────────────────────────────────────────────────┘
```

## Quick Start

See [docs/QUICKSTART.md](docs/QUICKSTART.md) for a step-by-step guide.

### Prerequisites

- Go 1.21 or higher, with a C toolchain (the SQLite driver uses cgo; on macOS
  the Xcode Command Line Tools)
- [Bun](https://bun.sh) to build the dashboard
- Nothing else: x-extract runs its own yt-dlp, tdl, gallery-dl (with its own
  Python) and ffmpeg from `~/.config/x-extract-go/bin/`, never copies on
  `PATH`. `make tools` installs them, `make tools-update` upgrades them

### Installation

```bash
git clone https://github.com/yourusername/x-extract-go.git
cd x-extract-go

make deps    # download Go modules
make build   # builds the dashboard and bin/x-extract-server, bin/x-extract-cli

# Start the server in the background (it forks and exits)
./bin/x-extract-server
```

Many users symlink `x-extract` to `x-extract-cli`; the CLI's help calls itself
`x-extract`.

### Configuration

Configuration is loaded in this order, later sources overriding earlier ones:

1. Built-in defaults (`internal/domain/config.go`)
2. `~/.config/x-extract-go/config.yaml` (or `$XDG_CONFIG_HOME/x-extract-go/`),
   created with comments on first run
3. `$base_dir/config/config.yaml`, if it exists
4. `XEXTRACT_*` environment variables, e.g. `XEXTRACT_SERVER_PORT=9092` sets
   `server.port`, `XEXTRACT_REMOTE_AUTH_TOKEN` sets `remote.auth_token`

`configs/config.yaml` is a commented reference of every option. Paths may use
`~` and `$HOME`.

Data lives under `download.base_dir` (default `$HOME/Downloads/x-download`):

```
$HOME/Downloads/x-download/
├── cookies/             # <site>/default.cookie (e.g. x.com/), telegram/ (tdl session)
├── incoming/            # downloads in progress
├── completed/           # finished downloads with .info.json sidecars
│   └── imported/        # files moved here after an Eagle import
├── logs/                # daily logs and per-task logs
├── cache/               # e.g. Eagle thumbnails
└── config/
    └── config.yaml      # optional override
```

The queue database is `~/.config/x-extract-go/queue.db` unless
`queue.database_path` is set.

**Basic configuration**:

```yaml
server:
  host: localhost
  port: 9091

download:
  base_dir: $HOME/Downloads/x-download
  max_retries: 3

queue:
  auto_exit_on_empty: true   # exit after empty_wait_time (30s) with nothing queued
  empty_wait_time: 30s

telegram:
  profile: default

notification:
  enabled: true
  method: osascript

logging:
  level: info
```

Binding `server.host` to anything other than a loopback address requires
`remote.auth_token`.

**Logs** (`$base_dir/logs/`):

- `app-YYYYMMDD.log` – application log at `logging.level` (JSON)
- `queue-YYYYMMDD.log` – queue lifecycle events (JSON)
- `error-YYYYMMDD.log` – errors only (JSON)
- `dl-<task id>.log` – output of the tools for one task
- `import-YYYYMMDD.log` – Eagle imports

### Deployment and Upgrades

On macOS the server can run as a LaunchAgent (binaries in `~/.local/bin`):

```bash
make install-service   # build, copy to ~/.local/bin, install and load the LaunchAgent
make dev               # rebuild, redeploy and restart after code changes
make uninstall-service
```

See the [Deployment and Upgrade Guide](docs/DEPLOYMENT.md) for upgrades,
service status, log locations and gallery-dl tuning.

## Usage

### Web Dashboard

Open `http://localhost:9091`. The dashboard shows statistics, the task list
with filters, task details with progress and files, and lets you add,
cancel, retry and delete downloads. It follows `GET /api/v1/events` and only
polls while that stream is down.

### Remote Control

For a home Mac that you want to control from elsewhere, enable the Telegram
bot. The server polls Telegram outbound, so you do not need to expose the
HTTP dashboard outside your home network.

```yaml
queue:
  auto_exit_on_empty: false

remote:
  send_provider: telegram
  telegram_bot_enabled: true
  telegram_bot_token: "<bot token>"
  telegram_chat_id: "<your chat id>"
  telegram_allowed_chat_ids:
    - <your chat id>
```

- Forward a post or link to the bot to queue it; `/add <url>` or
  `/crawl <account_url>` queue explicit links
- `/tasks` browses task history, `/active` shows work in progress, `/search`
  (or just type a caption or task ID) searches
- `/files` browses saved files; open a task → **Check available files** →
  **Send all files** (or one); `/send <id>` also works
- Apple Shortcuts that posted to the Telegram Bot API `sendMessage` can post
  the same form fields to `http://localhost:9091/bot<BOT_TOKEN>/sendMessage`,
  so x-extract queues the URL before forwarding the message to Telegram

Only chats listed in `telegram_allowed_chat_ids` or `telegram_chat_id` can
control the server. See the [Telegram bot guide](docs/TELEGRAM_BOT.md) and
[docs/TELEGRAM_SETUP.md](docs/TELEGRAM_SETUP.md).

To queue links from anywhere through a small hosted queue (Cloudflare Worker)
that your Mac relays from, see [docs/RELAY.md](docs/RELAY.md).

### Browser Integration

`chrome-extension/` adds a download button to X, Instagram and Threads posts
that sends the link to the local server. `tampermonkey/` holds userscripts
that add post metadata to the Eagle browser extension's captures.

### CLI

```bash
# Add a download (platform is detected from the URL)
x-extract-cli add "https://x.com/<user>/status/<id>"

# Add with a specific mode or platform
x-extract-cli add "https://t.me/<channel>/<id>" --mode single
x-extract-cli add "https://x.com/<user>/media" --filter retweets=false   # gallery-dl timeline

# List, inspect and manage downloads
x-extract-cli list --status completed
x-extract-cli stats
x-extract-cli get <download-id>
x-extract-cli logs <download-id>
x-extract-cli retry <download-id>
x-extract-cli cancel <download-id>

# Server control (direct process or LaunchAgent)
x-extract-cli server status|start|stop|restart|health|logs

# Download tools (run locally; also make tools / tools-update / tools-status)
x-extract-cli tools status
x-extract-cli tools install|update [yt-dlp|tdl|gallery-dl|ffmpeg]
x-extract-cli tools tdl-login

# Import completed downloads that are not in Eagle yet
x-extract-cli eagle-import --dry-run
x-extract-cli eagle-import

# Fill missing Telegram captions from the message cache
x-extract-cli regenerate-metadata --dry-run

# Find and fix Eagle item names that break file sync (runs locally)
x-extract-cli eagle-rename
```

The CLI is a client of the server: these commands call its API (starting the
server if needed, unless `--no-auto-start`), so the database and Eagle are only
ever written by the server. Only `tools`, `eagle-rename` and `server` run
locally. Use `--server` and `--token` to drive a server on another machine.

### Eagle Import

Set `eagle.auto_import: true` to import each newly completed download into
Eagle. The server uses Eagle's local API (Web API v2, `/api/v2`, Eagle 4.0
build 21 or later) and skips import when Eagle is not available, so downloads
still complete normally. Set `eagle.api_token` only when Eagle runs on another
machine; requests from localhost need no token. Imported files move to
`completed/imported/` (`eagle.move_on_success`).

`x-extract-cli eagle-import` imports what never reached Eagle, the same way
automatic import does:

- completed tasks with no Eagle record whose files are all still in
  `completed/` (their Eagle item IDs are recorded on the task);
- media files in `completed/` that no task refers to and that have an
  `.info.json`, as the old folder-based importer did.

Files already moved to `completed/imported/` are never sent again. Before
sending anything it searches Eagle for the source link (an older importer may
have added the files without a record): a task found there has those items
recorded instead, and a task-less file whose type and size match one of those
items is moved to `imported/` without being sent again. A task whose files
another task already holds in Eagle (two links that saved the same file) gets
that task's items. `--batch-size` (default 5) sets the files per Eagle call:
3–8 for a library on a NAS or spinning disk, 15–25 on a local SSD. Each run
appends to `$base_dir/logs/import-YYYYMMDD.log`, separated by a run ID so
separate runs do not mix.

### REST API

```bash
# Add a download
curl -X POST http://localhost:9091/api/v1/downloads \
  -H "Content-Type: application/json" \
  -d '{"url": "https://x.com/<user>/status/<id>"}'

# List downloads and statistics
curl http://localhost:9091/api/v1/downloads
curl http://localhost:9091/api/v1/downloads/stats

# Follow task changes (server-sent events)
curl -N http://localhost:9091/api/v1/events

# Health and readiness
curl http://localhost:9091/health
curl http://localhost:9091/ready
```

When `remote.auth_token` is set, `/api/v1` requires it (as a bearer token,
`X-Remote-Token` header, `token` query parameter or cookie). See the
[API Documentation](docs/API.md) for the complete reference.

## Development

```bash
make test       # go test -race with coverage (coverage.txt)
make lint       # go vet and gofmt check
make fmt        # format code
make build      # dashboard + both binaries into bin/

# Run the server in the foreground
./bin/x-extract-server -server-mode -no-exit
```

`make build` rebuilds the dashboard (`bun run build` in `web-dashboard/`) only
when its sources changed. `make help` lists all targets.

## Project Structure

```
x-extract-go/
├── api/                   # Gin router, handlers, middleware
├── cmd/
│   ├── server/            # Server entry point (daemon mode)
│   └── cli/               # CLI, an API client of the server
├── internal/
│   ├── app/               # QueueManager, DownloadManager, config loader, Eagle importer, Telegram bot, relay
│   ├── domain/            # Models, config, repository interfaces
│   ├── source/            # Platform plugins: x/, telegram/, threads/, gallery/
│   ├── sink/              # Delivery plugin contract (Eagle import is one)
│   ├── events/            # Event bus for committed task changes
│   └── infrastructure/    # SQLite repository, Eagle client, notifications, tool manager
├── pkg/logger/            # slog multi-logger and log reader
├── web-dashboard/         # Next.js dashboard (embedded via go:embed)
├── configs/               # Reference config.yaml
├── launchd/               # macOS LaunchAgent template
├── scripts/               # install-service.sh
├── chrome-extension/      # Browser extension
├── tampermonkey/          # Userscripts
├── deployments/cloudflare/  # Hosted queue (Cloudflare Worker)
└── docs/                  # Documentation
```

To add a platform or a delivery destination, see "Adding a Platform" and
"Adding a Destination" in [AGENTS.md](AGENTS.md).
