# AGENTS.md

**Project-specific guidelines for AI coding agents**

---

## Build, Lint, and Test Commands

### Core Commands
```bash
make build              # Build server + CLI into ./bin (rebuilds the dashboard if its sources changed; signs them with SIGN_IDENTITY if present)
make build-dashboard    # Build the Next.js dashboard only (cd web-dashboard && bun run build)
make test               # Run all Go tests with race detection and coverage (coverage.txt)
make tools              # Install or upgrade the download tools in ~/.config/x-extract-go/bin (make tools-version lists them)
make help               # List every target
```

`make deploy` copies the binaries to `~/.local/bin`; `make dev`, `make kill`, `make install-service`, `make uninstall-service` and `make restart-service` act on the user's running server and LaunchAgent. Don't run those unless asked.

### Single Test
```bash
# Run one package
go test -v ./internal/domain/

# Run one test function
go test -v ./internal/domain/ -run TestDownload_MarkProcessing

# Run a package with coverage
go test -v -cover ./api/handlers/

# Hosted queue Worker (TypeScript, Bun)
cd deployments/cloudflare && bun test
```

### Lint and Format
```bash
make lint              # go vet and gofmt check
make fmt               # gofmt -w .
make clean             # Remove bin/, dist/, coverage and stray .log/.db files
```

### Dependencies
```bash
make deps              # go mod download && go mod tidy
```

---

## Code Style Guidelines

### Imports
- Standard library first, then third-party, then this module (`github.com/yourusername/x-extract-go/...`)
- Separate groups with a blank line; `gofmt` keeps each group sorted
```go
import (
    "context"
    "fmt"
    "log/slog"
    "net/http"

    "github.com/gin-gonic/gin"
    "github.com/google/uuid"

    "github.com/yourusername/x-extract-go/internal/domain"
)
```

### Naming Conventions
- **Packages**: lowercase, short, descriptive (`api`, `domain`, `infrastructure`, `source`, `sink`)
- **Interfaces**: name the role (`source.Source`, `sink.Sink`, `domain.DownloadRepository`)
- **Structs**: PascalCase, clear domain meaning (`Download`, `QueueManager`)
- **Variables/Fields**: camelCase, avoid abbreviations
- **Constants**: Go MixedCaps (`StatusQueued`, `botPageSize`), not SCREAMING_CASE
- **Error variables**: `Err` prefix (`ErrNotFound`, `ErrNotClaimed`)
- **Config structs**: `Config` suffix per section (`RemoteConfig`, `RelayConfig`)

### Error Handling
- Return errors to the caller; avoid logging at low levels
- Wrap with context and `%w`: `fmt.Errorf("create download: %w", err)`
- Check errors immediately with early return
```go
if err != nil {
    return fmt.Errorf("create download: %w", err)
}
```

### Types and Constants
- Use typed constants for status/enum values, defined in `internal/domain`
```go
type DownloadStatus string

const (
    StatusQueued     DownloadStatus = "queued"
    StatusProcessing DownloadStatus = "processing"
    StatusCompleted  DownloadStatus = "completed"
    StatusFailed     DownloadStatus = "failed"
    StatusCancelled  DownloadStatus = "cancelled"
)
```

### GORM Models
- JSON tags are snake_case: `json:"error_message,omitempty"`, `json:"created_at"`
- GORM tags: `gorm:"primaryKey"` for IDs, `gorm:"not null;index"` for constraints
- Pointer types for nullable fields (`*time.Time`), `omitempty` for optional ones
- Internal fields use `json:"-"` (e.g. `Download.ClaimID`)

### Configuration
- `domain.Config` sections use viper `mapstructure` tags; `domain.DefaultConfig()` is the only place defaults live
- `app.LoadConfig()` layers, later wins: defaults → `~/.config/x-extract-go/config.yaml` (honours `$XDG_CONFIG_HOME`; generated with comments if missing) → `$base_dir/config/config.yaml` (optional override) → `XEXTRACT_*` environment variables (`XEXTRACT_RELAY_WORKER_TOKEN` sets `relay.worker_token`)
- `$VAR`, `$HOME` and `~` are expanded in path settings; empty paths follow `download.base_dir` (default `~/Downloads/x-download`, with `completed/`, `incoming/`, `cookies/`, `logs/`, `config/`)
- A new key goes in the struct, `DefaultConfig()`, and `configs/config.yaml` (which `internal/app/config_loader.go` embeds via `configs.DefaultConfigYAML`); checks go in `validateConfig`

