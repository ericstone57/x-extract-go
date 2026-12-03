# Quick Start Guide

Get X-Extract Go up and running in 5 minutes.

## Prerequisites

- **Go 1.21+** ([download](https://go.dev/dl/)) and a C toolchain for cgo (the
  SQLite driver needs it; on macOS install the Xcode Command Line Tools)
- **Bun** ([install](https://bun.sh)) to build the embedded dashboard

Nothing else needs installing. x-extract runs its own copies of the download
tools (**yt-dlp** for X, **tdl** for Telegram, **gallery-dl** for Instagram, X
timelines and other sites, and **ffmpeg**/**ffprobe**), kept in
`~/.config/x-extract-go/bin/`. Copies installed with Homebrew, pip or
otherwise are never used. `make tools` installs them; the server also
installs any that are missing when it starts.

## Installation

```bash
git clone https://github.com/yourusername/x-extract-go.git
cd x-extract-go

make deps    # download Go modules
make build   # build the dashboard and both binaries

ls bin/
# x-extract-cli
# x-extract-server
```

Optionally put the binaries on your `PATH` (`make deploy` copies them to
`~/.local/bin`) and add a short name:

```bash
make deploy
ln -s ~/.local/bin/x-extract-cli ~/.local/bin/x-extract
```

## Configuration

On first start the server writes a commented config file to
`~/.config/x-extract-go/config.yaml`. The defaults work as they are; edit that
file only to change them. [`configs/config.yaml`](../configs/config.yaml)
documents every option.

Common settings:

```yaml
server:
  host: localhost
  port: 9091

download:
  base_dir: ""        # empty = $HOME/Downloads/x-download

queue:
  auto_exit_on_empty: true   # stop the server after 30s with nothing to do

telegram:
  profile: default    # tdl session name
```

Settings can also come from `$base_dir/config/config.yaml` (overrides the
file above) and from `XEXTRACT_*` environment variables, e.g.
`XEXTRACT_SERVER_PORT=9092`.

The data directories (`incoming/`, `completed/`, `cookies/`, `logs/`,
`config/`) are created under `base_dir` automatically. The queue database is
`~/.config/x-extract-go/queue.db`.

### Telegram (optional)

Log tdl in with the session storage from your config:

```bash
x-extract-cli tools tdl-login
```

### Cookies (optional)

For posts that need a login, export your browser cookies for the site in
Netscape format and save them as `$base_dir/cookies/<site>/default.cookie`,
for example `~/Downloads/x-download/cookies/x.com/default.cookie` or
`.../cookies/instagram.com/default.cookie`.

## Running the Application

You usually don't start the server by hand: every CLI command starts it when
it isn't running. To start it yourself:

```bash
./bin/x-extract-server
# Server started as daemon (PID: 12345)
```

It forks into the background and, by default, exits once the queue has been
empty for 30 seconds. To run it in the foreground and keep it running:

```bash
./bin/x-extract-server -server-mode -no-exit
```

Server logs go to `$base_dir/logs/app-YYYYMMDD.log`. On macOS you can install
it as an always-on LaunchAgent with `make install-service`; see the
[Deployment and Upgrade Guide](DEPLOYMENT.md).

### Open the Dashboard

```
http://localhost:9091
```

The dashboard shows statistics, the download list and an add-download dialog.
It updates live.

## Your First Download

### Using the Dashboard

1. Open http://localhost:9091
2. Add a URL, for example:
   - X/Twitter: `https://x.com/<user>/status/<id>`
   - Telegram: `https://t.me/<channel>/<id>`
3. Watch it move from queued to completed. Files land in
   `~/Downloads/x-download/completed/`.

### Using the CLI

```bash
x-extract-cli add "https://x.com/<user>/status/<id>"
x-extract-cli list
x-extract-cli stats
x-extract-cli get <download-id>
x-extract-cli logs <download-id>
```

### Using the API

```bash
curl -X POST http://localhost:9091/api/v1/downloads \
  -H "Content-Type: application/json" \
  -d '{"url": "https://x.com/<user>/status/<id>"}'

curl http://localhost:9091/api/v1/downloads
curl http://localhost:9091/api/v1/downloads/stats
```

## Verify Everything Works

```bash
x-extract-cli server health
x-extract-cli tools status
x-extract-cli stats
```

Or check health directly:

```bash
curl http://localhost:9091/health
```

```json
{
  "status": "ok",
  "version": "1.0.0",
  "queue": {
    "running": true
  }
}
```

## Common Issues

### Port Already in Use

Change the port in `~/.config/x-extract-go/config.yaml` (the CLI reads the
same file, so it follows):

```yaml
server:
  port: 9092
```

### Tool Not Found or Outdated

```bash
make tools-status                # or: x-extract-cli tools status
make tools                       # install missing tools
make tools-update                # upgrade all tools
make tools-update TOOL=yt-dlp    # upgrade one
```

### Server Stops on Its Own

That is the auto-exit: the server exits after `queue.empty_wait_time` with an
empty queue. Set `queue.auto_exit_on_empty: false`, start it with `-no-exit`,
or install the LaunchAgent.

For more, see the [Troubleshooting Guide](TROUBLESHOOTING.md).

## Next Steps

- Read the [README](../README.md) for an overview of all features
- Follow the [Deployment and Upgrade Guide](DEPLOYMENT.md)
- Set up the [Telegram bot](TELEGRAM_BOT.md) for remote control
- Check the [API documentation](API.md)

## Development

```bash
make test    # all tests, with race detection and coverage
make lint    # go vet and gofmt check
make help    # list all make targets
```
