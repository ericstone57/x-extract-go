# Telegram Bot

The Telegram bot is a focused **inbox, notifier, and quick-grab** interface designed to pair with your Eagle web explorer:

- **Inbox**: Paste or forward any link (from iOS Share Sheet, Telegram channels, X, Instagram, Threads, etc.). Each link gets its own live reply card tracked in SQLite (`telegram_task_messages`), so sending multiple links back-to-back never breaks earlier cards.
- **Notifier**: Cards update in place with live progress while downloading, show Eagle import status when finished, and proactively alert your primary chat when tasks submitted outside Telegram (iOS Shortcuts, browser extension, Relay, CLI) complete or fail.
- **Quick Grab**: Completed cards provide 1-tap buttons to receive playable media albums (`sendPhoto` / `sendVideo` / `sendMediaGroup`), raw original files (`sendDocument`), a per-file picker, or a link to Eagle Web (`remote.eagle_web_url`).

To create the bot and configure `remote.telegram_*` keys, see [Telegram remote control setup](TELEGRAM_SETUP.md).

## Commands

| Input | Result |
| --- | --- |
| *(paste or forward any link)* | Queue link(s) and reply with a live per-task (or batch) status card |
| `/queue` (also `/active`, `/status`) | Show active, queued, and recent failed tasks with Cancel / Retry buttons |
| `/status <task_id>` | Open a dedicated status card for a specific task |
| `/recent` (also `/tasks`) | Show the 5 most recent downloads with 1-tap open buttons |
| `/find <keyword>` (also `/search`) | Search past downloads by caption, author, URL, or filename (top 5 matches) |
| `/send <task_id>` | Send playable media for a completed task |
| `/add <link ...>` (also `/link`, `/crawl`) | Queue links explicitly |
| `/cancel <task_id>`, `/retry <task_id>` | Cancel or retry a task |
| `/help` or `/start` | Show the short command guide |

Non-link plain text does not overwrite your chat cards; the bot replies with a short usage hint.

## Card buttons & receiving files

Inline buttons are stateless (`t:<task_id>:<action>`), so buttons on older messages remain valid even after you submit newer links or restart the server:

- **▶ Media**: Sends photos and videos natively (`sendPhoto`, `sendVideo` with `supports_streaming: true`, and `sendMediaGroup` albums of up to 10 items).
- **📎 Original**: Sends uncompressed original files via `sendDocument`.
- **📂 Pick (N)** *(multi-file tasks)*: Edits the card into a numbered file list where you can grab a single photo/video as playable media (`▶`) or raw original (`📎`).
- **↗ Eagle Web / ↗ Post**: Opens the item in Eagle Web when `remote.eagle_web_url` is set, otherwise opens the original post URL.
- **Cancel / 🔄 Retry**: Cancels an active/queued download or requeues a failed/cancelled one.

Bulk sends cap at 20 files per click so large crawls do not flood your chat (use **Pick** or Eagle Web instead). Files larger than `remote.send_max_file_size` (default 50 MB) are skipped with a clear summary and Eagle Web link.

## Notifications for external links

Tasks submitted outside Telegram (iOS Shortcuts, Chrome extension, Relay, CLI) follow `remote.telegram_notify`:

- `all` *(default)*: sends a silent completion card (`disable_notification: true`) and an audible alert card on failure to the primary chat (`remote.telegram_chat_id`, or the first entry in `remote.telegram_allowed_chat_ids`).
- `failures_only`: alerts only when a task fails.
- `off`: updates only cards created directly inside Telegram.

## Original files after Eagle import

File lookup asks Eagle (Web API v2 `item/get`, filtered by source URL) for source-matched items and reads the original file directly from `<library>/images/<id>.info/`. Availability checks time out after 20 seconds, and uploads stream from disk with a known `Content-Length`, a 2-minute timeout, and a single-slot upload guard.

## Apple Shortcuts

The server also accepts Telegram-style `POST /bot<token>/sendMessage` requests from Apple Shortcuts: it queues the links in `text` for an allowed `chat_id`, then forwards the message to Telegram. Setup is in [Telegram remote control setup](TELEGRAM_SETUP.md#apple-shortcuts).
