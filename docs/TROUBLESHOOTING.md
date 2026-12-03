# Troubleshooting Guide

Paths below use the defaults: config in `~/.config/x-extract-go/`, data
(`base_dir`) in `~/Downloads/x-download/`. Commands use the binaries installed
by `make deploy` in `~/.local/bin` (`x-extract-server`, `x-extract-cli`).

## Log Files

| What | Where |
| --- | --- |
| Application log (JSON, `logging.level`) | `$base_dir/logs/app-YYYYMMDD.log` |
| Queue events (JSON) | `$base_dir/logs/queue-YYYYMMDD.log` |
| Errors only (JSON) | `$base_dir/logs/error-YYYYMMDD.log` |
| Eagle imports | `$base_dir/logs/import-YYYYMMDD.log` |
| One task's tool output | `$base_dir/logs/dl-<task-id>.log` |
| launchd stdout/stderr | `~/Library/Logs/x-extract/launchd-stdout.log`, `launchd-stderr.log` |

Startup failures before logging is set up (a config error, for example) only
reach launchd's stderr file.

```bash
tail -f ~/Downloads/x-download/logs/app-$(date +%Y%m%d).log
x-extract-cli logs <task-id>          # a task's tool output
x-extract-cli server logs             # prints the launchd log paths
```

The dashboard's Logs page and `GET /api/v1/logs/:category` read the same files.

## Common Issues

### Server Won't Start

#### Port already in use
```
listen tcp localhost:9091: bind: address already in use
```

Another server is probably running (often the LaunchAgent):

```bash
x-extract-cli server status
lsof -iTCP:9091 -sTCP:LISTEN -P
```

Stop it (`x-extract-cli server stop`, or `make kill` for a stray process) or
change `server.port`.

#### Invalid configuration
```
Failed to load config: invalid configuration: ...
```

Fix the key the message names. Common ones:

- `remote.auth_token is required when server.host ("0.0.0.0") is reachable beyond this machine`:
  set `remote.auth_token`, or keep `server.host` at `localhost`/`127.0.0.1`.
- `remote auth token is required when remote.enabled is true`
- `telegram bot remote control requires telegram_allowed_chat_ids or telegram_chat_id`
- `relay.url must be an http(s) URL when relay.enabled is true` (see [RELAY.md](RELAY.md))

Config is read from, lowest to highest priority: built-in defaults,
`~/.config/x-extract-go/config.yaml` (created with comments if missing; the
directory follows `$XDG_CONFIG_HOME` when set), `$base_dir/config/config.yaml`,
then `XEXTRACT_*` environment variables (for example
`XEXTRACT_SERVER_PORT=9092`). A setting written as empty falls back to its
default.

#### Database locked
```
database is locked
```

The queue database is `~/.config/x-extract-go/queue.db` unless
`queue.database_path` says otherwise. Make sure only one server uses it
(`x-extract-cli server status`, `pgrep -fl x-extract-server`). The CLI never
opens the database, so it is never the culprit. Don't delete database files
while a server is running.

### Server Stops on Its Own

A server started by the CLI (or by running `x-extract-server` without flags)
exits after the queue has been empty for `queue.empty_wait_time` (default 30s)
when `queue.auto_exit_on_empty` is on. The LaunchAgent passes `-no-exit`, and
the relay keeps the server up too. For an always-on server, install the
LaunchAgent (see [DEPLOYMENT.md](DEPLOYMENT.md)) or set
`queue.auto_exit_on_empty: false`.

### Download Failures

#### yt-dlp, tdl, gallery-dl or ffmpeg not found

x-extract runs its own copies of the tools from its tools folder,
`download.bin_dir` (default `~/.config/x-extract-go/bin/`), and never looks
on `PATH`, so Homebrew or pip upgrades cannot change or break them:

