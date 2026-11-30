# x-extract hosted queue (Cloudflare Worker + D1)

A small hosted task queue, the *control plane* from [`docs/RELAY.md`](../../docs/RELAY.md). You add links to it from anywhere (phone, Shortcut, script); your Mac's x-extract server claims them, downloads them locally, and reports back. It runs on Cloudflare's free tier.

What's here:

| File | What it is |
|---|---|
| `src/index.ts` | The Worker (the whole HTTP API) |
| `schema.sql` | The database table, applied once with `wrangler d1 execute` |
| `wrangler.toml` | Worker name, D1 binding |
| `test/index.test.ts` | Tests, run with `bun test` (no Cloudflare account needed) |
| `package.json`, `tsconfig.json` | Scripts (`test`, `typecheck`, and `deploy`, which runs `npx wrangler deploy`) and TypeScript settings |

## Deploy, step by step

You need a free Cloudflare account and Node.js (for `npx`, which fetches `wrangler`; it is not a dependency of this folder). Run every command from this folder:

```bash
cd deployments/cloudflare
```

1. **Sign in to Cloudflare.** This opens a browser once:

   ```bash
   npx wrangler login
   ```

2. **Create the database.**

   ```bash
   npx wrangler d1 create x-extract-queue
   ```

   It prints a block with `database_id = "…"`. Open `wrangler.toml` and replace the `00000000-…` placeholder with that id.

3. **Create the table.**

   ```bash
   npx wrangler d1 execute x-extract-queue --remote --file schema.sql
   ```

   Running it again is harmless.

4. **Choose two secrets.** One for adding links (the *client token*), one for your Mac (the *worker token*). Any long random strings work, for example:

   ```bash
   openssl rand -hex 32   # run twice, once per token
   ```

   Store them in the Worker. Each command asks you to paste the value:

   ```bash
   npx wrangler secret put CLIENT_TOKEN
   npx wrangler secret put WORKER_TOKEN
   ```

   Keep them somewhere safe (a password manager). They never go in any file in this repo.

5. **Deploy.**

   ```bash
   npx wrangler deploy
   ```

   It prints your URL, e.g. `https://x-extract-queue.<you>.workers.dev`.

6. **Point your Mac at it.** In x-extract's `config.yaml`:

   ```yaml
   relay:
     enabled: true
     url: "https://x-extract-queue.<you>.workers.dev"
     worker_token: "<worker token>"
     worker_name: "mac"
   ```

   Instead of writing the token into the file, you can set `XEXTRACT_RELAY_WORKER_TOKEN` in the server's environment. Restart the server. See `docs/RELAY.md` for the other relay settings.

To update later, pull the repo and run `npx wrangler deploy` again.

## Try it with curl

Set these once in your shell:

```bash
Q=https://x-extract-queue.<you>.workers.dev
CLIENT=<client token>
WORKER=<worker token>
```

Add a link (`201`, or `200` with the existing task if that URL is already queued or downloading):

```bash
curl -X POST "$Q/api/tasks" \
  -H "Authorization: Bearer $CLIENT" -H "Content-Type: application/json" \
  -d '{"url":"https://x.com/user/status/123"}'
```

Check one task, list recent ones, cancel one:

```bash
curl "$Q/api/tasks/<id>" -H "Authorization: Bearer $CLIENT"
curl "$Q/api/tasks?status=queued&limit=10" -H "Authorization: Bearer $CLIENT"
curl -X POST "$Q/api/tasks/<id>/cancel" -H "Authorization: Bearer $CLIENT"
```

Act as a worker by hand (normally the Mac does this). Claim (`204` means nothing to do), renew, finish:

```bash
curl -i -X POST "$Q/api/worker/claim" \
  -H "Authorization: Bearer $WORKER" -H "Content-Type: application/json" \
  -d '{"worker":"test","lease_seconds":300}'

curl -X POST "$Q/api/worker/tasks/<id>/renew" \
  -H "Authorization: Bearer $WORKER" -H "Content-Type: application/json" \
  -d '{"worker":"test","lease_seconds":300}'

curl -X POST "$Q/api/worker/tasks/<id>/complete" \
  -H "Authorization: Bearer $WORKER" -H "Content-Type: application/json" \
  -d '{"worker":"test","status":"completed","result":{"local_id":"1","title":"Test","files":["user_123.mp4"]}}'
```

A task you claim by hand stays yours until its lease runs out, then the Mac picks it up.

## Develop

```bash
bun test                       # API tests against an in-memory SQLite stand-in for D1
bun install && bun run typecheck   # tsc --noEmit
npx wrangler dev               # run locally; put CLIENT_TOKEN=… and WORKER_TOKEN=… in .dev.vars (git-ignored)
npx wrangler d1 execute x-extract-queue --local --file schema.sql   # table for wrangler dev
```

Look at the live data:

```bash
npx wrangler d1 execute x-extract-queue --remote \
  --command "SELECT id, status, worker, attempts, url FROM tasks ORDER BY created_at DESC LIMIT 20"
```

## Notes

- Old tasks are kept. To clear finished ones older than 30 days:
  `npx wrangler d1 execute x-extract-queue --remote --command "DELETE FROM tasks WHERE status IN ('completed','failed','cancelled') AND created_at < strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 days')"`
- Anyone with the client token can add links; anyone with the worker token can take them. Treat both like passwords and rotate with `wrangler secret put` if one leaks.
