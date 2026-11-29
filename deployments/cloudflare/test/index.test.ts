import { Database } from "bun:sqlite";
import { beforeEach, describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";

import worker, { type D1Database, type D1PreparedStatement, type Env } from "../src/index";

// A tiny D1 stand-in over bun:sqlite: just the calls the Worker makes.
function d1(db: Database): D1Database {
  const statement = (sql: string, params: unknown[]): D1PreparedStatement => ({
    bind: (...values) => statement(sql, values),
    first: async <T>() => (db.query(sql).all(...(params as never[]))[0] ?? null) as T | null,
    all: async <T>() => ({ results: db.query(sql).all(...(params as never[])) as T[] }),
    run: async () => db.query(sql).run(...(params as never[])),
  });
  return { prepare: (sql) => statement(sql, []) };
}

const CLIENT = "client-secret";
const WORKER = "worker-secret";
const BASE = "https://queue.test";

let db: Database;
let env: Env;

beforeEach(() => {
  db = new Database(":memory:");
  db.exec(readFileSync(join(import.meta.dir, "..", "schema.sql"), "utf8"));
  env = { DB: d1(db), CLIENT_TOKEN: CLIENT, WORKER_TOKEN: WORKER };
});

async function call(method: string, path: string, token: string | null, body?: unknown) {
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (token !== null) headers.Authorization = `Bearer ${token}`;
  const res = await worker.fetch(
    new Request(BASE + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) }),
    env,
  );
  const text = await res.text();
  return { status: res.status, body: text ? JSON.parse(text) : null };
}

const client = (method: string, path: string, body?: unknown) => call(method, path, CLIENT, body);
const work = (method: string, path: string, body?: unknown) => call(method, path, WORKER, body);
const create = async (url: string, extra: Record<string, unknown> = {}) =>
  (await client("POST", "/api/tasks", { url, ...extra })).body;
const claim = (name = "mac", lease_seconds = 300) => work("POST", "/api/worker/claim", { worker: name, lease_seconds });
// Moves a task's lease into the past, as if its worker vanished.
const expireLease = (id: string) =>
  db.query("UPDATE tasks SET lease_expires_at = '2000-01-01T00:00:00Z' WHERE id = ?").run(id);

describe("auth", () => {
  test("missing or wrong token is 401", async () => {
    for (const [path, method] of [
      ["/api/tasks", "GET"],
      ["/api/worker/claim", "POST"],
    ]) {
      const missing = await call(method, path, null, method === "POST" ? { worker: "mac" } : undefined);
      expect(missing.status).toBe(401);
      expect(typeof missing.body.error).toBe("string");
      const wrong = await call(method, path, "nope", method === "POST" ? { worker: "mac" } : undefined);
      expect(wrong.status).toBe(401);
    }
  });

  test("tokens are not interchangeable", async () => {
    expect((await call("GET", "/api/tasks", WORKER)).status).toBe(401);
    expect((await call("POST", "/api/tasks", WORKER, { url: "https://x.com/a/status/1" })).status).toBe(401);
    expect((await call("POST", "/api/worker/claim", CLIENT, { worker: "mac" })).status).toBe(401);
  });

  test("an unset secret rejects everything", async () => {
    env.CLIENT_TOKEN = "";
    expect((await call("GET", "/api/tasks", "")).status).toBe(401);
    expect((await call("GET", "/api/tasks", CLIENT)).status).toBe(401);
  });
});

