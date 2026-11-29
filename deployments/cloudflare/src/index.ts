// x-extract control plane: a hosted task queue on Cloudflare Workers + D1.
// The protocol is specified in docs/RELAY.md; keep this file in step with it.

// Minimal D1 types, so the Worker builds without @cloudflare/workers-types.
export interface D1Result<T = Record<string, unknown>> {
  results: T[];
}
export interface D1PreparedStatement {
  bind(...values: unknown[]): D1PreparedStatement;
  first<T = Record<string, unknown>>(): Promise<T | null>;
  all<T = Record<string, unknown>>(): Promise<D1Result<T>>;
  run(): Promise<unknown>;
}
export interface D1Database {
  prepare(query: string): D1PreparedStatement;
}

export interface Env {
  DB: D1Database;
  CLIENT_TOKEN: string;
  WORKER_TOKEN: string;
}

type Status = "queued" | "processing" | "completed" | "failed" | "cancelled";
const STATUSES: Status[] = ["queued", "processing", "completed", "failed", "cancelled"];

interface Row {
  id: string;
  url: string;
  platform: string;
  mode: string;
  filters: string;
  status: Status;
  worker: string;
  lease_expires_at: string | null;
  attempts: number;
  error: string;
  result: string | null;
  created_at: string;
  updated_at: string;
}

const DEFAULT_LEASE = 300;
const MIN_LEASE = 30;
const MAX_LEASE = 3600;
const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 200;

// Tasks a worker may claim: queued, or processing with a lapsed lease. Takes
// one bind parameter: now.
const CLAIMABLE = "(status = 'queued' OR (status = 'processing' AND lease_expires_at <= ?))";

class HttpError extends Error {
  constructor(public status: number, message: string, public extra: Record<string, unknown> = {}) {
    super(message);
  }
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    try {
      return await route(request, env);
    } catch (err) {
      if (err instanceof HttpError) {
        return json(err.status, { error: err.message, ...err.extra });
      }
      console.error(err);
      return json(500, { error: "internal error" });
    }
  },
};

async function route(request: Request, env: Env): Promise<Response> {
  const path = new URL(request.url).pathname.replace(/\/+$/, "");
  const method = request.method;
  let m: RegExpMatchArray | null;

  if (path === "/api/tasks" || path.startsWith("/api/tasks/")) {
    authorize(request, env.CLIENT_TOKEN);
    if (path === "/api/tasks" && method === "POST") return createTask(request, env);
    if (path === "/api/tasks" && method === "GET") return listTasks(request, env);
    if ((m = path.match(/^\/api\/tasks\/([^/]+)$/)) && method === "GET") return getTask(env, m[1]);
    if ((m = path.match(/^\/api\/tasks\/([^/]+)\/cancel$/)) && method === "POST") return cancelTask(env, m[1]);
  } else if (path.startsWith("/api/worker/")) {
    authorize(request, env.WORKER_TOKEN);
    if (path === "/api/worker/claim" && method === "POST") return claim(request, env);
    if ((m = path.match(/^\/api\/worker\/tasks\/([^/]+)\/renew$/)) && method === "POST") return renew(request, env, m[1]);
    if ((m = path.match(/^\/api\/worker\/tasks\/([^/]+)\/complete$/)) && method === "POST") return complete(request, env, m[1]);
  }
  throw new HttpError(404, "not found");
}

// ---- client endpoints ----

async function createTask(request: Request, env: Env): Promise<Response> {
  const body = await readBody(request);
  const url = optString(body, "url");
  if (!isHttpURL(url)) throw new HttpError(400, "url must be an http(s) URL");
  const platform = optString(body, "platform");
  const mode = optString(body, "mode");
  const filters = optString(body, "filters");

  const existing = await activeByURL(env, url);
  if (existing) return json(200, toTask(existing));

  const now = timestamp(new Date());
  const inserted = await env.DB.prepare(
    `INSERT OR IGNORE INTO tasks (id, url, platform, mode, filters, status, created_at, updated_at)
     VALUES (?, ?, ?, ?, ?, 'queued', ?, ?) RETURNING *`,
  )
    .bind(crypto.randomUUID(), url, platform, mode, filters, now, now)
    .first<Row>();
  if (inserted) return json(201, toTask(inserted));

  // Lost a race with a concurrent POST for the same URL (the unique index
  // ignored our insert): return the task that won.
  const winner = await activeByURL(env, url);
  if (winner) return json(200, toTask(winner));
  throw new HttpError(500, "could not create task");
}

