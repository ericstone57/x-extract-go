"use client";

import { useState, useEffect } from "react";
import { DownloadCloud, Eye, FileText, Folder, Loader2, Send } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useToast } from "@/components/ui/toast";
import { api } from "@/lib/api";
import type { Download, DownloadFile, DownloadMetadata } from "@/lib/types";
import { formatBytes, formatDate, getFileName } from "@/lib/utils";
import { DownloadLogPanel, DownloadProgressBar } from "./download-activity";

const EAGLE_IMPORT_LABELS: Record<string, string> = {
  importing: "Importing",
  imported: "Imported",
  linked: "Linked",
  partial: "Partly imported",
  failed: "Import needs attention",
  pending: "Awaiting verification",
};

const EAGLE_CAPTION_LABELS: Record<string, string> = {
  synced: "Synced",
  missing: "Missing",
  partial: "Partly synced",
  failed: "Sync failed",
  skipped: "Existing notes kept",
  needs_attention: "Needs attention",
  unknown: "Not checked",
};

export function eagleImportLabel(status: string): string {
  return EAGLE_IMPORT_LABELS[status] || "Not checked";
}

export function eagleCaptionLabel(status: string): string {
  return EAGLE_CAPTION_LABELS[status] || "Not checked";
}

function DownloadFilesPanel({ download }: { download: Download }) {
  const [files, setFiles] = useState<DownloadFile[]>([]);
  const [loading, setLoading] = useState(download.status === "completed");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const { addToast } = useToast();

  useEffect(() => {
    let cancelled = false;
    if (download.status !== "completed") {
      setLoading(false);
      return;
    }

    const loadFiles = async () => {
      setLoading(true);
      setError("");
      try {
        const result = await api.getDownloadFiles(download.id);
        if (!cancelled) setFiles(result);
      } catch (err) {
        if (!cancelled) setError(err instanceof Error ? err.message : "Failed to load files");
      } finally {
        if (!cancelled) setLoading(false);
      }
    };

    loadFiles();
    return () => {
      cancelled = true;
    };
  }, [download.id, download.status]);

  const handleSend = async () => {
    setSending(true);
    try {
      const result = await api.sendDownloadFiles(download.id);
      addToast({ type: "success", title: "Send requested", description: result.message });
    } catch (err) {
      addToast({
        type: "error",
        title: "Send failed",
        description: err instanceof Error ? err.message : "Remote sender is not configured",
      });
    } finally {
      setSending(false);
    }
  };

  if (loading) {
    return <p className="pl-6 text-sm text-muted-foreground">Loading files...</p>;
  }

  if (error) {
    return <p className="pl-6 text-sm text-destructive">{error}</p>;
  }

  if (files.length === 0) {
    return <p className="pl-6 text-sm text-muted-foreground">No files found on disk.</p>;
  }

  return (
    <div className="pl-6 space-y-2">
      <div className="flex items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">
          {files.length} file{files.length !== 1 ? "s" : ""} ·{" "}
          {formatBytes(files.reduce((sum, file) => sum + file.size, 0))}
        </p>
        <Button
          variant="outline"
          size="sm"
          onClick={handleSend}
          disabled={sending}
          title="Send files through the configured remote sender"
        >
          {sending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}
          Send
        </Button>
      </div>
      <div className="space-y-1">
        {files.map((file) => (
          <div
            key={file.id}
            className="flex items-center justify-between gap-3 rounded-md border bg-background px-3 py-2 text-sm"
          >
            <div className="flex min-w-0 items-center gap-2">
              <FileText className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <div className="min-w-0">
                <p className="truncate font-mono text-xs" title={file.name}>
                  {file.name}
                </p>
                <p className="text-xs text-muted-foreground">
                  {formatBytes(file.size)} · {file.content_type}
                </p>
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {file.previewable && file.preview_url && (
                <a
                  href={api.fileURL(file.preview_url)}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex h-8 w-8 items-center justify-center rounded-md hover:bg-accent"
                  title="Preview"
                >
                  <Eye className="h-4 w-4" />
                </a>
              )}
              <a
                href={api.fileURL(file.download_url)}
                className="inline-flex h-8 w-8 items-center justify-center rounded-md hover:bg-accent"
                title="Download"
              >
                <DownloadCloud className="h-4 w-4" />
              </a>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

interface DownloadRowDetailsProps {
  download: Download;
  metadata: DownloadMetadata | null;
  files: string[];
  isLoading: boolean;
  checkingEagle: boolean;
  onLinkEagle: (id: string) => void;
}

export function DownloadRowDetails({
  download,
  metadata,
  files,
  isLoading,
  checkingEagle,
  onLinkEagle,
}: DownloadRowDetailsProps) {
  return (
    <div className="space-y-3">
      {download.status === "completed" && (
        <section className="rounded-md border p-3 space-y-2">
          <div className="flex items-center justify-between gap-3">
            <div>
              <p className="text-sm font-medium">Eagle</p>
              <p className="text-xs text-muted-foreground">
                {download.eagle?.library.path
                  ? `Library: ${download.eagle.library.name}`
                  : "Link existing Eagle items to this task."}
              </p>
            </div>
            <Button
              variant="outline"
              size="sm"
              disabled={isLoading}
              onClick={() => onLinkEagle(download.id)}
            >
              {checkingEagle
                ? "Checking…"
                : download.eagle?.items.length
                  ? "Check Eagle link"
                  : "Link Eagle items"}
            </Button>
          </div>
          {download.eagle && (
            <>
              {download.eagle.library.path && (
                <p className="text-xs text-muted-foreground break-all">
                  {download.eagle.library.path}
                </p>
              )}
              <p className="text-xs text-muted-foreground">
                Last checked: {formatDate(download.eagle.checked_at)}
              </p>
              {(download.eagle.import_error || download.eagle.caption_error) && (
                <p className="text-sm text-destructive">
                  {download.eagle.caption_error || download.eagle.import_error}
                </p>
              )}
              <ul className="space-y-1">
                {download.eagle.items.map((item, index) => (
                  <li key={`${item.item_id}-${index}`} className="text-xs flex flex-wrap gap-x-3 gap-y-1">
                    <span>{item.file_path ? getFileName(item.file_path) : "Linked Eagle item"}</span>
                    <span className="font-mono text-muted-foreground">{item.item_id}</span>
                    <span>
                      {eagleImportLabel(item.import_status)} · Caption:{" "}
                      {eagleCaptionLabel(item.caption_status)}
                    </span>
                  </li>
                ))}
              </ul>
            </>
          )}
        </section>
      )}

      {(files.length > 0 || download.status === "completed") && (
        <>
          <div className="flex items-center gap-2 font-medium text-sm">
            <Folder className="h-4 w-4" />
            <span>Downloaded Files</span>
          </div>
          {download.status === "completed" ? (
            <DownloadFilesPanel download={download} />
          ) : (
            <div className="pl-6 space-y-1">
              {files.map((filePath, index) => (
                <div key={index} className="flex items-center gap-2 text-sm">
                  <FileText className="h-3 w-3 text-muted-foreground" />
                  <span className="font-mono text-xs truncate max-w-[600px]" title={filePath}>
                    {getFileName(filePath)}
                  </span>
                </div>
              ))}
            </div>
          )}
        </>
      )}

      {download.status === "processing" && (
        <div>
          <p className="text-xs font-medium text-muted-foreground mb-1">Progress:</p>
          <DownloadProgressBar id={download.id} />
        </div>
      )}

      <DownloadLogPanel download={download} />

      {download.error_message && (
        <div className="rounded-md bg-destructive/10 border border-destructive/20 px-3 py-2">
          <p className="text-xs font-medium text-destructive mb-1">Error:</p>
          <p className="text-sm text-destructive/90 whitespace-pre-wrap break-all">
            {download.error_message}
          </p>
        </div>
      )}

      {metadata?.description && (
        <div className="pt-2 border-t">
          <p className="text-xs font-medium text-muted-foreground mb-1">Description:</p>
          <p className="text-sm whitespace-pre-wrap">{metadata.description}</p>
        </div>
      )}

      {metadata?.tags && metadata.tags.length > 0 && (
        <div className="flex items-center gap-1 flex-wrap">
          <span className="text-xs font-medium text-muted-foreground">Tags:</span>
          {metadata.tags.map((tag) => (
            <Badge key={tag} variant="secondary" className="text-xs">
              {tag}
            </Badge>
          ))}
        </div>
      )}

      {files.length === 0 && !download.error_message && !metadata?.description && !metadata?.tags?.length && (
        <p className="text-sm text-muted-foreground">No details available yet.</p>
      )}
    </div>
  );
}
