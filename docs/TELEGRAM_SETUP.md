# Telegram Remote Control Setup

Control `x-extract-server` on your Mac by messaging a Telegram bot: paste a link to download it, browse tasks and files, and have files sent back to the chat. The server long-polls the Telegram Bot API, so it only makes outbound requests; no open port, VPN, tunnel or public dashboard is needed.

This page covers setup. For what the bot does once it runs (commands, the control message, file delivery), see [TELEGRAM_BOT.md](TELEGRAM_BOT.md).

## 1. Create the bot

In Telegram, message [@BotFather](https://t.me/BotFather), send `/newbot`, and copy the token it gives you. Treat the token like a password: anyone holding it can read the bot's messages and, through the Shortcuts endpoint below, queue links on your server. Never commit it.

## 2. Find your chat ID

Send any message to your new bot, then, while the server is **not** running with this bot (only one consumer may poll a bot):

```bash
curl -s "https://api.telegram.org/bot<BOT_TOKEN>/getUpdates"
```

The number at `message.chat.id` is your chat ID. The bot ignores every chat not on its allowed list.

## 3. Configure

Edit `~/.config/x-extract-go/config.yaml` (or the override at `$base_dir/config/config.yaml`). If a `queue:` or `remote:` section already exists, merge these keys into it rather than adding a second one:

```yaml
queue:
  auto_exit_on_empty: false   # keep the server up while idle (or run it with -no-exit)

remote:
  telegram_bot_enabled: true
  telegram_bot_token: "<BOT_TOKEN>"
  telegram_allowed_chat_ids:
    - <CHAT_ID>               # a number, not a quoted string
  telegram_chat_id: "<CHAT_ID>"
  telegram_poll_timeout: 25s
  send_max_file_size: 52428800
```

| Key | Default | Meaning |
|---|---|---|
| `remote.telegram_bot_enabled` | `false` | Start the bot with the server. |
| `remote.telegram_bot_token` | `""` | Bot token. Can also come from `XEXTRACT_REMOTE_TELEGRAM_BOT_TOKEN`, which keeps it out of the file. |
| `remote.telegram_allowed_chat_ids` | `[]` | Chats the bot answers. Messages and button taps from any other chat are ignored. |
| `remote.telegram_chat_id` | `""` | One more allowed chat, as a string. It is also where `POST /api/v1/downloads/:id/send` (the dashboard's send action) delivers files; without it, files go to the first chat in `telegram_allowed_chat_ids`. |
| `remote.telegram_poll_timeout` | `25s` | Long-poll wait per `getUpdates` request. |
| `remote.send_max_file_size` | `52428800` (50 MB) | Larger files are skipped when sending. 50 MB is the upload limit of Telegram's hosted Bot API. |
| `remote.send_provider` | `none` | `none` or `telegram`. Becomes `telegram` automatically when the bot is enabled. |

The server refuses to start if the bot is enabled without a token, or without at least one chat ID in `telegram_allowed_chat_ids` or `telegram_chat_id`.

The bot does not keep the server alive by itself: with `queue.auto_exit_on_empty: true` (the default) the server exits once the queue has been idle for `queue.empty_wait_time`, and the bot goes with it.

## 4. Run

For a first test, build and run the server in the foreground:

```bash
make build
./bin/x-extract-server -server-mode -no-exit
```

For everyday use, install it as a LaunchAgent with `make install-service`; the agent starts on login and runs with `-no-exit`. Restart the server after every config change.

## 5. Try it

In the chat with your bot:

1. Send `/help`. The bot replies with its control message.
2. Paste or forward a post link. The control message shows the new task and updates as it downloads.
3. When it is done, open the task, tap **Check available files**, and pick a file or **Send all files**.

## Apple Shortcuts

A Shortcut written for the Telegram Bot API can queue links on your server by changing only the host. Point its request at your server instead of `api.telegram.org`:

```text
POST http://<server-host>:9091/bot<BOT_TOKEN>/sendMessage
form fields: chat_id=<CHAT_ID>, text=<message containing links>
```

The server checks that the token is the configured bot token and that `chat_id` is allowed, queues every link in `text` through the normal queue (duplicates return the existing task), then forwards the same request to Telegram so the message still appears in the chat. The reply is Telegram's response plus `queued` (the tasks created or found) and `skipped` (links that could not be queued). If forwarding to Telegram fails, the reply is `502`, but the links are already queued.

The phone must be able to reach the server. Binding `server.host` to anything other than localhost requires `remote.auth_token` to be set (it protects `/api/v1`; the Shortcuts endpoint itself is protected by the bot token). To add links from outside your network without exposing the Mac at all, use the hosted queue instead: see [RELAY.md](RELAY.md).

## Troubleshooting

- **No reply to `/help`.** Check today's `$base_dir/logs/app-YYYYMMDD.log` for `Telegram getUpdates failed`. Confirm the server was restarted after the config change and that your chat ID is in `telegram_allowed_chat_ids` as a number.
- **`Conflict` errors from `getUpdates`.** Only one process may poll a bot token. Stop the other consumer (a second server, a `curl getUpdates` loop, another bot framework), and remove any webhook set on the bot (`deleteWebhook`).
- **The server stopped while idle.** Set `queue.auto_exit_on_empty: false` or run it with `-no-exit`.
- **A file was skipped as too large.** It exceeds `send_max_file_size`.
- **"Original files are not accessible".** For files already imported into Eagle, the bot reads the original from the open Eagle library; check that Eagle is running with the right library and its drive is connected.
- **Links are queued but downloads fail.** That is the downloader, not the bot: see [TROUBLESHOOTING.md](TROUBLESHOOTING.md).