async function listTasks(request: Request, env: Env): Promise<Response> {
  const params = new URL(request.url).searchParams;
  const status = params.get("status") || "";
  if (status && !STATUSES.includes(status as Status)) {
    throw new HttpError(400, `status must be one of ${STATUSES.join(", ")}`);
  }
  let limit = Number.parseInt(params.get("limit") || "", 10);
  if (!Number.isFinite(limit) || limit < 1) limit = DEFAULT_LIMIT;
  limit = Math.min(limit, MAX_LIMIT);

  const stmt = status
    ? env.DB.prepare("SELECT * FROM tasks WHERE status = ? ORDER BY created_at DESC, rowid DESC LIMIT ?").bind(status, limit)
    : env.DB.prepare("SELECT * FROM tasks ORDER BY created_at DESC, rowid DESC LIMIT ?").bind(limit);
  const { results } = await stmt.all<Row>();
  return json(200, { tasks: results.map(toTask) });
}

async function getTask(env: Env, id: string): Promise<Response> {
  const row = await byID(env, id);
  if (!row) throw new HttpError(404, "task not found");
  return json(200, toTask(row));
}

async function cancelTask(env: Env, id: string): Promise<Response> {
  const row = await env.DB.prepare(
    `UPDATE tasks SET status = 'cancelled', lease_expires_at = NULL, updated_at = ?
     WHERE id = ? AND status IN ('queued', 'processing') RETURNING *`,
  )
    .bind(timestamp(new Date()), id)
    .first<Row>();
  if (row) return json(200, toTask(row));

  const current = await byID(env, id);
  if (!current) throw new HttpError(404, "task not found");
  throw new HttpError(409, `task already ${current.status}`, { status: current.status });
}

// ---- worker endpoints ----

async function claim(request: Request, env: Env): Promise<Response> {
  const body = await readBody(request);
  const worker = requireWorker(body);
  const now = new Date();
  const nowTS = timestamp(now);

  // One statement, so D1 runs it atomically: the subquery picks the oldest
  // claimable task and the outer WHERE re-checks it, so two claims can never
  // both take the same task.
  const row = await env.DB.prepare(
    `UPDATE tasks
     SET status = 'processing', worker = ?, lease_expires_at = ?, attempts = attempts + 1, updated_at = ?
     WHERE id = (SELECT id FROM tasks WHERE ${CLAIMABLE} ORDER BY created_at, rowid LIMIT 1)
       AND ${CLAIMABLE}
     RETURNING *`,
  )
    .bind(worker, leaseUntil(now, body), nowTS, nowTS, nowTS)
    .first<Row>();
  if (!row) return new Response(null, { status: 204 });
  return json(200, { task: toTask(row) });
}

async function renew(request: Request, env: Env, id: string): Promise<Response> {
  const body = await readBody(request);
  const worker = requireWorker(body);
  const now = new Date();
  const row = await env.DB.prepare(
    `UPDATE tasks SET lease_expires_at = ?, updated_at = ?
     WHERE id = ? AND status = 'processing' AND worker = ? RETURNING *`,
  )
    .bind(leaseUntil(now, body), timestamp(now), id, worker)
    .first<Row>();
  if (row) return json(200, { task: toTask(row) });
  return notHeld(env, id);
}

async function complete(request: Request, env: Env, id: string): Promise<Response> {
  const body = await readBody(request);
  const worker = requireWorker(body);
  const status = body.status;
  if (status !== "completed" && status !== "failed") {
    throw new HttpError(400, 'status must be "completed" or "failed"');
  }
  const error = optString(body, "error");
  const result = body.result ?? null;
  if (result !== null && (typeof result !== "object" || Array.isArray(result))) {
    throw new HttpError(400, "result must be an object");
  }

  const row = await env.DB.prepare(
    `UPDATE tasks SET status = ?, error = ?, result = ?, lease_expires_at = NULL, updated_at = ?
     WHERE id = ? AND status = 'processing' AND worker = ? RETURNING *`,
  )
    .bind(status, error, result === null ? null : JSON.stringify(result), timestamp(new Date()), id, worker)
    .first<Row>();
  if (row) return json(200, { task: toTask(row) });
  return notHeld(env, id);
}

