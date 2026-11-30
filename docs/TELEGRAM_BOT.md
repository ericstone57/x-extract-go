# Telegram download center

Paste or forward a social-post link. The bot opens a compact control message and updates it as the task progresses. It reuses that message for navigation and status checks instead of posting a new reply for every tap. Status changes are quiet and are not broadcast to every allowed chat. Every typed command, search, or submitted link gets one fresh reply at the bottom of the chat, even if the content has not changed. Button taps and background progress edit that reply. Historical bot messages are not deleted.

To create the bot and configure the server (`remote.telegram_*` keys), see [Telegram remote control setup](TELEGRAM_SETUP.md).

## Finding tasks and files

| Input | Result |
| --- | --- |
| `/tasks` or `tasks` | Browse task history, six records per page |
| `/active` or `active downloads` | Work in progress |
| `/search mountain` or `find mountain` | Search caption, source URL, or task ID |
| `/files` or `file history` | Persistent file records and saved locations |
| `/files mountain` or `find files mountain` | Search filenames and original source links |
| `/status <task_id>` or `/tasks <task_id>` | Open a specific task |
| `/files <task_id>` | File records for that task |
| `/send <task_id> [file_id ...]` | Request file delivery explicitly |
| `/add <link ...>` (also `/link`, `/crawl`) | Queue links; plain pasted links work too |
| `/cancel <task_id>`, `/retry <task_id>` | Change a task; without an ID, pick from active tasks |
| `/help` or `/start` | Open the short getting-started guide |

Plain text is treated as task search unless a file-search prompt is active. Natural interaction uses predictable built-in phrases, not an external language model. A `find` or `search` request containing a URL searches it rather than queuing another download. Up to 20 links can be queued per message; they go through the same queue and duplicate check as the dashboard and API. The bot registers its main commands with Telegram (`setMyCommands`) on startup, so they appear in the chat's command menu.

Previous/Next browse the entire catalog. Opening an item preserves a Back to results button with the search and page. Archived tasks have a separate view. File records show destinations and Eagle identifiers even when local media has been removed. A record does not prove the file is currently accessible.

## Receiving files

Open a task, tap **Check available files**, and choose one file or **Send all files**. File availability is checked only on request. The bot edits the control message with delivery results; only the requested documents become additional messages. Their reply header links back to the controls.

Repeated taps do not start overlapping deliveries. Old positional file buttons request fresh controls instead of sending a potentially different file. A selected file must still match its path, size, and modification time. Oversized files are skipped so smaller files can continue. Successful deliveries are recorded after each file. **Send remaining files** skips those confirmed deliveries; **Send all again** deliberately requests another copy.

An interrupted or uncertain delivery is not resumed automatically. The bot asks you to check what arrived before requesting remaining files. Delivery receipts cover the most recent delivery task per chat, not a permanent audit of every Telegram attachment.

## Runtime behavior

The control message ID and navigation state are saved in SQLite (`telegram_panels`) per allowed chat. Restarting the server reuses the saved message for button and background updates; a new typed command creates a fresh reply. Deleted/uneditable panels are replaced only in response to a user action; background status refresh never creates replacement messages. Task and file queries use the same bounded cursor-based catalog as the admin page; status polling does not load the entire history.

Callback revisions bind buttons to their rendered view. Old views fail closed, and unauthorized chats cannot browse or request delivery. Telegram uploads run outside the control-message lock so navigation remains responsive.

The implementation uses [Telegram message editing](https://core.telegram.org/bots/api#editmessagetext), [callback acknowledgements](https://core.telegram.org/bots/api#answercallbackquery), and [document reply parameters](https://core.telegram.org/bots/api#senddocument). Integration tests use a simulated Telegram HTTP transport; no unsolicited test messages or media are sent to real chats.

### Original files after Eagle import

File lookup asks Eagle (Web API v2 `item/get`, filtered by source URL) for source-matched items. The v2 API returns item metadata but no file paths or byte stream, so the original is read from that item's own folder in the open library (`<library>/images/<id>.info/`). Generated `_thumbnail.png` previews are never substituted for original images or videos. Only the matched items' folders are listed; the bot does not scan the Eagle library or other folders on its volume. Delivery therefore still needs read access to that exact original file.

Availability checks stop waiting after 20 seconds. A stalled filesystem worker is bounded to prevent repeated clicks from accumulating workers. Uploads have a two-minute deadline, a known multipart content length, and a separate concurrency guard. Explicit Telegram rejections and storage failures have actionable messages. Network timeouts remain uncertain and are never automatically retried.

API references: [Eagle Web API v2 item endpoints](https://developer.eagle.cool/web-api/api/item), [Eagle Web API v2 library info](https://developer.eagle.cool/web-api/api/library), and [Telegram sendDocument](https://core.telegram.org/bots/api#senddocument).

## Apple Shortcuts

The server also accepts Telegram-style `POST /bot<token>/sendMessage` requests from Apple Shortcuts: it queues the links in `text` for an allowed `chat_id`, then forwards the message to Telegram. Setup is in [Telegram remote control setup](TELEGRAM_SETUP.md#apple-shortcuts).
