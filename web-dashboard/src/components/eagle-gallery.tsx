"use client";

import { useEffect, useState } from "react";
import { useCustom } from "@refinedev/core";
import { RiImageLine, RiRefreshLine } from "@remixicon/react";
import { api } from "@/lib/api";
import type { CatalogPage, FileRecord } from "@/lib/types";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "./ui/dialog";

function EagleThumbnail({ file, onOpen }: { file: FileRecord; onOpen: (src: string, name: string) => void }) {
  const [src, setSrc] = useState("");
  const [failed, setFailed] = useState(false);
  const [accessBlocked, setAccessBlocked] = useState(false);
  const [errorText, setErrorText] = useState("");
  const [attempt, setAttempt] = useState(0);
  const linked = file.destinations?.some(d => d.kind === "eagle" && d.external_id && ["linked", "imported"].includes(d.status));
  useEffect(() => {
    if (!linked) return;
    const controller = new AbortController();
    let objectURL = "";
    setSrc("");
    setFailed(false);
    setAccessBlocked(false);
    setErrorText("");
    const token = api.getRemoteToken();
    fetch(`/api/v1/catalog/files/${encodeURIComponent(file.id)}/thumbnail`, {
      signal: controller.signal,
      headers: token ? { Authorization: `Bearer ${token}` } : {},
      credentials: "same-origin",
    }).then(async response => {
      if (!response.ok) {
        const error = await response.json().catch(() => ({}));
        if (!controller.signal.aborted) {
          setAccessBlocked(error.code === "thumbnail_access_denied");
          setErrorText(error.error || "Preview unavailable");
        }
        throw new Error("Preview unavailable");
      }
      const blob = await response.blob();
      if (controller.signal.aborted) return;
      objectURL = URL.createObjectURL(blob);
      setSrc(objectURL);
    }).catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => { controller.abort(); if (objectURL) URL.revokeObjectURL(objectURL); };
  }, [file.id, linked, attempt]);
  return <figure className="eagle-thumbnail">
    {src && !failed ? <button className="eagle-thumbnail-image" aria-label={`Enlarge preview of ${file.name}`} onClick={() => onOpen(src, file.name)}>
      {/* Served by our authenticated, task-scoped thumbnail endpoint. */}
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img src={src} alt={file.name} onError={() => setFailed(true)} />
    </button> : <div className="eagle-thumbnail-placeholder" aria-live="polite">
      <RiImageLine size={24} aria-hidden="true" />
      <span title={errorText}>{!linked ? "No Eagle link" : failed ? (accessBlocked ? "Storage access blocked" : "Preview unavailable") : "Loading preview…"}</span>
      {linked && failed && <button className="text-button" onClick={() => setAttempt(n => n + 1)} aria-label={`Retry preview of ${file.name}`}><RiRefreshLine size={14} aria-hidden="true" /> Retry</button>}
    </div>}
    <figcaption title={file.name}>{file.name}</figcaption>
  </figure>;
}

export function EagleGallery({ taskID }: { taskID: string }) {
  const [cursor, setCursor] = useState("");
  const [previous, setPrevious] = useState<string[]>([]);
  const [preview, setPreview] = useState<{src: string; name: string} | null>(null);
  const query = useCustom<CatalogPage<FileRecord>>({
    url: "/catalog/files", method: "get",
    config: { query: { task_id: taskID, limit: 6, cursor } },
    queryOptions: { retry: false },
  }).query;
  const page = query.data?.data;
  if (!query.isLoading && !query.isError && !page?.items.length) return null;
  return <section className="eagle-gallery" aria-label="File previews">
    <div className="eagle-gallery-heading"><h3>File previews</h3>{page && <span className="muted">{page.total} {page.total === 1 ? "file" : "files"}</span>}</div>
    {query.isLoading ? <p className="muted">Loading previews…</p> : query.isError ? <p className="notice">Could not load file previews. <button className="text-button" onClick={() => void query.refetch()}>Try again</button></p> : <>
      <div className="eagle-thumbnail-grid">{page?.items.map(file => <EagleThumbnail key={file.id} file={file} onOpen={(src, name) => setPreview({src, name})} />)}</div>
      <p className="eagle-gallery-help muted">Eagle previews are cached for later viewing. For an unavailable preview, open its original library in Eagle.</p>
      {(previous.length > 0 || page?.next_cursor) && <div className="eagle-gallery-pages">
        <button className="secondary-button" disabled={!previous.length} onClick={() => { setCursor(previous[previous.length - 1]); setPrevious(previous.slice(0, -1)); }}>Previous</button>
        <span className="muted">Page {previous.length + 1}</span>
        <button className="secondary-button" disabled={!page?.next_cursor} onClick={() => { setPrevious([...previous, cursor]); setCursor(page!.next_cursor!); }}>Next</button>
      </div>}
    </>}
    <Dialog open={!!preview} onOpenChange={open => { if (!open) setPreview(null); }}>
      <DialogContent className="eagle-preview-dialog">
        <DialogHeader><DialogTitle>{preview?.name || "File preview"}</DialogTitle></DialogHeader>
        {/* eslint-disable-next-line @next/next/no-img-element */}
        {preview && <img className="eagle-preview-large" src={preview.src} alt={preview.name} />}
        <p className="muted text-xs">Eagle thumbnail · preview quality</p>
      </DialogContent>
    </Dialog>
  </section>;
}