### Logging
- Use `pkg/logger.MultiLogger`; files are always written, as `{category}-YYYYMMDD.log` in `$base_dir/logs/` (or `download.logs_dir`)
- Categories, all JSON: `app` (configured level; errors are also copied to `error`), `queue` (queue lifecycle events), `error` (errors only)
- Each task's tool output goes to its own `dl-<task id>.log`, written by `source.Run`
- Loggers are standard `*slog.Logger`s: `multiLog.App()` for general messages, `LogQueueEvent`/`LogAppError` for the queue and error logs. Pass attributes as `slog.String(...)`, errors as `slog.Any("error", err)`; tests use `logger.Nop()`
- Keep to Go 1.21 APIs (CI builds with 1.21), e.g. no `slog.DiscardHandler` or `for range n`
- `middleware.Logger` logs each request, with bot tokens and `token` query values redacted

### HTTP Handlers (Gin)
- Return JSON: `c.JSON(http.StatusOK, gin.H{"key": "value"})`; errors as `gin.H{"error": "message"}` with a fitting status
- Use `c.Param("id")` for path params, `c.Query("q")` for query params
- Bind and validate request bodies early
- Middleware only recovers panics (`Recovery`), logs requests, applies CORS and, on `/api/v1`, `RemoteAuth`; each handler writes its own error responses

### Web Dashboard (Next.js)
- Located in `web-dashboard/` (Bun)
- Static export (`output: "export"`) to `web-dashboard/build`, built by `bun run build` / `make build-dashboard`
- Embedded via `web-dashboard/embed.go` (`go:embed all:build`) in the server binary
- Calls `/api/v1/*` and follows `GET /api/v1/events`

### Browser Extension and Tampermonkey
- When modifying any Tampermonkey userscript under `tampermonkey/*.js`, always bump the script's `// @version` metadata in the same change.
- When modifying Chrome extension code under `chrome-extension/`, bump `chrome-extension/manifest.json` version in the same change.

---

## Project Structure

```
x-extract-go/
├── api/
│   ├── router.go          # Routes, Apple Shortcuts endpoint, embedded dashboard
│   ├── handlers/          # download, file, catalog, thumbnail, events, log, health, Telegram Shortcut
│   └── middleware/        # RemoteAuth, CORS, request logger, recovery
├── cmd/
│   ├── server/main.go     # Server entrypoint (forks a daemon unless -server-mode; -no-exit)
│   └── cli/               # Thin API client (auto-starts server), plus local tools and eagle-rename
├── configs/               # Reference config.yaml
├── deployments/cloudflare/ # Hosted queue control plane (Cloudflare Worker + D1)
├── docs/                  # User docs (API, quickstart, Telegram bot, relay, ...)
├── internal/
│   ├── app/               # Services (QueueManager.Submit, DownloadManager, Relay, Telegram bot, config loader); sources.go registers platforms
│   ├── domain/            # Models, config, repository interfaces, catalog and telegram models
│   ├── source/            # Platform plugin contract (Source, Registry, Run) and shared file/exec helpers
│   │   ├── x/             # X/Twitter posts via yt-dlp (photo-only posts fall back to gallery-dl)
│   │   ├── telegram/      # Telegram messages via tdl, with caption cache
│   │   ├── threads/       # Threads posts via plain HTTP
│   │   └── gallery/       # gallery-dl: catch-all, X timelines, and Instagram (gallery.ForSites)
│   ├── sink/              # Delivery plugin contract (Sink); Eagle import is one, added in cmd/server
│   ├── events/            # Event bus: the repository publishes every committed task change
│   └── infrastructure/    # SQLite repo and catalog, notifications, import log; eagle/ (Web API v2 client), binmanager/ (download tools; never from PATH)
├── pkg/logger/            # MultiLogger (slog, daily files), LogReader
├── launchd/, scripts/     # macOS LaunchAgent plist and its install script
├── chrome-extension/, tampermonkey/ # Browser clients that queue links
└── web-dashboard/         # Next.js frontend (embedded via go:embed)
```

---

## Key Patterns

