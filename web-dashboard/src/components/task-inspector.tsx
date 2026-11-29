"use client";
import { useEffect, useRef, useState } from "react";
import { useTaskEvents } from "@/hooks/use-task-events";
import { useCustom } from "@refinedev/core";
import * as Tabs from "@radix-ui/react-tabs";
import * as Sheet from "@radix-ui/react-dialog";
import {
  RiCloseLine,
  RiExternalLinkLine,
  RiFolderLine,
} from "@remixicon/react";
import { api } from "@/lib/api";
import { EagleGallery } from "./eagle-gallery";
import type {
  Download,
  DownloadMetadata,
  FileRecord,
  CatalogPage,
  DownloadFile,
} from "@/lib/types";
import { useToast } from "./ui/toast";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "./ui/dialog";
import { DownloadProgressBar, DownloadLogPanel } from "./downloads-table";
import {
  SourceIcon,
  StatusIcon,
  OriginalLink,
  fileSize,
  dateLabel,
} from "./center-ui";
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
  const [tab, setTab] = useState(selection.file ? "files" : "overview"),
    [busy, setBusy] = useState(false),
    [mobile, setMobile] = useState(false),
    [available, setAvailable] = useState<DownloadFile[] | null>(null),
    [cursor, setCursor] = useState(""),
    [record, setRecord] = useState<FileRecord | null>(null),
    [name, setName] = useState(""),
    [location, setLocation] = useState("");
  const { addToast } = useToast();
  const refetchRef = useRef<() => void>(() => {});
  const streaming = useTaskEvents((changes) => {
    if (changes.some((e) => e.task_id === selection.id || e.task_id === "*")) refetchRef.current();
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
  async function action(fn: () => Promise<unknown>, message: string, closeAfter = false) {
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
                <EagleGallery key={selection.id} taskID={selection.id} />
                {d && (
                  <>
                    <section>
                      <h3>Post content</h3>
                      <p className="caption-content">
                        {meta?.description || "No caption saved."}
                      </p>
                      {d.platform === "telegram" && d.status === "completed" && (
                        <>
                          <button
                            className="primary-button"
                            disabled={busy}
                            onClick={() =>
                              action(
                                () => api.refreshCaption(d.id),
                                "Caption refreshed in the task and Eagle",
                              )
                            }
                          >
                            {busy ? "Working…" : "Retrieve caption & update Eagle"}
                          </button>
                          <p className="muted text-xs mt-3">
                            Retrieves the message text without downloading the media
                            again.
                          </p>
                        </>
                      )}
                    </section>
                    <section>
                      <h3>Original post</h3>
                      <a
                        className="source-address"
                        href={/^https?:\/\//i.test(d.url) ? d.url : undefined}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {d.url}
                        <RiExternalLinkLine size={15} />
                      </a>
                    </section>
                    {d.status === "processing" && (
                      <DownloadProgressBar id={d.id} />
                    )}
                    <section>
                      <h3>Download</h3>
                      <dl className="detail-grid">
                        <dt>Added</dt>
                        <dd>{dateLabel(d.created_at)}</dd>
                        <dt>Completed</dt>
                        <dd>{dateLabel(d.completed_at)}</dd>
                        <dt>Mode</dt>
                        <dd>{d.mode}</dd>
                        <dt>Retries</dt>
                        <dd>{d.retry_count}</dd>
                      </dl>
                      {d.error_message && (
                        <p className="notice">{d.error_message}</p>
                      )}
                    </section>
                    <section>
                      <h3>Destination</h3>
                      {d.eagle ? (
                        <>
                          <p className="destination-name">
                            Eagle{" "}
                            <span className="muted">
                              / {d.eagle.library.name}
                            </span>
                          </p>
                          <dl className="detail-grid">
                            <dt>Import</dt>
                            <dd>{d.eagle.import_status}</dd>
                            <dt>Caption</dt>
                            <dd>{d.eagle.caption_status}</dd>
                            <dt>Last check</dt>
                            <dd>{dateLabel(d.eagle.checked_at)}</dd>
                          </dl>
                          {(d.eagle.import_error || d.eagle.caption_error) && (
                            <p className="notice">
                              {d.eagle.import_error || d.eagle.caption_error}
                            </p>
                          )}
                        </>
                      ) : (
                        <p className="muted">No destination linked yet.</p>
                      )}
                      {d.status === "completed" && (
                        <button
                          className="secondary-button mt-3"
                          disabled={busy}
                          onClick={() =>
                            action(
                              () => api.linkEagleItems(d.id),
                              "Eagle links checked",
                            )
                          }
                        >
                          Check Eagle links
                        </button>
                      )}
                    </section>
                    <div className="inspector-actions">
                      {(d.status === "failed" || d.status === "cancelled") && (
                        <button
                          className="secondary-button"
                          disabled={busy}
                          onClick={() =>
                            action(
                              () => api.retryDownload(d.id),
                              "Download queued",
                            )
                          }
                        >
                          Retry download
                        </button>
                      )}
                      {d.status === "queued" || d.status === "processing" ? (
                        <button
                          className="secondary-button"
                          disabled={busy}
                          onClick={() =>
                            action(
                              () => api.cancelDownload(d.id),
                              "Download cancelled",
                            )
                          }
                        >
                          Cancel download
                        </button>
                      ) : (
                        <button
                          hidden={!!selection.file}
                          className="secondary-button"
                          disabled={busy}
                          onClick={() =>
                            action(
                              () =>
                                api.request(`/catalog/tasks/${d.id}/archive`, {
                                  method: "POST",
                                  body: JSON.stringify({ archived: !archived }),
                                }),
                              archived
                                ? "Task restored"
                                : "Task archived; file history retained",
                              true,
                            )
                          }
                        >
                          {archived ? "Restore task" : "Archive task"}
                        </button>
                      )}
                    </div>
                  </>
                )}
              </Tabs.Content>
              <Tabs.Content value="files">
                <h3>{files.data?.data.total ?? records.length} file records</h3>
                <p className="muted mb-4">
                  History is retained when local copies are removed.
                </p>
                {files.isLoading && <p>Loading file records…</p>}
                {files.isError && (
                  <p className="notice">
                    File history could not be loaded.{" "}
                    <button onClick={() => void files.refetch()}>
                      Try again
                    </button>
                  </p>
                )}
                {records.map((f) => (
                  <section className="file-record" key={f.id}>
                    <h3>
                      <RiFolderLine size={16} />
                      {f.name}
                    </h3>
                    <p className="muted text-xs">
                      {fileSize(f.size)} · Recorded{" "}
                      {new Date(f.recorded_at).toLocaleDateString()}
                    </p>
                    <p className="file-destination-label">
                      {f.destinations?.length
                        ? f.destinations
                            .map((dest) =>
                              dest.kind === "eagle"
                                ? `Eagle · ${dest.name}`
                                : dest.name,
                            )
                            .join(" / ")
                        : "No destination recorded"}
                    </p>
                    <details className="file-technical">
                      <summary>Locations & identifiers</summary>
                      {f.original_path && (
                        <p className="file-path">{f.original_path}</p>
                      )}
                      {f.destinations?.map((dest) => (
                        <div className="receipt" key={dest.id}>
                          <strong>
                            {dest.kind === "eagle" ? "Eagle · " : ""}
                            {dest.name}
                          </strong>
                          <span>{dest.status}</span>
                          <p className="file-path">{dest.location}</p>
                          {dest.external_id && (
                            <p className="muted text-xs">
                              Item {dest.external_id}
                            </p>
                          )}
                          <p className="muted text-xs">
                            {dest.checked_at
                              ? `Last verified ${dateLabel(dest.checked_at)}`
                              : "Location recorded · availability not verified"}
                          </p>
                        </div>
                      ))}
                      <button
                        className="text-button"
                        onClick={() => {
                          setRecord(f);
                          setName("");
                          setLocation("");
                        }}
                      >
                        Record another location
                      </button>
                    </details>
                  </section>
                ))}
                {!files.isLoading && !records.length && (
                  <p className="notice">
                    No file records were captured for this task.
                  </p>
                )}
                <div className="flex gap-3">
                  {cursor && (
                    <button
                      className="text-button"
                      onClick={() => setCursor("")}
                    >
                      First files
                    </button>
                  )}
                  {files.data?.data.next_cursor && (
                    <button
                      className="text-button"
                      onClick={() => setCursor(files.data!.data.next_cursor!)}
                    >
                      Next files
                    </button>
                  )}
                </div>
                {d?.status === "completed" && (
                  <section>
                    <h3>Available files</h3>
                    <button
                      className="secondary-button"
                      disabled={busy}
                      onClick={() =>
                        action(async () => {
                          setAvailable(await api.getDownloadFiles(d.id));
                        }, "File availability checked")
                      }
                    >
                      Find available files
                    </button>
                    {available?.length === 0 && (
                      <p className="muted mt-3">
                        No accessible files found. Your history is retained.
                      </p>
                    )}
                    {available?.map((f) => (
                      <div className="available-file" key={f.id}>
                        <span>{f.name}</span>
                        <a href={api.fileURL(f.download_url)} download>
                          Download
                        </a>
                        {f.preview_url && (
                          <a
                            href={api.fileURL(f.preview_url)}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            Preview
                          </a>
                        )}
                      </div>
                    ))}
                    {!!available?.length && (
                      <button
                        className="secondary-button mt-3"
                        disabled={busy}
                        onClick={() =>
                          action(
                            () => api.sendDownloadFiles(d.id),
                            "Files sent",
                          )
                        }
                      >
                        Send files to Telegram
                      </button>
                    )}
                  </section>
                )}
              </Tabs.Content>
              <Tabs.Content value="activity">
                {d && <DownloadLogPanel download={d} />}
              </Tabs.Content>
            </div>
          </Tabs.Root>
          <Dialog
            open={!!record}
            onOpenChange={(open) => {
              if (!open) setRecord(null);
            }}
          >
            <DialogContent>
              <DialogHeader>
                <DialogTitle>Record file location</DialogTitle>
              </DialogHeader>
              <p className="muted mb-4">
                Add a reference to where you saved this file. This does not move
                or verify the file.
              </p>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  if (record)
                    void action(async () => {
                      await api.request(
                        `/catalog/files/${record.id}/destinations`,
                        {
                          method: "POST",
                          body: JSON.stringify({ name, location }),
                        },
                      );
                      setRecord(null);
                    }, "Location recorded");
                }}
              >
                <label className="field-label">
                  Application or folder
                  <input
                    required
                    maxLength={120}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="e.g. External archive"
                  />
                </label>
                <label className="field-label mt-3">
                  Location
                  <input
                    required
                    maxLength={2000}
                    value={location}
                    onChange={(e) => setLocation(e.target.value)}
                    placeholder="Folder path or application reference"
                  />
                </label>
                <button className="primary-button mt-5" disabled={busy}>
                  Save location
                </button>
              </form>
            </DialogContent>
          </Dialog>
        </Sheet.Content>
      </Sheet.Portal>
    </Sheet.Root>
  );
}
