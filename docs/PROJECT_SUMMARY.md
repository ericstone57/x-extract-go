# X-Extract Go - Project Summary

## Overview

X-Extract Go is a Go rewrite of the legacy bash script-based download manager.
This document summarizes the architecture and the main components. For setup
and usage see the [README](../README.md); for conventions and extension points
see [AGENTS.md](../AGENTS.md).

## Architecture

### High-Level Design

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

### Package Structure

```
x-extract-go/
├── api/                   # Gin router, handlers, middleware (auth, CORS, logging, recovery)
├── cmd/
│   ├── server/            # Server entry point; forks into the background
│   └── cli/               # Cobra CLI, a client of the server API
├── internal/
│   ├── app/               # QueueManager, runner loops, DownloadManager, config loader,
│   │                      # Eagle importer, Telegram bot, relay, source registration
│   ├── domain/            # Models, config, repository interfaces
│   ├── source/            # Platform plugin contract and shared helpers
│   │   ├── x/             # X/Twitter via yt-dlp
│   │   ├── telegram/      # Telegram via tdl, with caption cache
│   │   ├── threads/       # Threads via plain HTTP
│   │   └── gallery/       # gallery-dl: catch-all, X timelines, Instagram
│   ├── sink/              # Delivery plugin contract
│   ├── events/            # Event bus for committed task changes
│   └── infrastructure/    # SQLite repository, Eagle client, binmanager,
│                          # notifications, import log
├── pkg/logger/            # slog MultiLogger (daily files), LogReader
├── web-dashboard/         # Next.js dashboard, embedded via go:embed
├── configs/               # Reference config.yaml
├── launchd/, scripts/     # macOS LaunchAgent template and installer
├── chrome-extension/      # Download button for X, Instagram and Threads
├── tampermonkey/          # Userscripts that enrich Eagle captures
├── deployments/cloudflare/  # Hosted queue (Cloudflare Worker), see RELAY.md
└── docs/
```

## Core Components

### 1. Domain Layer (`internal/domain/`)

- `Download` (the task): platform, mode (default, single, group), status
  lifecycle queued → processing → completed / failed / cancelled
- Configuration structs and defaults (`DefaultConfig` is the only place
  defaults live)
- Repository interfaces; Telegram channel, message cache and panel models;
  catalog records for files and their destinations

### 2. Application Layer (`internal/app/`)

- **QueueManager**: the one way in. API, CLI, Telegram bot, Shortcuts and the
  relay all call `Submit`, which routes the link to a source and deduplicates.
  `Start` runs one runner loop per platform: each claims its platform's next
  queued task atomically and runs it, so a platform runs one task at a time
  while platforms run in parallel. Task events wake the loops;
  `queue.check_interval` is a fallback. The server exits after
  `queue.empty_wait_time` with an empty queue unless auto-exit is off.
- **DownloadManager**: runs a task through its source, retrying up to
  `download.max_retries` times with `download.retry_delay` between attempts,
  then hands the completed task to its sinks in the background.
- **Cancellation and recovery**: cancelling kills the running tool; every
  write a run makes is conditional on it still owning the task. Shutdown
  requeues running tasks, and tasks left processing after a crash are requeued
  on startup.
- **EagleImporter**: the Eagle sink (when `eagle.auto_import` is on) and the
  backfill behind `x-extract-cli eagle-import`.
- **Telegram bot** and **relay**: remote control through outbound polling only.

### 3. Sources and Sinks (`internal/source/`, `internal/sink/`)

Each platform is a `source.Source`; `source.Run` handles staging in
`incoming/`, the per-task log, moving files to `completed/`, `.info.json`
sidecars and task metadata. Each destination is a `sink.Sink`; a failing sink
is logged and never fails the download.

### 4. Infrastructure (`internal/infrastructure/`)

- SQLite repository (GORM, auto-migrated). It publishes an event after every
  committed task write, in commit order.
- Eagle Web API v2 client
- binmanager: finds or installs yt-dlp, tdl and gallery-dl
- Desktop notifications (osascript, notify-send) driven by status events

### 5. API Layer (`api/`)

Gin router with `/health`, `/ready`, `/api/v1/downloads/...`,
`/api/v1/catalog/...`, `/api/v1/logs/...`, `/api/v1/events` (server-sent
events), the Eagle import and caption maintenance endpoints, the Shortcuts
`sendMessage` endpoint, and the embedded dashboard. See [API.md](API.md).

### 6. Web Dashboard (`web-dashboard/`)

Next.js static export embedded in the server binary: statistics, a task list
with filters, task details, files and logs, and add/cancel/retry/delete. It
follows the event stream and polls only while the stream is down.

### 7. CLI (`cmd/cli/`)

A thin client: `add`, `list`, `get`, `stats`, `logs`, `cancel`, `retry`,
`eagle-import` and `regenerate-metadata` call the server API, starting the
server if needed. `server` controls the server process or LaunchAgent;
`tools` and `eagle-rename` run locally. The CLI never opens the database.

## Configuration

Defaults, then `~/.config/x-extract-go/config.yaml` (created on first run),
then `$base_dir/config/config.yaml`, then `XEXTRACT_*` environment variables.
The server listens on `localhost:9091` by default. See the
[README](../README.md#configuration) and `configs/config.yaml`.

## Technology Stack

- **Language**: Go 1.21
- **Database**: SQLite with GORM
- **Web Framework**: Gin
- **CLI Framework**: Cobra
- **Configuration**: Viper (YAML)
- **Logging**: `log/slog`
- **Dashboard**: Next.js, built with Bun
- **External Tools**: yt-dlp, tdl, gallery-dl
- **Testing**: Go `testing` with testify

## Testing

Unit tests sit next to the code (`*_test.go`) in every package.

```bash
make test                                  # all packages, -race, coverage.txt
go test -v ./internal/app/ -run TestName   # one test
```

## Deployment

```bash
make build       # dashboard + bin/x-extract-server, bin/x-extract-cli
make deploy      # copy binaries to ~/.local/bin
```

On macOS, `make install-service` installs a LaunchAgent and `make dev`
rebuilds and restarts it. See [DEPLOYMENT.md](DEPLOYMENT.md).

## Migration from Bash Scripts

- Same download directory layout (`completed/`, `incoming/`, `cookies/`)
- Same `.info.json` metadata sidecars
- Same external tools
- `x-extract-cli eagle-import` also picks up task-less files in `completed/`
  that the old folder-based importer would have imported

## Security Considerations

- Binds to `localhost` by default. Binding to any other address requires
  `remote.auth_token`, which then protects `/api/v1`.
- The Telegram bot only accepts chats in `telegram_allowed_chat_ids` or
  `telegram_chat_id`.
- Remote access (bot, relay) uses outbound connections only.
- CORS origins are configurable with `remote.allowed_origins`.

## Maintenance

- **Logs**: daily files under `$base_dir/logs/` (`app-`, `queue-`, `error-`,
  `import-YYYYMMDD.log`) plus a `dl-<task id>.log` per task
- **Database**: `~/.config/x-extract-go/queue.db`, migrated automatically
- **Tools**: `x-extract-cli tools status` / `tools update`
- **Go modules**: `make deps`

## License

MIT License - See [LICENSE](../LICENSE) for details.