describe("client endpoints", () => {
  test("create returns 201 with a queued task", async () => {
    const res = await client("POST", "/api/tasks", {
      url: "https://x.com/user/status/123",
      platform: "x",
      mode: "single",
      filters: "a=b",
    });
    expect(res.status).toBe(201);
    expect(res.body).toMatchObject({
      url: "https://x.com/user/status/123",
      platform: "x",
      mode: "single",
      filters: "a=b",
      status: "queued",
      worker: "",
      lease_expires_at: null,
      attempts: 0,
      error: "",
      result: null,
    });
    expect(res.body.id).toBeString();
    expect(res.body.created_at).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/);
    expect(res.body.updated_at).toBe(res.body.created_at);
  });

  test("an active duplicate URL returns the existing task with 200", async () => {
    const first = await create("https://x.com/user/status/1");
    const again = await client("POST", "/api/tasks", { url: "https://x.com/user/status/1" });
    expect(again.status).toBe(200);
    expect(again.body.id).toBe(first.id);

    await claim();
    const whileProcessing = await client("POST", "/api/tasks", { url: "https://x.com/user/status/1" });
    expect(whileProcessing.status).toBe(200);
    expect(whileProcessing.body.id).toBe(first.id);
  });

  test("a finished URL can be queued again", async () => {
    const first = await create("https://x.com/user/status/1");
    await client("POST", `/api/tasks/${first.id}/cancel`);
    const again = await client("POST", "/api/tasks", { url: "https://x.com/user/status/1" });
    expect(again.status).toBe(201);
    expect(again.body.id).not.toBe(first.id);
  });

  test("invalid URLs and bodies are 400", async () => {
    for (const body of [{}, { url: "" }, { url: "ftp://x.com/a" }, { url: "not a url" }, { url: 5 }]) {
      const res = await client("POST", "/api/tasks", body);
      expect(res.status).toBe(400);
      expect(res.body.error).toBeString();
    }
    const res = await worker.fetch(
      new Request(BASE + "/api/tasks", { method: "POST", headers: { Authorization: `Bearer ${CLIENT}` }, body: "{" }),
      env,
    );
    expect(res.status).toBe(400);
  });

  test("get returns the task or 404", async () => {
    const task = await create("https://x.com/user/status/1");
    const got = await client("GET", `/api/tasks/${task.id}`);
    expect(got.status).toBe(200);
    expect(got.body).toEqual(task);
    const missing = await client("GET", "/api/tasks/nope");
    expect(missing.status).toBe(404);
    expect(missing.body.error).toBeString();
  });

  test("list is newest first, filters by status, and honours limit", async () => {
    const ids: string[] = [];
    for (let i = 1; i <= 5; i++) ids.push((await create(`https://x.com/user/status/${i}`)).id);

    const all = await client("GET", "/api/tasks");
    expect(all.status).toBe(200);
    expect(all.body.tasks.map((t: { id: string }) => t.id)).toEqual([...ids].reverse());

    const two = await client("GET", "/api/tasks?limit=2");
    expect(two.body.tasks.map((t: { id: string }) => t.id)).toEqual([ids[4], ids[3]]);

    await claim(); // takes the oldest
    const processing = await client("GET", "/api/tasks?status=processing");
    expect(processing.body.tasks.map((t: { id: string }) => t.id)).toEqual([ids[0]]);
    const queued = await client("GET", "/api/tasks?status=queued&limit=");
    expect(queued.body.tasks).toHaveLength(4);

    expect((await client("GET", "/api/tasks?status=bogus")).status).toBe(400);
  });

  test("list limit defaults to 50 and caps at 200", async () => {
    const insert = db.query(
      "INSERT INTO tasks (id, url, status, created_at, updated_at) VALUES (?, ?, 'completed', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')",
    );
    for (let i = 0; i < 250; i++) insert.run(`t${i}`, `https://x.com/u/status/${i}`);
    expect((await client("GET", "/api/tasks")).body.tasks).toHaveLength(50);
    expect((await client("GET", "/api/tasks?limit=1000")).body.tasks).toHaveLength(200);
    expect((await client("GET", "/api/tasks?limit=0")).body.tasks).toHaveLength(50);
  });

  test("cancel a queued or processing task, 409 once finished", async () => {
    const queued = await create("https://x.com/user/status/1");
    const res = await client("POST", `/api/tasks/${queued.id}/cancel`);
    expect(res.status).toBe(200);
    expect(res.body.status).toBe("cancelled");

    const again = await client("POST", `/api/tasks/${queued.id}/cancel`);
    expect(again.status).toBe(409);
    expect(again.body.error).toBeString();

    const other = await create("https://x.com/user/status/2");
    const claimed = (await claim()).body.task;
    expect(claimed.id).toBe(other.id);
    const cancelled = await client("POST", `/api/tasks/${other.id}/cancel`);
    expect(cancelled.status).toBe(200);
    expect(cancelled.body).toMatchObject({ status: "cancelled", lease_expires_at: null });

    const done = await create("https://x.com/user/status/3");
    await claim();
    await work("POST", `/api/worker/tasks/${done.id}/complete`, { worker: "mac", status: "completed" });
    expect((await client("POST", `/api/tasks/${done.id}/cancel`)).status).toBe(409);

    expect((await client("POST", "/api/tasks/nope/cancel")).status).toBe(404);
  });
});