// 404 for an unknown task, otherwise 409 with the task's current status.
async function notHeld(env: Env, id: string): Promise<Response> {
  const current = await byID(env, id);
  if (!current) throw new HttpError(404, "task not found");
  throw new HttpError(409, "task is not processing under this worker", { status: current.status });
}

// ---- helpers ----

function byID(env: Env, id: string): Promise<Row | null> {
  return env.DB.prepare("SELECT * FROM tasks WHERE id = ?").bind(id).first<Row>();
}

function activeByURL(env: Env, url: string): Promise<Row | null> {
  return env.DB.prepare("SELECT * FROM tasks WHERE url = ? AND status IN ('queued', 'processing') LIMIT 1")
    .bind(url)
    .first<Row>();
}

function toTask(row: Row) {
  return {
    id: row.id,
    url: row.url,
    platform: row.platform,
    mode: row.mode,
    filters: row.filters,
    status: row.status,
    worker: row.worker,
    lease_expires_at: row.lease_expires_at,
    attempts: row.attempts,
    error: row.error,
    result: row.result === null ? null : JSON.parse(row.result),
    created_at: row.created_at,
    updated_at: row.updated_at,
  };
}

function authorize(request: Request, expected: string | undefined): void {
  const header = request.headers.get("Authorization") || "";
  const token = header.startsWith("Bearer ") ? header.slice(7).trim() : "";
  if (!expected || !token || !timingSafeEqual(token, expected)) {
    throw new HttpError(401, "missing or invalid token");
  }
}

// Compares in time that depends only on the lengths, not on where the strings differ.
function timingSafeEqual(a: string, b: string): boolean {
  const x = new TextEncoder().encode(a);
  const y = new TextEncoder().encode(b);
  let diff = x.length ^ y.length;
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    diff |= (x[i] ?? 0) ^ (y[i] ?? 0);
  }
  return diff === 0;
}

async function readBody(request: Request): Promise<Record<string, unknown>> {
  const text = await request.text();
  if (!text.trim()) return {};
  let body: unknown;
  try {
    body = JSON.parse(text);
  } catch {
    throw new HttpError(400, "body must be JSON");
  }
  if (typeof body !== "object" || body === null || Array.isArray(body)) {
    throw new HttpError(400, "body must be a JSON object");
  }
  return body as Record<string, unknown>;
}

function optString(body: Record<string, unknown>, key: string): string {
  const v = body[key];
  if (v === undefined || v === null) return "";
  if (typeof v !== "string") throw new HttpError(400, `${key} must be a string`);
  return v;
}

function requireWorker(body: Record<string, unknown>): string {
  const worker = optString(body, "worker").trim();
  if (!worker) throw new HttpError(400, "worker is required");
  return worker;
}

function isHttpURL(s: string): boolean {
  try {
    const u = new URL(s);
    return (u.protocol === "http:" || u.protocol === "https:") && u.hostname !== "";
  } catch {
    return false;
  }
}

export function clampLease(v: unknown): number {
  const n = typeof v === "number" && Number.isFinite(v) ? Math.floor(v) : DEFAULT_LEASE;
  return Math.min(MAX_LEASE, Math.max(MIN_LEASE, n));
}

function leaseUntil(now: Date, body: Record<string, unknown>): string {
  return timestamp(new Date(now.getTime() + clampLease(body.lease_seconds) * 1000));
}

// RFC 3339 in UTC with whole seconds, e.g. 2026-11-29T10:00:00Z. One fixed
// format, so SQL string comparison orders timestamps correctly.
function timestamp(d: Date): string {
  return d.toISOString().replace(/\.\d{3}Z$/, "Z");
}

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
  });
}
