"use client";

import { useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";

/**
 * A task change pushed by the server (GET /api/v1/events). After the stream
 * (re)connects, listeners get one event with task_id "*": changes made while
 * it was down were missed, so everything should be re-read.
 */
export interface TaskEvent {
  kind: "task.changed" | "task.deleted";
  task_id: string;
  status?: string;
}

export const RESYNC: TaskEvent = { kind: "task.changed", task_id: "*" };

type Listener = { onEvent: (e: TaskEvent) => void; onLive: (live: boolean) => void };

// One stream per page, shared by every component that listens.
const listeners = new Set<Listener>();
let source: EventSource | null = null;
let live = false;

function setLive(value: boolean) {
  live = value;
  listeners.forEach((l) => l.onLive(value));
}

function open() {
  if (source || typeof EventSource === "undefined") return;
  source = new EventSource(api.eventsURL());
  source.addEventListener("ready", () => {
    setLive(true);
    listeners.forEach((l) => l.onEvent(RESYNC));
  });
  source.addEventListener("task", (message) => {
    try {
      const event = JSON.parse((message as MessageEvent).data) as TaskEvent;
      listeners.forEach((l) => l.onEvent(event));
    } catch {}
  });
  // EventSource reconnects by itself; until it does, callers fall back to polling.
  source.onerror = () => setLive(false);
}

function close() {
  source?.close();
  source = null;
  setLive(false);
}

/**
 * Calls onEvent for every task change the server reports, batching bursts
 * into one call per `delayMs`. Returns whether the stream is connected, so
 * callers can poll only while it is not.
 */
export function useTaskEvents(onEvent: (events: TaskEvent[]) => void, delayMs = 400): boolean {
  const [connected, setConnected] = useState(live);
  const callback = useRef(onEvent);
  callback.current = onEvent;

  useEffect(() => {
    let pending: TaskEvent[] = [];
    let timer: ReturnType<typeof setTimeout> | null = null;
    const listener: Listener = {
      onLive: setConnected,
      onEvent: (event) => {
        pending.push(event);
        if (timer) return;
        timer = setTimeout(() => {
          const batch = pending;
          pending = [];
          timer = null;
          callback.current(batch);
        }, delayMs);
      },
    };
    listeners.add(listener);
    open();
    setConnected(live);
    return () => {
      listeners.delete(listener);
      if (timer) clearTimeout(timer);
      if (listeners.size === 0) close();
    };
  }, [delayMs]);

  return connected;
}
