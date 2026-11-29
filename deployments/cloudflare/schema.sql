-- Task queue for the x-extract control plane (see docs/RELAY.md).
-- Apply with: wrangler d1 execute x-extract-queue --remote --file schema.sql
-- Safe to run again: every statement is IF NOT EXISTS.

CREATE TABLE IF NOT EXISTS tasks (
  id               TEXT PRIMARY KEY,
  url              TEXT NOT NULL,
  platform         TEXT NOT NULL DEFAULT '',
  mode             TEXT NOT NULL DEFAULT '',
  filters          TEXT NOT NULL DEFAULT '',
  status           TEXT NOT NULL DEFAULT 'queued',  -- queued | processing | completed | failed | cancelled
  worker           TEXT NOT NULL DEFAULT '',
  lease_expires_at TEXT,                            -- RFC 3339 (UTC, "Z"), set while processing
  attempts         INTEGER NOT NULL DEFAULT 0,
  error            TEXT NOT NULL DEFAULT '',
  result           TEXT,                            -- JSON, set on completion
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);

-- Claim order and the expired-lease scan.
CREATE INDEX IF NOT EXISTS tasks_status_created ON tasks (status, created_at);

-- Newest-first listing.
CREATE INDEX IF NOT EXISTS tasks_created ON tasks (created_at);

-- At most one active (queued or processing) task per URL, so two concurrent
-- POST /api/tasks for the same link cannot create duplicates.
CREATE UNIQUE INDEX IF NOT EXISTS tasks_active_url ON tasks (url)
  WHERE status IN ('queued', 'processing');
