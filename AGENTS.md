# AGENTS.md

**Project-specific guidelines for AI coding agents**

---

## Build, Lint, and Test Commands

### Core Commands
```bash
make build              # Build server + CLI + Next.js dashboard
make build-dashboard    # Build Next.js dashboard only
make run-server         # Build and run server
make run-cli           # Build and run CLI
make test              # Run all tests with race detection and coverage
```

### Single Test
```bash
# Run specific test file
go test -v ./internal/domain/

# Run specific test function
go test -v ./internal/domain/ -run TestDownload_MarkProcessing

# Run tests in specific package with coverage
go test -v -cover ./api/handlers/
```

### Lint and Format
```bash
make lint              # Run go vet and check formatting
make fmt               # Format all Go code
make clean             # Clean build artifacts
```

### Docker
```bash
make docker-build       # Build multi-platform Docker image
make docker-build-local # Build for local platform only
make docker-up          # Start Docker Compose services
make docker-up-build    # Rebuild and start services
make docker-down        # Stop services
make docker-logs        # View Docker logs
make docker-status      # Show container status
make docker-clean       # Remove Docker resources
```

### Dependencies
```bash
make deps              # Download and tidy Go modules
make install-tools    # Install dev tools (golangci-lint)
```

---

## Code Style Guidelines

### Imports
- Use grouped imports with standard library first, then third-party
- Separate with blank line between groups
- Alphabetical within groups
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
- **Packages**: lowercase, short, descriptive (`api`, `domain`, `infra`)
- **Interfaces**: noun + er suffix (`Downloader`, `Repository`)
- **Structs**: PascalCase, clear domain meaning (`Download`, `QueueManager`)
- **Variables/Fields**: camelCase, avoid abbreviations
- **Constants**: SCREAMING_Snake_Case for values, camelCase for function-scoped
- **Error variables**: `Err` prefix (`ErrNotFound`)
- **Config structs**: `Config` suffix per domain

### Error Handling
- Return errors to caller; avoid logging at low levels
- Use `fmt.Errorf` with context: `fmt.Errorf("failed to %s: %w", action, err)`
- Wrap errors with `%w` for wrapping
- Check errors immediately with early return
```go
if err != nil {
    return fmt.Errorf("create download: %w", err)
}
```

### Types and Constants
- Use typed constants for status/enum values
- Define constants in domain package
- String constants for user-facing values
```go
type DownloadStatus string

const (
    StatusQueued     DownloadStatus = "queued"
    StatusProcessing DownloadStatus = "processing"
    StatusCompleted  DownloadStatus = "completed"
    StatusFailed     DownloadStatus = "failed"
)
```

### GORM Models
- JSON tags: `json:"field_name"` (camelCase)
- GORM tags: `gorm:"primaryKey"` for IDs, `gorm:"not null;index"` for constraints
- Use pointer types for nullable fields (`*time.Time`)
- JSON omitempty for optional fields

### Configuration
- Use viper with `mapstructure` tags
- XDG-based config: `~/.config/x-extract-go/config.yaml` (system), `$base_dir/config/config.yaml` (user override)
- Config loading via `app.LoadConfig()` with 3-level cascade (defaults → system → user override)
- Path expansion via `$HOME` and `~` in config values
- Dynamic subdirectory paths computed from BaseDir

### Logging
- Use `pkg/logger/MultiLogger` for topic-based structured logging (always enabled)
- Log categories: `app` (JSON, configured level), `queue` (JSON), `error` (JSON, errors only), `download` (raw text), `stderr` (raw text)
- Date-based files: `{category}-YYYYMMDD.log` in `$base_dir/logs/`
- Loggers are standard `*slog.Logger`s: `multiLog.App()` for general messages, `LogQueueEvent`/`LogAppError` for the queue and error logs. Pass attributes as `slog.String(...)`, errors as `slog.Any("error", err)`; tests use `logger.Nop()`
- Keep to Go 1.21 APIs (CI builds with 1.21), e.g. no `slog.DiscardHandler` or `for range n`
- Request context logging via middleware