1. **Runner loops**: `QueueManager.Start` runs one loop per registered platform (`runner.go`). Each loop claims the platform's next queued task with `repo.Claim` (atomic queued → processing with a claim ID) and runs it, so a platform runs one task at a time while platforms run in parallel. A queued-task event wakes the loops; `queue.check_interval` is only the fallback
2. **Queue persistence**: SQLite with GORM (`queue.database_path`, default `~/.config/x-extract-go/queue.db`): `downloads`, `telegram_channels`, `telegram_message_cache`, `telegram_panels`, and the catalog projections `catalog_tasks`, `file_records`, `file_destinations`
3. **Config cascade**: defaults → `~/.config/x-extract-go/config.yaml` → `$base_dir/config/config.yaml` → `XEXTRACT_*` environment variables
4. **Multi-logger**: `app`, `queue` and `error` logs always written to `$base_dir/logs/{category}-YYYYMMDD.log`; per-task tool output in `dl-<task id>.log`
5. **Embedded dashboard**: Next.js static export embedded via `go:embed`
6. **Daemon mode**: `x-extract-server` forks itself into the background with `-server-mode`; the CLI auto-starts it (unless `--no-auto-start`). The LaunchAgent runs `-server-mode -no-exit`
7. **Thin CLI**: `cmd/cli` only talks to the server API (`client.go`); it never opens the database. Jobs that write tasks or Eagle (`eagle-import`, `regenerate-metadata`) are server endpoints. Only `tools` (binaries, tdl login), `eagle-rename` (Eagle library maintenance) and `server` (process and LaunchAgent control) run locally
8. **Auto-exit**: with `queue.auto_exit_on_empty` (default true) the server exits once the queue has been empty for `queue.empty_wait_time` (default 30s). `-no-exit` and `relay.enabled` turn it off; the Telegram bot does not
9. **Cancellation**: `CancelDownload` kills the running tool through the task's context, and every write a run makes goes through `repo.SaveClaimed`, which only succeeds while the task is still processing under that run's claim. A task cancelled, retried or reset meanwhile keeps the user's state and the run stops
10. **Shutdown and orphaned recovery**: Shutdown kills running downloads and puts them back to "queued" (through `SaveClaimed`, so a task the user changed meanwhile is left alone). On startup, any download still "processing" (after a crash) is reset to "queued"
11. **One way in**: API, CLI, Telegram bot, Apple Shortcuts and the relay all queue links through `QueueManager.Submit`, which routes with the source registry and deduplicates
12. **Platform plugins**: each platform is a `source.Source`; `source.Run` owns staging, the per-task log, moving files into `completed/`, `.info.json` sidecars and the task metadata
13. **Delivery plugins**: each destination is a `sink.Sink`. `DownloadManager` hands every completed task to its sinks in order, in the background; a failing sink is logged and never fails the download. Eagle auto-import is the `EagleImporter` sink, added only when `eagle.auto_import` is on
14. **Events, not polling**: the SQLite repository publishes an `events.Event` after every committed task write, holding its write lock so events arrive in commit order. The dashboard follows `GET /api/v1/events` (polling only while that stream is down), the Telegram panel re-renders on events, and desktop notifications subscribe to status transitions

---

## Adding a Platform

1. Create `internal/source/<name>/` with a type implementing `source.Source`:
   - `Platform()` returns its name (add a `domain.Platform` constant).
   - `Match(u)` claims its URLs (use `source.HostIs`).
   - `Download(ctx, job)` writes media into `job.Dir` (use `job.Exec` for tools, `job.Logf` for notes) and returns the files plus a `domain.MediaMetadata`.
   - Optionally `Validate(url)` to reject URLs it matches but cannot download, and `CompletedMatcher(url)` if its file names carry the post ID.
2. Register it in `internal/app/sources.go` before the gallery-dl catch-all.
3. Put any settings in its own config section and pass them to its constructor.

Nothing else (queue, dashboard, bot, Eagle import) needs to change.

## Adding a Destination

1. Implement `sink.Sink` (`Name()` and `Deliver(ctx, task)`). The task is completed and its files are in `completed/` (`task.FilePath`, plus the `files` list in `task.Metadata`).
2. Add it with `downloadMgr.AddSink(...)` in `cmd/server/main.go`, after the sinks it should follow.

## Hosted Queue (Relay)

`internal/app/relay.go` connects the server to a hosted queue (`docs/RELAY.md`, control plane in `deployments/cloudflare/`). With `relay.enabled`, it claims hosted tasks under a lease, submits each through `QueueManager.Submit`, renews the lease while the local task runs, and reports the result. The mapping from hosted to local task is in memory only: after a restart, leases expire, tasks are claimed again and `Submit`'s dedup returns the same local task. Keep the protocol document and both implementations in step.
