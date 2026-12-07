"use client";

import { RiExternalLinkLine } from "@remixicon/react";
import { api } from "@/lib/api";
import type { Download, DownloadMetadata } from "@/lib/types";
import { dateLabel } from "./center-ui";
import { DownloadProgressBar } from "./download-activity";
import { EagleGallery } from "./eagle-gallery";

interface InspectorOverviewTabProps {
  taskID: string;
  download?: Download;
  meta?: DownloadMetadata;
  busy: boolean;
  archived: boolean;
  hasFileSelection: boolean;
  onAction: (
    fn: () => Promise<unknown>,
    message: string,
    closeAfter?: boolean,
  ) => Promise<void>;
}

export function InspectorOverviewTab({
  taskID,
  download: d,
  meta,
  busy,
  archived,
  hasFileSelection,
  onAction,
}: InspectorOverviewTabProps) {
  return (
    <>
      <EagleGallery key={taskID} taskID={taskID} />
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
                    void onAction(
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
          {d.status === "processing" && <DownloadProgressBar id={d.id} />}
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
            {d.error_message && <p className="notice">{d.error_message}</p>}
          </section>
          <section>
            <h3>Destination</h3>
            {d.eagle ? (
              <>
                <p className="destination-name">
                  Eagle{" "}
                  <span className="muted">/ {d.eagle.library.name}</span>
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
                  void onAction(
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
                  void onAction(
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
                  void onAction(
                    () => api.cancelDownload(d.id),
                    "Download cancelled",
                  )
                }
              >
                Cancel download
              </button>
            ) : (
              <button
                hidden={hasFileSelection}
                className="secondary-button"
                disabled={busy}
                onClick={() =>
                  void onAction(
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
    </>
  );
}