### HTTP Handlers (Gin)
- Return JSON responses: `c.JSON(http.StatusOK, gin.H{"key": "value"}))`
- Use `c.Param("id")` for path params, `c.Query("q")` for query params
- Bind and validate request bodies early
- Centralized error handling via middleware

### Web Dashboard (Next.js)
- Located in `web-dashboard/`
- Static export with `bun run build`
- Embedded via `embed.go` in Go binary
- API calls to `/api/v1/*` endpoints

### Browser Extension and Tampermonkey
- When modifying any Tampermonkey userscript under `tampermonkey/*.js`, always bump the script's `// @version` metadata in the same change.
- When modifying Chrome extension code under `chrome-extension/`, bump `chrome-extension/manifest.json` version in the same change.

---

## Project Structure

```
x-extract-go/
├── api/                    # HTTP handlers, router, middleware
│   ├── router.go          # Routes + embedded dashboard
│   └── handlers/          # download, file, catalog, log handlers
├── cmd/
│   ├── server/main.go     # Server entrypoint (daemon mode)
│   └── cli/               # CLI commands (auto-starts server)
├── configs/               # Reference config.yaml
├── deployments/docker/    # Dockerfile, docker-compose
├── internal/
│   ├── app/               # Services (QueueManager.Submit, DownloadManager, ConfigLoader); sources.go registers platforms
│   ├── domain/            # Models, config, repository interfaces, telegram models
│   ├── source/            # Platform plugin contract (Source, Registry, Run) and shared file/exec helpers
│   │   ├── x/             # X/Twitter posts via yt-dlp (photo-only posts fall back to gallery-dl)
│   │   ├── telegram/      # Telegram messages via tdl, with caption cache
│   │   ├── threads/       # Threads posts via plain HTTP
│   │   └── gallery/       # gallery-dl: catch-all, X timelines, and Instagram (gallery.ForSites)
│   ├── sink/              # Delivery plugin contract (Sink); Eagle import is one, added in cmd/server
│   ├── events/            # Event bus: the repository publishes every committed task change
│   └── infrastructure/    # SQLite repo, Eagle client, notifications, binmanager, import log
├── pkg/logger/            # MultiLogger (slog, daily files), LogReader
└── web-dashboard/         # Next.js frontend (embedded via go:embed)
```

---

## Key Patterns

1. **Runner loops**: `QueueManager.Start` runs one loop per registered platform (`runner.go`). Each loop claims the platform's next queued task with `repo.Claim` (atomic queued → processing with a claim ID) and runs it, so a platform runs one task at a time while platforms run in parallel. A queued-task event wakes the loops; `queue.check_interval` is only the fallback
2. **Queue persistence**: SQLite with GORM for download queue (downloads, telegram_channels, telegram_message_cache)
3. **XDG config cascade**: `~/.config/x-extract-go/config.yaml` → `$base_dir/config/config.yaml` (user override)
4. **Multi-logger**: Topic-based logs always enabled in `$base_dir/logs/{topic}-YYYYMMDD.log`
5. **Embedded dashboard**: Next.js static export embedded via `go:embed`
6. **Daemon mode**: Server forks to background with `-server-mode` flag; CLI auto-starts server
7. **Thin CLI**: `cmd/cli` only talks to the server API (`client.go`); it never opens the database. Jobs that write tasks or Eagle (`eagle-import`, `regenerate-metadata`) are server endpoints. Only `tools` (binaries, tdl login) and `eagle-rename` (Eagle library maintenance) run locally
8. **Auto-exit**: Server exits when queue empty for `empty_wait_time` (default 30s)
9. **Cancellation**: `CancelDownload` kills the running tool through the task's context, and every write a run makes goes through `repo.SaveClaimed`, which only succeeds while the task is still processing under that run's claim. A task cancelled, retried or reset meanwhile keeps the user's state and the run stops
10. **Shutdown and orphaned recovery**: Shutdown kills running downloads and puts them back to "queued" (through `SaveClaimed`, so a task the user changed meanwhile is left alone). On startup, any download still "processing" (after a crash) is reset to "queued"
11. **One way in**: API, CLI, Telegram bot and Apple Shortcuts all queue links through `QueueManager.Submit`, which routes with the source registry and deduplicates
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
