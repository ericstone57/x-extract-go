# Deployment and Upgrade Guide

This guide covers the normal build, deploy, and service lifecycle for a local
macOS installation.

## macOS LaunchAgent

The macOS service is installed as a user LaunchAgent named
`com.x-extract.server`.

Install it with:

```bash
make install-service
```

The installer builds and deploys the binaries, writes:

```text
~/Library/LaunchAgents/com.x-extract.server.plist
```

and loads it with `launchctl`. The service runs:

```text
~/.local/bin/x-extract-server -server-mode -no-exit
```

The `-server-mode` flag lets launchd manage the process, and `-no-exit` keeps
the server available for the dashboard and browser integrations even when the
queue is empty.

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
launchctl print gui/$(id -u)/com.x-extract.server | \
  grep -E "state|last exit|runs|pid"
```

Healthy output usually has `state = running` and a `pid`.

## View Logs

Launchd stdout and stderr:

```bash
tail -f ~/Library/Logs/x-extract/launchd-stderr.log
```

Application and download logs live under the configured download base:

```text
~/Downloads/x-download/logs/
```

Per-download logs are named:

```text
dl-<download-id>.log
```

## Restart, Stop, and Uninstall

Restart the running service:

```bash
make restart-service
```

Unload and remove the LaunchAgent:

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
make install-service
```

## Adding Links From Anywhere

To add links while away from home without exposing the Mac, deploy the hosted queue and enable the relay: see [RELAY.md](RELAY.md).

## Environment Overrides

Every config key can be set from the environment, which suits containers and keeps secrets out of files. The variable is `XEXTRACT_` plus the key path in capitals with dots as underscores, and it overrides both config files:

```bash
XEXTRACT_SERVER_HOST=0.0.0.0 \
XEXTRACT_SERVER_PORT=8080 \
XEXTRACT_REMOTE_AUTH_TOKEN="$(cat ~/.x-extract-token)" \
  ~/.local/bin/x-extract-server -server-mode -no-exit
```

Order, lowest to highest: built-in defaults, `~/.config/x-extract-go/config.yaml`, `$base_dir/config/config.yaml`, then `XEXTRACT_*` variables.

## Gallery-dl Runtime Tuning

Account and timeline downloads use `gallery-dl`. The default local config now
includes pacing and bounded wait settings:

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

You can also open:

```text
http://localhost:9091
```
