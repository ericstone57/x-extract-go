"use client";

import { useState } from "react";
import { RiFolderLine } from "@remixicon/react";
import { api } from "@/lib/api";
import type { Download, DownloadFile, FileRecord } from "@/lib/types";
import { dateLabel, fileSize } from "./center-ui";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "./ui/dialog";

interface InspectorFilesTabProps {
  download?: Download;
  records: FileRecord[];
  total: number;
  isLoading: boolean;
  isError: boolean;
  cursor: string;
  nextCursor?: string;
  busy: boolean;
  onCursorChange: (cursor: string) => void;
  onRetry: () => void;
  onAction: (
    fn: () => Promise<unknown>,
    message: string,
    closeAfter?: boolean,
  ) => Promise<void>;
}

export function InspectorFilesTab({
  download: d,
  records,
  total,
  isLoading,
  isError,
  cursor,
  nextCursor,
  busy,
  onCursorChange,
  onRetry,
  onAction,
}: InspectorFilesTabProps) {
  const [available, setAvailable] = useState<DownloadFile[] | null>(null);
  const [record, setRecord] = useState<FileRecord | null>(null);
  const [name, setName] = useState("");
  const [location, setLocation] = useState("");

  return (
    <>
      <h3>{total} file records</h3>
      <p className="muted mb-4">
        History is retained when local copies are removed.
      </p>
      {isLoading && <p>Loading file records…</p>}
      {isError && (
        <p className="notice">
          File history could not be loaded.{" "}
          <button onClick={onRetry}>Try again</button>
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
            {f.original_path && <p className="file-path">{f.original_path}</p>}
            {f.destinations?.map((dest) => (
              <div className="receipt" key={dest.id}>
                <strong>
                  {dest.kind === "eagle" ? "Eagle · " : ""}
                  {dest.name}
                </strong>
                <span>{dest.status}</span>
                <p className="file-path">{dest.location}</p>
                {dest.external_id && (
                  <p className="muted text-xs">Item {dest.external_id}</p>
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
      {!isLoading && !records.length && (
        <p className="notice">No file records were captured for this task.</p>
      )}
      <div className="flex gap-3">
        {cursor && (
          <button className="text-button" onClick={() => onCursorChange("")}>
            First files
          </button>
        )}
        {nextCursor && (
          <button
            className="text-button"
            onClick={() => onCursorChange(nextCursor)}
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
              void onAction(async () => {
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
                void onAction(() => api.sendDownloadFiles(d.id), "Files sent")
              }
            >
              Send files to Telegram
            </button>
          )}
        </section>
      )}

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
            Add a reference to where you saved this file. This does not move or
            verify the file.
          </p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (record)
                void onAction(async () => {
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
    </>
  );
}
