"use client";

import { useEffect, useRef, useState } from "react";
import { useCustom } from "@refinedev/core";
import * as Tabs from "@radix-ui/react-tabs";
import * as Sheet from "@radix-ui/react-dialog";
import { RiCloseLine } from "@remixicon/react";
import { useTaskEvents } from "@/hooks/use-task-events";
import type {
  CatalogPage,
  Download,
  DownloadMetadata,
  FileRecord,
} from "@/lib/types";
import { useToast } from "./ui/toast";
import { DownloadLogPanel } from "./download-activity";
import { OriginalLink, SourceIcon, StatusIcon } from "./center-ui";
import { InspectorOverviewTab } from "./inspector-overview-tab";
import { InspectorFilesTab } from "./inspector-files-tab";

export function TaskInspector({
  selection,
  onClose,
  onChange,
  archived,
}: {
  selection: { id: string; title: string; file?: FileRecord };
  onClose: () => void;
  onChange: () => void;
  archived: boolean;
}) {
  const [tab, setTab] = useState(selection.file ? "files" : "overview");
  const [busy, setBusy] = useState(false);
  const [mobile, setMobile] = useState(false);
  const [cursor, setCursor] = useState("");
  const { addToast } = useToast();
  const refetchRef = useRef<() => void>(() => {});
  const streaming = useTaskEvents((changes) => {
    if (changes.some((e) => e.task_id === selection.id || e.task_id === "*")) {
      refetchRef.current();
    }
  });

  const task = useCustom<Download>({
    url: `/downloads/${selection.id}`,
    config: { query: { include_log: false } },
    method: "get",
    queryOptions: {
      retry: false,
      // Server events drive refreshes; poll only while the stream is down.
      refetchInterval: tab === "overview" && !streaming ? 10000 : false,
    },
  }).query;

  const files = useCustom<CatalogPage<FileRecord>>({
    url: "/catalog/files",
    method: "get",
    config: { query: { task_id: selection.id, limit: 50, cursor } },
    queryOptions: { enabled: tab === "files", retry: false },
  }).query;

  refetchRef.current = () => void task.refetch();
  const d = task.data?.data;

  let meta: DownloadMetadata | undefined;
  try {
    meta = JSON.parse(d?.metadata || "{}");
  } catch {}

  useEffect(() => {
    const q = window.matchMedia("(max-width: 1100px)");
    const change = () => setMobile(q.matches);
    change();
    q.addEventListener("change", change);
    return () => q.removeEventListener("change", change);
  }, []);

  async function action(
    fn: () => Promise<unknown>,
    message: string,
    closeAfter = false,
  ) {
    setBusy(true);
    try {
      await fn();
      addToast({ type: "success", title: message });
      await task.refetch();
      if (tab === "files") await files.refetch();
      onChange();
      if (closeAfter) onClose();
    } catch (e) {
      addToast({
        type: "error",
        title: "Action could not be completed",
        description: e instanceof Error ? e.message : String(e),
      });
    } finally {
      setBusy(false);
    }
  }

  const records =
    files.data?.data.items || (selection.file ? [selection.file] : []);

  return (
    <Sheet.Root
      open
      modal={mobile}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <Sheet.Portal>
        {mobile && <Sheet.Overlay className="inspector-overlay" />}
        <Sheet.Content
          className="task-inspector"
          aria-describedby={undefined}
          onInteractOutside={(e) => {
            if (!mobile) e.preventDefault();
          }}
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            document
              .querySelector<HTMLButtonElement>("tr.selected .row-title")
              ?.focus();
          }}
        >
          <header className="inspector-header">
            <span>TASK DETAILS</span>
            <Sheet.Close
              className="icon-button"
              aria-label="Close task details"
            >
              <RiCloseLine size={20} />
            </Sheet.Close>
          </header>
          <div className="inspector-title">
            <Sheet.Title>{selection.title}</Sheet.Title>
            <div className="task-meta">
              {d && (
                <>
                  <SourceIcon platform={d.platform} />
                  <StatusIcon status={d.status} />
                  <span>
                    {d.status === "completed" ? "Downloaded" : d.status}
                  </span>
                </>
              )}
              <span className="task-id" title={selection.id}>
                #{selection.id.slice(0, 8)}
              </span>
              <OriginalLink url={d?.url || selection.file?.source_url || ""} />
            </div>
          </div>
          <Tabs.Root value={tab} onValueChange={setTab}>
            <Tabs.List className="inspector-tabs" aria-label="Task details">
              {["overview", "files", "activity"].map((t) => (
                <Tabs.Trigger key={t} value={t}>
                  {t[0].toUpperCase() + t.slice(1)}
                </Tabs.Trigger>
              ))}
            </Tabs.List>
            <div className="inspector-body">
              {task.isLoading && <p className="muted">Loading task…</p>}
              {task.isError && (
                <p className="notice">
                  Task details are unavailable. Any saved file records remain
                  below.
                </p>
              )}
              <Tabs.Content value="overview">
                <InspectorOverviewTab
                  taskID={selection.id}
                  download={d}
                  meta={meta}
                  busy={busy}
                  archived={archived}
                  hasFileSelection={!!selection.file}
                  onAction={action}
                />
              </Tabs.Content>
              <Tabs.Content value="files">
                <InspectorFilesTab
                  download={d}
                  records={records}
                  total={files.data?.data.total ?? records.length}
                  isLoading={files.isLoading}
                  isError={files.isError}
                  cursor={cursor}
                  nextCursor={files.data?.data.next_cursor}
                  busy={busy}
                  onCursorChange={setCursor}
                  onRetry={() => void files.refetch()}
                  onAction={action}
                />
              </Tabs.Content>
              <Tabs.Content value="activity">
                {d && <DownloadLogPanel download={d} />}
              </Tabs.Content>
            </div>
          </Tabs.Root>
        </Sheet.Content>
      </Sheet.Portal>
    </Sheet.Root>
  );
}
