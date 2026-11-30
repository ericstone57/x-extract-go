# Telegram Remote Control Handoff

Created: 2026-06-29
Repo: `/path/to/x-extract-go`

## Context

The project now has a Telegram-first remote-control feature committed as:

```text
cff8a6e Add Telegram remote control
```

The goal is to run `x-extract-server` on the home Mac and control it by messaging a Telegram bot. No VPN/Tailscale/public dashboard is needed for the current MVP.

## Sensitive Values

Do not commit secrets.

Known setup values:

```text
telegram_chat_id: 123456789
telegram_bot_token: REDACTED - user supplied it in the prior conversation
```

If continuing from a fresh conversation, ask for the bot token again or retrieve it from the runtime config after it has been written.

## Runtime Config Target

Primary runtime config path:

```bash
~/.config/x-extract-go/config.yaml
```

Desired config block:

```yaml
queue:
  auto_exit_on_empty: false

remote:
  send_provider: telegram
  telegram_bot_enabled: true
  telegram_bot_token: "<BOT_TOKEN>"
  telegram_chat_id: "123456789"
  telegram_allowed_chat_ids:
    - 123456789
  telegram_poll_timeout: 25s
  send_max_file_size: 52428800
```

If a `queue:` or `remote:` block already exists, merge the keys rather than duplicating top-level YAML sections.

## Current State At Interruption

The previous setup turn began checking:

```bash
~/.config/x-extract-go/config.yaml
launchctl print gui/$(id -u)/com.x-extract.server
pgrep -fl 'x-extract-server|x-extract'
lsof -nP -iTCP:9091 -sTCP:LISTEN
```

All returned no useful output before interruption. Interpret that as:

- no visible running `x-extract-server` process at that moment
- no visible listener on port `9091`
- LaunchAgent label `com.x-extract.server` did not print
- config may not exist or may not contain a `remote:` block

Re-check before acting.

## Setup Steps

1. Verify or create runtime config:

```bash
test -f ~/.config/x-extract-go/config.yaml && sed -n '1,240p' ~/.config/x-extract-go/config.yaml
```

2. Merge the Telegram config block above into `~/.config/x-extract-go/config.yaml`.

3. Build the project:

```bash
make build
```

4. Start the server in the foreground for first test:

```bash
./bin/x-extract-server -server-mode -no-exit
```

If a service is preferred later, use the repo's LaunchAgent/install flow after the bot is confirmed working.

## Bot API Verification

Before starting the server, verify the token is valid:

```bash
curl -s "https://api.telegram.org/bot${BOT_TOKEN}/getMe"
```

Expected:

```json
{"ok":true,...}
```

If the user has sent any message to the bot, verify updates:

```bash
curl -s "https://api.telegram.org/bot${BOT_TOKEN}/getUpdates"
```

Expected: at least one update with:

```json
"chat":{"id":123456789}
```

## Functional Test In Telegram

With the server running, send the bot:

```text
/help
```

Expected: command list reply.

Then:

```text
/status
```

Expected: queue summary reply.

Then test a real link:

```text
/add <supported_social_url>
```

Expected: queued reply with an 8-character download ID.

After completion:

```text
/files <download_id>
/send <download_id>
```

Expected: file list, then files sent back through Telegram if under `send_max_file_size`.

## Troubleshooting

- If `/help` does not reply, check server logs in `$base_dir/logs/`.
- Confirm `queue.auto_exit_on_empty: false`; otherwise the server may exit while idle.
- Confirm the server was started after writing config.
- Confirm only one process is polling this bot token. Telegram long polling should have a single consumer.
- Confirm `telegram_allowed_chat_ids` includes `123456789` as a number, not only a quoted string.
- If sending files fails, check file size versus `send_max_file_size`.
- If the bot queues links but download fails, troubleshoot the downloader/cookies independently from the bot.

## Commands For Fresh Continuation

```bash
cd /path/to/x-extract-go
git status --short --branch
git show --stat --oneline cff8a6e
sed -n '1,240p' ~/.config/x-extract-go/config.yaml 2>/dev/null || true
```
