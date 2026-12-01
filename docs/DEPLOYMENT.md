# Deployment and Upgrade Guide

This guide covers the normal build, deploy, and service lifecycle for a local
macOS installation. Building needs Go and [Bun](https://bun.sh) (for the
dashboard, which is embedded in the server binary); run `bun install` in
`web-dashboard/` once after cloning.

`make deploy` builds both binaries into `./bin` and copies them to
`~/.local/bin`: `x-extract-server` and `x-extract-cli`. The dashboard is only
rebuilt when its sources changed.

## macOS LaunchAgent

The macOS service is installed as a user LaunchAgent named
`com.x-extract.server`.

Install it with:

```bash
make install-service
```

This builds and deploys the binaries, then `scripts/install-service.sh` fills in
the template in `launchd/` and writes:

```text
~/Library/LaunchAgents/com.x-extract.server.plist
```

and loads it with `launchctl bootstrap`. It starts at login and is restarted if
it exits (at most every 10 seconds). The service runs:

```text
~/.local/bin/x-extract-server -server-mode -no-exit
```

`-server-mode` runs the server in the foreground instead of forking a
background copy (launchd is the process manager), and `-no-exit` keeps it up for
the dashboard and browser integrations even when the queue is empty. Without
`-no-exit`, a server exits once the queue has been empty for
`queue.empty_wait_time` (with the default `queue.auto_exit_on_empty: true`), which is what you get when the CLI starts one on
demand.

The service doesn't need Full Disk Access. With the default `base_dir` under
`~/Downloads`, macOS asks once whether `x-extract-server` may access the
Downloads folder; until someone answers, any download or eagle-import that
lists a folder there waits. macOS remembers the answer per signing identity,
so create one once and `make build` signs every build with it:

```bash
./scripts/create-signing-cert.sh   # self-signed "x-extract local signing" in the login keychain
make dev                           # then click Allow once
```

Without it, each rebuild is a new program and the question comes back after
every `make dev`. Setting `download.base_dir` outside `~/Downloads`,
`~/Documents` and `~/Desktop` avoids the question altogether.

## Rebuild After Code Changes

If you changed source code, rebuild and restart the service:

```bash
make dev
```

This is the usual command during local development. It runs:

```bash
make deploy
make restart-service
```

Use the two-step form when you want to see each phase separately.
`make restart-service` uses `launchctl kickstart -k` when the LaunchAgent is
installed and otherwise starts the server directly in the background.

## Upgrade From Git

For an existing local checkout:

```bash
git pull
make deps
make test
make dev
```

`make deps` refreshes Go module dependencies. `make test` is optional but
recommended before replacing the running service binary.

If the LaunchAgent plist changed, or if the service was removed, run:

```bash
make install-service
```

You do not need to reinstall the service for ordinary Go code changes.

## Check Service Status

```bash
launchctl print "gui/$(id -u)/com.x-extract.server"
```

For a concise status view:

```bash
x-extract-cli server status
```

Healthy output usually has `state = running` and a `pid`.

## View Logs

Launchd stdout and stderr (startup errors such as a bad config land here):

```bash
tail -f ~/Library/Logs/x-extract/launchd-stderr.log
```

Application logs live under `$base_dir/logs/` (default
`~/Downloads/x-download/logs/`): daily `app-`, `queue-`, `error-` and `import-`
files named `<kind>-YYYYMMDD.log`, plus one `dl-<task-id>.log` per task. See
[TROUBLESHOOTING.md](TROUBLESHOOTING.md#log-files).

## Restart, Stop, and Uninstall

Restart the running service:

```bash
make restart-service        # or: x-extract-cli server restart
```

Stop it until the next login, or start it again (the plist stays installed):

```bash
x-extract-cli server stop
x-extract-cli server start
```

Unload and remove the LaunchAgent (the binaries stay in `~/.local/bin`):

```bash
make uninstall-service
```

Install or reinstall the LaunchAgent:

```bash
make install-service
```

## Foreground Run

For live debugging, stop launchd's copy first so there is no port conflict:

```bash
launchctl bootout gui/$(id -u)/com.x-extract.server
~/.local/bin/x-extract-server -server-mode -no-exit
```

Press `Ctrl-C` to stop the foreground process, then put launchd back in charge:

```bash
x-extract-cli server start   # or: make install-service
```

## Adding Links From Anywhere

To add links while away from home without exposing the Mac, deploy the hosted queue and enable the relay: see [RELAY.md](RELAY.md).

## Environment Overrides

Every config key can be set from the environment, which keeps secrets out of files. The variable is `XEXTRACT_` plus the key path in capitals with dots as underscores, and it overrides both config files:

```bash
XEXTRACT_SERVER_HOST=0.0.0.0 \
XEXTRACT_SERVER_PORT=8080 \
XEXTRACT_REMOTE_AUTH_TOKEN="$(cat ~/.x-extract-token)" \
  ~/.local/bin/x-extract-server -server-mode -no-exit
```

Order, lowest to highest: built-in defaults, `~/.config/x-extract-go/config.yaml`, `$base_dir/config/config.yaml`, then `XEXTRACT_*` variables. A `server.host` other than a loopback address needs `remote.auth_token`, or the server refuses to start.

The LaunchAgent the installer writes sets no environment variables, so for the service put settings in the config files.

## Gallery-dl Runtime Tuning

Account and timeline downloads use `gallery-dl`. These are the default pacing
and bounded wait settings:

```yaml
gallerydl:
  retries: 2
  sleep: "2.0-5.0"
  sleep_request: "0.5-1.5"
  sleep_429: "60"
  max_runtime: 90m
  max_rate_limit_waits: 1
```

These values are passed to gallery-dl as per-asset and per-request delays, HTTP
retry limits, a subprocess runtime cap, and a limit for repeated X/Twitter
rate-limit waits.

The active system config is:

```text
~/.config/x-extract-go/config.yaml
```

The local override config is:

```text
~/Downloads/x-download/config/config.yaml
```

After changing config, restart the service:

```bash
make restart-service
```

## Smoke Test

After deploy or upgrade:

```bash
curl -sS -o /dev/null -w "HTTP %{http_code}\n" http://localhost:9091/health
```

or `x-extract-cli server health`, which checks `/health` and `/ready`. You can
also open the dashboard:

```text
http://localhost:9091
```