| Tool | Source | Checked against |
|---|---|---|
| yt-dlp | official standalone build, GitHub releases | `SHA2-256SUMS` |
| tdl | official build, GitHub releases | `tdl_checksums.txt` |
| gallery-dl | installed with its dependencies into a standalone Python 3.13 ([python-build-standalone](https://github.com/astral-sh/python-build-standalone)) in `gallery-dl-env/` | the Python's `SHA256SUMS` |
| ffmpeg, ffprobe | static builds from [ffmpeg.martin-riedl.de](https://ffmpeg.martin-riedl.de) | each file's `.sha256` |

yt-dlp and gallery-dl run with `PATH` set to the tools folder followed by the
system folders (`/usr/bin:/bin:/usr/sbin:/sbin`), so they find this ffmpeg.
`versions.json` in the folder records what is installed.

At startup the server installs missing tools (`download.auto_install`, on by
default) and logs `Resolved external tool` or `External tool not available` in
the app log. Manage them from the repository:

```bash
make tools-status                # what is installed
make tools                       # install missing tools
make tools-update                # upgrade all to the configured versions
make tools-update TOOL=yt-dlp    # one tool
```

The same commands are `x-extract-cli tools status|install|update [tool...]`.
Versions follow `download.ytdlp_version`, `tdl_version` and
`gallerydl_version` (`latest` or a pinned version); ffmpeg always installs the
latest release. The running server picks up upgraded tools with its next
download.

To run a program of your own instead of the managed copy, set its full path in
`twitter.ytdlp_binary`, `telegram.tdl_binary` or `gallerydl.gallerydl_binary`.

#### X download fails with 403 or asks to log in
```
HTTP Error 403: Forbidden
```

Export your x.com cookies from the browser (Netscape cookie format) to
`$base_dir/cookies/x.com/default.cookie`, or point `twitter.cookie_file` at
the file.

#### Telegram: not authorized

Log tdl in with the session settings from the config (`telegram.profile`,
`telegram.storage_type`, `telegram.storage_path`; default profile `default`):

```bash
x-extract-cli tools tdl-login              # QR code login
x-extract-cli tools tdl-login --type code  # phone code
```

It stops the server during login and starts it again afterwards.

### Queue Issues

#### Downloads stuck in "processing"

1. Look at what the tool is doing: `x-extract-cli logs <task-id>` or the
   task's `dl-<task-id>.log`.
2. Cancel it, which stops the running tool, then retry:
   ```bash
   x-extract-cli cancel <task-id>
   x-extract-cli retry <task-id>
   ```
3. Restarting the server also helps: shutdown puts running tasks back in the
   queue, and at startup any task still "processing" after a crash is reset to
   "queued".
   ```bash
   make restart-service      # or: x-extract-cli server restart
   ```

Each platform runs one task at a time, so a long X timeline download holds up
other X links, but not Telegram ones.

#### Downloads stay "queued"

1. Check the server is running and its queue started:
   ```bash
   x-extract-cli server health     # /health and /ready
   ```
2. Make sure `download.auto_start_workers` is `true` (the default).
3. Look for errors in the app and error logs, then restart the server.

### Permission Issues

#### Downloads or eagle-import hang after a rebuild

macOS is waiting for an answer to "x-extract-server would like to access files
in your Downloads folder". Requests that list a folder under `~/Downloads`
block until someone clicks Allow (other requests still answer). Full Disk
Access is not needed. If it comes back after every `make dev`, the build is
not signed: `make build` should print "Signed with ...". Create the identity
with `./scripts/create-signing-cert.sh` (see [DEPLOYMENT.md](DEPLOYMENT.md)).
Keeping `download.base_dir` outside `~/Downloads`, `~/Documents` and
`~/Desktop` avoids the question altogether.

#### Cannot create directories
```
failed to create directory ...: permission denied
```

The server creates `base_dir` and its `config/`, `cookies/`, `incoming/`,
`completed/` and `logs/` folders. Check that `download.base_dir` points
somewhere you can write:

```bash
ls -ld ~/Downloads/x-download
```

#### Cannot write to database
```
attempt to write a readonly database
```

Check the owner and mode of `~/.config/x-extract-go/queue.db` (or
`queue.database_path`) and its folder. This usually means it was created by
another user, for example by running the server with `sudo`.

#### Dashboard thumbnails fail with `thumbnail_access_denied`

macOS refused the server read access to the Eagle library's files (for example
on another volume). Other features keep working; see the thumbnail notes in
[API.md](API.md#get-apiv1catalogfilesidthumbnail).

## macOS LaunchAgent Problems

Normal install, rebuild, upgrade, and service lifecycle guidance lives in the
[Deployment and Upgrade Guide](DEPLOYMENT.md). Use this section only when the
LaunchAgent is failing or stuck.

### Quick status check

```bash
x-extract-cli server status
# or
launchctl print gui/$(id -u)/com.x-extract.server | \
  grep -E "state|last exit|runs|pid"
```

Healthy output usually has `state = running` and a `pid`. If `runs` is climbing
every 10s, the service is in a restart loop: read
`~/Library/Logs/x-extract/launchd-stderr.log` and the error log.

### EX_CONFIG failures

If `launchctl list | grep x-extract` shows `78` or `launchctl print` shows
`last exit code = 78`, launchd usually refused to spawn the process before the
server code ran. Check:

1. The binary must be on local disk, not under `~/Library/Mobile Documents/`
   (iCloud Drive).
2. `StandardOutPath` and `StandardErrorPath` must not be under TCC-protected
   folders such as `~/Downloads`, `~/Documents`, or `~/Desktop`.

The installer in `scripts/install-service.sh` enforces both constraints. Re-run:

```bash
make install-service
```

### Service is not listening

```bash
curl -sS -o /dev/null -w "HTTP %{http_code}\n" http://localhost:9091/health
lsof -iTCP:9091 -sTCP:LISTEN -P
tail -f ~/Library/Logs/x-extract/launchd-stderr.log
```

## Debugging

### Enable Debug Logging

Set the level in config and restart:

```yaml
logging:
  level: debug
```

For a foreground run, the environment works too:

```bash
XEXTRACT_LOGGING_LEVEL=debug ~/.local/bin/x-extract-server -server-mode -no-exit
```

Stop the LaunchAgent first (see [DEPLOYMENT.md](DEPLOYMENT.md#foreground-run)).

### Check System Resources

```bash
df -h ~/Downloads/x-download          # disk space
ps aux | grep x-extract               # memory
lsof -p $(pgrep -f x-extract-server)  # open files
```

## Getting Help

When reporting a problem, include:

- The error message and the relevant log lines
- Your configuration, with tokens, chat IDs and cookies removed
- Steps to reproduce
- macOS and Go versions