describe("worker endpoints", () => {
  test("claim returns 204 with no body when empty", async () => {
    const res = await worker.fetch(
      new Request(BASE + "/api/worker/claim", {
        method: "POST",
        headers: { Authorization: `Bearer ${WORKER}` },
        body: JSON.stringify({ worker: "mac" }),
      }),
      env,
    );
    expect(res.status).toBe(204);
    expect(await res.text()).toBe("");
  });

  test("claim requires a worker name", async () => {
    await create("https://x.com/user/status/1");
    expect((await work("POST", "/api/worker/claim", {})).status).toBe(400);
  });

  test("claim, renew, complete", async () => {
    const task = await create("https://x.com/user/status/1");
    const before = Date.now();

    const claimed = await claim("mac", 300);
    expect(claimed.status).toBe(200);
    expect(claimed.body.task).toMatchObject({ id: task.id, status: "processing", worker: "mac", attempts: 1 });
    const lease = Date.parse(claimed.body.task.lease_expires_at) - before;
    expect(lease).toBeGreaterThan(298_000);
    expect(lease).toBeLessThanOrEqual(301_000);

    expect((await claim("other")).status).toBe(204); // nothing else to take

    const renewed = await work("POST", `/api/worker/tasks/${task.id}/renew`, { worker: "mac", lease_seconds: 600 });
    expect(renewed.status).toBe(200);
    expect(Date.parse(renewed.body.task.lease_expires_at) - before).toBeGreaterThan(598_000);
    expect(renewed.body.task.attempts).toBe(1);

    const result = { local_id: "abc", title: "A post", files: ["user_1.mp4"] };
    const done = await work("POST", `/api/worker/tasks/${task.id}/complete`, {
      worker: "mac",
      status: "completed",
      result,
    });
    expect(done.status).toBe(200);
    expect(done.body.task).toMatchObject({ status: "completed", worker: "mac", lease_expires_at: null, error: "", result });

    expect((await client("GET", `/api/tasks/${task.id}`)).body.result).toEqual(result);
  });

  test("claims take the oldest task and never the same one twice", async () => {
    const a = await create("https://x.com/user/status/1");
    const b = await create("https://x.com/user/status/2");
    const [c1, c2, c3] = await Promise.all([claim("w1"), claim("w2"), claim("w3")]);
    expect(c1.body.task.id).toBe(a.id);
    expect(c2.body.task.id).toBe(b.id);
    expect(c3.status).toBe(204);
  });

  test("complete with failed status and an error", async () => {
    const task = await create("https://x.com/user/status/1");
    await claim();
    const res = await work("POST", `/api/worker/tasks/${task.id}/complete`, {
      worker: "mac",
      status: "failed",
      error: "yt-dlp exited 1",
    });
    expect(res.status).toBe(200);
    expect(res.body.task).toMatchObject({ status: "failed", error: "yt-dlp exited 1", result: null });
  });

  test("complete rejects other statuses and non-object results", async () => {
    const task = await create("https://x.com/user/status/1");
    await claim();
    const path = `/api/worker/tasks/${task.id}/complete`;
    expect((await work("POST", path, { worker: "mac", status: "queued" })).status).toBe(400);
    expect((await work("POST", path, { worker: "mac", status: "completed", result: [1] })).status).toBe(400);
    expect((await client("GET", `/api/tasks/${task.id}`)).body.status).toBe("processing");
  });

  test("renew and complete are 409 with the status after cancel", async () => {
    const task = await create("https://x.com/user/status/1");
    await claim();
    await client("POST", `/api/tasks/${task.id}/cancel`);

    const renewed = await work("POST", `/api/worker/tasks/${task.id}/renew`, { worker: "mac", lease_seconds: 300 });
    expect(renewed.status).toBe(409);
    expect(renewed.body).toMatchObject({ status: "cancelled" });
    expect(renewed.body.error).toBeString();

    const done = await work("POST", `/api/worker/tasks/${task.id}/complete`, { worker: "mac", status: "completed" });
    expect(done.status).toBe(409);
    expect(done.body.status).toBe("cancelled");
    expect((await client("GET", `/api/tasks/${task.id}`)).body.status).toBe("cancelled");
  });

  test("renew and complete are 404 for unknown tasks and 409 for another worker", async () => {
    expect((await work("POST", "/api/worker/tasks/nope/renew", { worker: "mac" })).status).toBe(404);
    expect((await work("POST", "/api/worker/tasks/nope/complete", { worker: "mac", status: "failed" })).status).toBe(404);

    const task = await create("https://x.com/user/status/1");
    await claim("mac");
    const res = await work("POST", `/api/worker/tasks/${task.id}/renew`, { worker: "pc" });
    expect(res.status).toBe(409);
    expect(res.body.status).toBe("processing");
  });

  test("an expired lease is reclaimed by another worker", async () => {
    const task = await create("https://x.com/user/status/1");
    await claim("mac");
    expect((await claim("pc")).status).toBe(204);

    expireLease(task.id);
    const reclaimed = await claim("pc");
    expect(reclaimed.status).toBe(200);
    expect(reclaimed.body.task).toMatchObject({ id: task.id, worker: "pc", status: "processing", attempts: 2 });
    expect(Date.parse(reclaimed.body.task.lease_expires_at)).toBeGreaterThan(Date.now());

    // The vanished worker has lost it.
    const stale = await work("POST", `/api/worker/tasks/${task.id}/renew`, { worker: "mac" });
    expect(stale.status).toBe(409);
    expect(stale.body.status).toBe("processing");
    const staleDone = await work("POST", `/api/worker/tasks/${task.id}/complete`, { worker: "mac", status: "completed" });
    expect(staleDone.status).toBe(409);

    const done = await work("POST", `/api/worker/tasks/${task.id}/complete`, { worker: "pc", status: "completed" });
    expect(done.status).toBe(200);
  });

  test("an expired lease and a queued task are claimed oldest first", async () => {
    const old = await create("https://x.com/user/status/1");
    await claim("mac");
    const fresh = await create("https://x.com/user/status/2");
    expireLease(old.id);
    expect((await claim("pc")).body.task.id).toBe(old.id);
    expect((await claim("pc")).body.task.id).toBe(fresh.id);
  });

  test("lease_seconds is clamped to 30-3600", async () => {
    const cases: [unknown, number][] = [
      [1, 30],
      [-5, 30],
      [99_999, 3600],
      ["x", 300],
      [undefined, 300],
    ];
    for (const [i, [leaseSeconds, expected]] of cases.entries()) {
      await create(`https://x.com/user/status/${i}`);
      const before = Date.now();
      const res = await work("POST", "/api/worker/claim", { worker: "mac", lease_seconds: leaseSeconds });
      const lease = (Date.parse(res.body.task.lease_expires_at) - before) / 1000;
      expect(lease).toBeGreaterThan(expected - 2);
      expect(lease).toBeLessThanOrEqual(expected + 1);
    }

    const task = (await client("GET", "/api/tasks?status=processing&limit=1")).body.tasks[0];
    const before = Date.now();
    const renewed = await work("POST", `/api/worker/tasks/${task.id}/renew`, { worker: "mac", lease_seconds: 5 });
    const lease = (Date.parse(renewed.body.task.lease_expires_at) - before) / 1000;
    expect(lease).toBeGreaterThan(28);
    expect(lease).toBeLessThanOrEqual(31);
  });
});

test("unknown routes are 404", async () => {
  expect((await client("GET", "/")).status).toBe(404);
  expect((await client("DELETE", "/api/tasks")).status).toBe(404);
  expect((await work("GET", "/api/worker/claim")).status).toBe(404);
});
