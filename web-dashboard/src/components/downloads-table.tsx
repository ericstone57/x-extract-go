"use client";

import { Fragment, useState, useMemo, useEffect } from "react";
import dynamic from "next/dynamic";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Checkbox } from "@/components/ui/checkbox";
import { useToast } from "@/components/ui/toast";
import { api } from "@/lib/api";
import type { Download, DownloadFile, DownloadProgress } from "@/lib/types";
import { STATUS_COLORS, STATUS_LABELS, PLATFORM_LABELS } from "@/lib/types";
import {
  formatDate,
  truncateUrl,
  formatDuration,
  formatBytes,
  calculateDuration,
  parseMetadata,
  getFileName,
  truncateText,
} from "@/lib/utils";
import {
  RefreshCw,
  XCircle,
  Trash2,
  ExternalLink,
  Loader2,
  ChevronLeft,
  ChevronRight,
  ChevronDown,
  ChevronRight as ChevronRightIcon,
  FileText,
  Clock,
  User,
  List,
  Folder,
  Eye,
  DownloadCloud,
  Send,
  Terminal,
} from "lucide-react";

const LazyLogViewer = dynamic(
  () => import("@melloware/react-logviewer").then((mod) => mod.LazyLog),
  {
    ssr: false,
    loading: () => (
      <div className="flex h-80 items-center justify-center rounded-md border bg-background text-sm text-muted-foreground">
        Loading log viewer...
      </div>
    ),
  }
);

export function DownloadProgressBar({ id }: { id: string }) {
  const [progress, setProgress] = useState<DownloadProgress | null>(null);

  useEffect(() => {
    let cancelled = false;

    const poll = async () => {
      const result = await api.getDownloadProgress(id);
      if (!cancelled) setProgress(result);
    };

    poll();
    const interval = setInterval(poll, 3000);
    return () => {
      cancelled = true;
      clearInterval(interval);
    };
  }, [id]);

  if (!progress || (!progress.percent && !progress.downloaded && !progress.files && !progress.message)) {
    return <p className="text-xs text-muted-foreground">Waiting for progress...</p>;
  }

  const parts: string[] = [];
  if (progress.percent) parts.push(`${progress.percent}%`);
  if (progress.downloaded) parts.push(progress.downloaded);
  else if (progress.files) parts.push(`${progress.files} files`);
  if (progress.speed) parts.push(progress.speed);
  if (progress.eta) parts.push(`ETA ${progress.eta}`);
  if (progress.elapsed) parts.push(`elapsed ${progress.elapsed}`);
  if (progress.message) parts.push(progress.message);

  return (
    <p className="font-mono text-xs text-muted-foreground">{parts.join(" · ")}</p>
  );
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
          {files.length} file{files.length !== 1 ? "s" : ""} · {formatBytes(files.reduce((sum, file) => sum + file.size, 0))}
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
          <div key={file.id} className="flex items-center justify-between gap-3 rounded-md border bg-background px-3 py-2 text-sm">
            <div className="flex min-w-0 items-center gap-2">
              <FileText className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <div className="min-w-0">
                <p className="truncate font-mono text-xs" title={file.name}>{file.name}</p>
                <p className="text-xs text-muted-foreground">{formatBytes(file.size)} · {file.content_type}</p>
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

export function DownloadLogPanel({ download }: { download: Download }) {
  const [refresh, setRefresh] = useState(0);

  useEffect(() => {
    if (download.status !== "processing") return;

    const interval = setInterval(() => {
      setRefresh((value) => value + 1);
    }, 4000);

    return () => clearInterval(interval);
  }, [download.status]);

  const baseUrl = api.downloadLogURL(download.id);
  const separator = baseUrl.includes("?") ? "&" : "?";
  const logUrl = `${baseUrl}${separator}refresh=${refresh}`;

  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 font-medium text-sm">
          <Terminal className="h-4 w-4" />
          <span>Download Log</span>
        </div>
        <Button
          variant="outline"
          size="sm"
          onClick={() => setRefresh((value) => value + 1)}
          title="Reload log"
        >
          <RefreshCw className="h-4 w-4" />
          Reload
        </Button>
      </div>
      <div className="h-80 overflow-hidden rounded-md border bg-background">
        <LazyLogViewer
          key={logUrl}
          url={logUrl}
          height={320}
          caseInsensitive
          enableSearch
          enableSearchNavigation
          enableLineNumbers
          enableLinks
          follow={download.status === "processing"}
          selectableLines
          extraLines={1}
          rowHeight={20}
          style={{
            background: "hsl(var(--background))",
            color: "hsl(var(--foreground))",
            fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace",
            fontSize: 12,
          }}
          containerStyle={{
            background: "hsl(var(--background))",
          }}
        />
      </div>
    </div>
  );
}

interface DownloadsTableProps {
  downloads: Download[];
  loading: boolean;
  onRefresh: () => void;
}

const ITEMS_PER_PAGE = 15;

export function DownloadsTable({ downloads, loading, onRefresh }: DownloadsTableProps) {
  const [page, setPage] = useState(0);
  const [actionLoading, setActionLoading] = useState<string | null>(null);
  const [eagleLoading, setEagleLoading] = useState<Set<string>>(new Set());
  const [captionLoading, setCaptionLoading] = useState<Set<string>>(new Set());
  const [taskActionResults, setTaskActionResults] = useState<Record<string, { message: string; error: boolean }>>({});
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [bulkActionLoading, setBulkActionLoading] = useState(false);
  const [expandedRows, setExpandedRows] = useState<Set<string>>(new Set());
  const { addToast } = useToast();

  const paginatedDownloads = downloads.slice(
    page * ITEMS_PER_PAGE,
    (page + 1) * ITEMS_PER_PAGE
  );
  const totalPages = Math.ceil(downloads.length / ITEMS_PER_PAGE);

  const allPageSelected = useMemo(() => {
    if (paginatedDownloads.length === 0) return false;
    return paginatedDownloads.every((d) => selectedIds.has(d.id));
  }, [paginatedDownloads, selectedIds]);

  const somePageSelected = useMemo(() => {
    return paginatedDownloads.some((d) => selectedIds.has(d.id)) && !allPageSelected;
  }, [paginatedDownloads, selectedIds, allPageSelected]);

  const selectedDownloads = useMemo(() => {
    return downloads.filter((d) => selectedIds.has(d.id));
  }, [downloads, selectedIds]);

  const canBulkCancel = useMemo(() => {
    return selectedDownloads.some((d) => d.status === "queued" || d.status === "processing");
  }, [selectedDownloads]);

  const canBulkDelete = useMemo(() => {
    return selectedDownloads.some((d) => d.status !== "processing");
  }, [selectedDownloads]);

  const handleSelectAll = () => {
    if (allPageSelected) {
      const newSelected = new Set(selectedIds);
      paginatedDownloads.forEach((d) => newSelected.delete(d.id));
      setSelectedIds(newSelected);
    } else {
      const newSelected = new Set(selectedIds);
      paginatedDownloads.forEach((d) => newSelected.add(d.id));
      setSelectedIds(newSelected);
    }
  };

  const handleSelectOne = (id: string) => {
    const newSelected = new Set(selectedIds);
    if (newSelected.has(id)) {
      newSelected.delete(id);
    } else {
      newSelected.add(id);
    }
    setSelectedIds(newSelected);
  };

  const toggleRow = (id: string) => {
    const newExpanded = new Set(expandedRows);
    if (newExpanded.has(id)) {
      newExpanded.delete(id);
    } else {
      newExpanded.add(id);
    }
    setExpandedRows(newExpanded);
  };

  const clearSelection = () => {
    setSelectedIds(new Set());
  };

  const handleBulkCancel = async () => {
    const toCancel = selectedDownloads.filter(
      (d) => d.status === "queued" || d.status === "processing"
    );
    if (toCancel.length === 0) return;

    setBulkActionLoading(true);
    let cancelled = 0;
    let failed = 0;

    for (const download of toCancel) {
      try {
        await api.cancelDownload(download.id);
        cancelled++;
      } catch {
        failed++;
      }
    }

    setBulkActionLoading(false);
    clearSelection();
    addToast({
      type: failed > 0 ? "error" : "success",
      title: "Bulk Cancel Complete",
      description: `Cancelled ${cancelled} downloads${failed > 0 ? `, ${failed} failed` : ""}`,
    });
    onRefresh();
  };

  const handleBulkDelete = async () => {
    const toDelete = selectedDownloads.filter((d) => d.status !== "processing");
    if (toDelete.length === 0) return;

    setBulkActionLoading(true);
    let deleted = 0;
    let failed = 0;

    for (const download of toDelete) {
      try {
        await api.deleteDownload(download.id);
        deleted++;
      } catch {
        failed++;
      }
    }

    setBulkActionLoading(false);
    clearSelection();
    addToast({
      type: failed > 0 ? "error" : "success",
      title: "Bulk Delete Complete",
      description: `Deleted ${deleted} downloads${failed > 0 ? `, ${failed} failed` : ""}`,
    });
    onRefresh();
  };

  const handleRetry = async (id: string) => {
    setActionLoading(id);
    try {
      await api.retryDownload(id);
      addToast({ type: "success", title: "Retry queued", description: "Download will be retried." });
      onRefresh();
    } catch (err) {
      addToast({ type: "error", title: "Error", description: err instanceof Error ? err.message : "Failed to retry" });
    } finally {
      setActionLoading(null);
    }
  };

  const handleLinkEagle = async (id: string) => {
    setEagleLoading((previous) => new Set(previous).add(id));
    try {
      const result = await api.linkEagleItems(id);
      const message = `${result.eagle.items.length} Eagle items linked in ${result.eagle.library.name}.`;
      setTaskActionResults((previous) => ({ ...previous, [id]: { message, error: false } }));
      addToast({ type: "success", title: "Eagle link verified", description: message });
    } catch (err) {
      const message = err instanceof Error ? err.message : "Could not verify the Eagle link.";
      setTaskActionResults((previous) => ({ ...previous, [id]: { message, error: true } }));
      addToast({ type: "error", title: "Eagle link unavailable", description: message });
    } finally {
      setEagleLoading((previous) => { const next = new Set(previous); next.delete(id); return next; });
      onRefresh();
    }
  };

  const handleRefreshCaption = async (id: string) => {
    setCaptionLoading((previous) => new Set(previous).add(id));
    setTaskActionResults((previous) => {
      const next = { ...previous };
      delete next[id];
      return next;
    });
    try {
      const result = await api.refreshCaption(id);
      setTaskActionResults((previous) => ({ ...previous, [id]: { message: result.message, error: false } }));
      addToast({ type: result.skipped ? "info" : "success", title: "Caption refreshed", description: result.message });
      onRefresh();
    } catch (err) {
      const message = err instanceof Error ? err.message : "Could not refresh the caption.";
      setTaskActionResults((previous) => ({ ...previous, [id]: { message, error: true } }));
      addToast({ type: "error", title: "Caption refresh incomplete", description: message });
      onRefresh();
    } finally {
      setCaptionLoading((previous) => {
        const next = new Set(previous);
        next.delete(id);
        return next;
      });
    }
  };

  const handleCancel = async (id: string) => {
    setActionLoading(id);
    try {
      await api.cancelDownload(id);
      addToast({ type: "success", title: "Cancelled", description: "Download has been cancelled." });
      onRefresh();
    } catch (err) {
      addToast({ type: "error", title: "Error", description: err instanceof Error ? err.message : "Failed to cancel" });
    } finally {
      setActionLoading(null);
    }
  };

  const handleDelete = async (id: string) => {
    setActionLoading(id);
    try {
      await api.deleteDownload(id);
      addToast({ type: "success", title: "Deleted", description: "Download record has been deleted." });
      onRefresh();
    } catch (err) {
      addToast({ type: "error", title: "Error", description: err instanceof Error ? err.message : "Failed to delete" });
    } finally {
      setActionLoading(null);
    }
  };

  if (loading) {
    return (
      <div className="space-y-2">
        {Array.from({ length: 5 }).map((_, i) => (
          <Skeleton key={i} className="h-16 w-full" />
        ))}
      </div>
    );
  }

  if (downloads.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center py-12 text-muted-foreground">
        <p>No downloads found</p>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      {/* Bulk Action Bar */}
      {selectedIds.size > 0 && (
        <div className="flex items-center gap-4 p-3 bg-muted rounded-lg">
          <span className="text-sm font-medium">
            {selectedIds.size} item{selectedIds.size !== 1 ? "s" : ""} selected
          </span>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={handleBulkCancel}
              disabled={!canBulkCancel || bulkActionLoading}
            >
              {bulkActionLoading ? (
                <Loader2 className="h-4 w-4 mr-2 animate-spin" />
              ) : (
                <XCircle className="h-4 w-4 mr-2" />
              )}
              Cancel Selected
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={handleBulkDelete}
              disabled={!canBulkDelete || bulkActionLoading}
              className="text-destructive hover:text-destructive"
            >
              {bulkActionLoading ? (
                <Loader2 className="h-4 w-4 mr-2 animate-spin" />
              ) : (
                <Trash2 className="h-4 w-4 mr-2" />
              )}
              Delete Selected
            </Button>
          </div>
          <Button
            variant="ghost"
            size="sm"
            onClick={clearSelection}
            disabled={bulkActionLoading}
          >
            Clear Selection
          </Button>
        </div>
      )}

      <div className="rounded-md border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-[40px]">
                <Checkbox
                  checked={allPageSelected}
                  indeterminate={somePageSelected}
                  onChange={handleSelectAll}
                  aria-label="Select all on page"
                />
              </TableHead>
              <TableHead className="w-[80px]">ID</TableHead>
              <TableHead>Info</TableHead>
              <TableHead className="w-[100px]">Platform</TableHead>
              <TableHead className="w-[100px]">Status</TableHead>
              <TableHead className="w-[100px]">Duration</TableHead>
              <TableHead className="w-[100px]">Files</TableHead>
              <TableHead className="w-[210px]">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {paginatedDownloads.map((download) => {
              const metadata = parseMetadata(download.metadata);
              const duration = calculateDuration(download.started_at, download.completed_at);
              const files = metadata?.files || (download.file_path ? [download.file_path] : []);
              const isExpanded = expandedRows.has(download.id);
              const refreshingCaption = captionLoading.has(download.id);
              const isLoading = actionLoading === download.id || refreshingCaption || eagleLoading.has(download.id);

              return (
                <Fragment key={download.id}>
                  <TableRow
                    className={`${selectedIds.has(download.id) ? "bg-muted/50" : ""} ${isLoading ? "opacity-50" : ""}`}
                  >
                    <TableCell onClick={(e) => e.stopPropagation()}>
                      <Checkbox
                        checked={selectedIds.has(download.id)}
                        onChange={() => handleSelectOne(download.id)}
                        aria-label={`Select download ${download.id}`}
                      />
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {download.id.substring(0, 8)}
                    </TableCell>
                    <TableCell>
                      <div className="space-y-1">
                        {/* Title from metadata */}
                        {metadata?.title && (
                          <p className="font-medium text-sm truncate max-w-[250px]" title={metadata.title}>
                            {truncateText(metadata.title, 35)}
                          </p>
                        )}
                        {/* URL */}
                        <div className="flex items-center gap-2">
                          <span className="truncate max-w-[200px] text-muted-foreground" title={download.url}>
                            {truncateUrl(download.url, 30)}
                          </span>
                          <a
                            href={download.url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="text-muted-foreground hover:text-foreground"
                          >
                            <ExternalLink className="h-3 w-3" />
                          </a>
                        </div>
                        {/* Uploader from metadata */}
                        {metadata?.uploader && (
                          <div className="flex items-center gap-1 text-xs text-muted-foreground">
                            <User className="h-3 w-3" />
                            <span>{truncateText(metadata.uploader, 25)}</span>
                          </div>
                        )}
                        {/* Description preview */}
                        {metadata?.description && (
                          <p className="text-xs text-muted-foreground truncate max-w-[250px]" title={metadata.description}>
                            {truncateText(metadata.description, 50)}
                          </p>
                        )}
                        {taskActionResults[download.id] && (
                          <p role="status" className={`text-xs max-w-[300px] ${taskActionResults[download.id].error ? "text-destructive" : "text-muted-foreground"}`}>
                            {taskActionResults[download.id].message}
                          </p>
                        )}
                        {download.status === "completed" && (
                          <div className="text-xs text-muted-foreground">
                            {download.eagle ? (
                              <>
                                <span>Eagle: {eagleImportLabel(download.eagle.import_status)} · {download.eagle.items.length} items</span>
                                <span className="block">Caption: {eagleCaptionLabel(download.eagle.caption_status)}</span>
                              </>
                            ) : <span>Eagle: Not checked</span>}
                          </div>
                        )}
                        {/* Error message */}
                        {download.error_message && (
                          <p className="text-xs text-destructive truncate max-w-[250px]" title={download.error_message}>
                            Error: {truncateText(download.error_message, 40)}
                          </p>
                        )}
                        {/* Timestamp info */}
                        <div className="flex items-center gap-3 text-xs text-muted-foreground">
                          <span>{formatDate(download.created_at)}</span>
                          {download.completed_at && (
                            <span className="flex items-center gap-1">
                              <Clock className="h-3 w-3" />
                              Completed {formatDate(download.completed_at)}
                            </span>
                          )}
                        </div>
                      </div>
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline">{PLATFORM_LABELS[download.platform]}</Badge>
                    </TableCell>
                    <TableCell>
                      <Badge className={`${STATUS_COLORS[download.status]} flex items-center gap-1 w-fit`}>
                        {download.status === "processing" && (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        )}
                        {STATUS_LABELS[download.status]}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      {duration !== null ? (
                        <span className="text-sm font-medium">{formatDuration(duration)}</span>
                      ) : download.status === "processing" ? (
                        <span className="text-sm text-muted-foreground">-</span>
                      ) : (
                        <span className="text-sm text-muted-foreground">-</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center gap-1">
                        <List className="h-4 w-4 text-muted-foreground" />
                        <span className="text-sm">{files.length}</span>
                      </div>
                    </TableCell>
                    <TableCell onClick={(e) => e.stopPropagation()}>
                      {isLoading ? (
                        <span role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
                          <Loader2 className="h-4 w-4 animate-spin" />
                          {refreshingCaption ? "Refreshing caption…" : eagleLoading.has(download.id) ? "Checking Eagle…" : "Working…"}
                        </span>
                      ) : (
                        <div className="flex items-center gap-1">
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-8 w-8"
                            onClick={() => toggleRow(download.id)}
                            title="View details"
                          >
                            {isExpanded ? (
                              <ChevronDown className="h-4 w-4" />
                            ) : (
                              <ChevronRightIcon className="h-4 w-4" />
                            )}
                          </Button>
                          {download.platform === "telegram" && download.status === "completed" && (
                            <Button variant="outline" size="sm" className="h-8 whitespace-nowrap"
                              title="Fetch the Telegram caption and update existing Eagle items"
                              onClick={() => handleRefreshCaption(download.id)}>
                              <FileText className="h-3 w-3 mr-1" />
                              Refresh caption
                            </Button>
                          )}
                          {(download.status === "failed" || download.status === "cancelled") && (
                            <Button variant="ghost" size="icon" className="h-8 w-8" title="Restart" onClick={() => handleRetry(download.id)}>
                              <RefreshCw className="h-4 w-4" />
                            </Button>
                          )}
                          {(download.status === "queued" || download.status === "processing") && (
                            <Button variant="ghost" size="icon" className="h-8 w-8" title="Cancel" onClick={() => handleCancel(download.id)}>
                              <XCircle className="h-4 w-4" />
                            </Button>
                          )}
                          <Button variant="ghost" size="icon" className="h-8 w-8 text-destructive" title="Delete" onClick={() => handleDelete(download.id)}>
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        </div>
                      )}
                    </TableCell>
                  </TableRow>
                  {/* Expanded details row — always available */}
                  {isExpanded && (
                    <TableRow key={`${download.id}-details`} className="bg-muted/30">
                      <TableCell colSpan={8} className="p-4">
                        <div className="space-y-3">
                          {download.status === "completed" && (
                            <section className="rounded-md border p-3 space-y-2">
                              <div className="flex items-center justify-between gap-3">
                                <div>
                                  <p className="text-sm font-medium">Eagle</p>
                                  <p className="text-xs text-muted-foreground">
                                    {download.eagle?.library.path ? `Library: ${download.eagle.library.name}` : "Link existing Eagle items to this task."}
                                  </p>
                                </div>
                                <Button variant="outline" size="sm" disabled={isLoading} onClick={() => handleLinkEagle(download.id)}>
                                  {eagleLoading.has(download.id) ? "Checking…" : download.eagle?.items.length ? "Check Eagle link" : "Link Eagle items"}
                                </Button>
                              </div>
                              {download.eagle && (
                                <>
                                  {download.eagle.library.path && <p className="text-xs text-muted-foreground break-all">{download.eagle.library.path}</p>}
                                  <p className="text-xs text-muted-foreground">Last checked: {formatDate(download.eagle.checked_at)}</p>
                                  {(download.eagle.import_error || download.eagle.caption_error) && (
                                    <p className="text-sm text-destructive">{download.eagle.caption_error || download.eagle.import_error}</p>
                                  )}
                                  <ul className="space-y-1">
                                    {download.eagle.items.map((item, index) => (
                                      <li key={`${item.item_id}-${index}`} className="text-xs flex flex-wrap gap-x-3 gap-y-1">
                                        <span>{item.file_path ? getFileName(item.file_path) : "Linked Eagle item"}</span>
                                        <span className="font-mono text-muted-foreground">{item.item_id}</span>
                                        <span>{eagleImportLabel(item.import_status)} · Caption: {eagleCaptionLabel(item.caption_status)}</span>
                                      </li>
                                    ))}
                                  </ul>
                                </>
                              )}
                            </section>
                          )}
                          {/* Files */}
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

                          {/* Live progress for active downloads */}
                          {download.status === "processing" && (
                            <div>
                              <p className="text-xs font-medium text-muted-foreground mb-1">Progress:</p>
                              <DownloadProgressBar id={download.id} />
                            </div>
                          )}

                          {/* Download log */}
                          <DownloadLogPanel download={download} />

                          {/* Full error message */}
                          {download.error_message && (
                            <div className="rounded-md bg-destructive/10 border border-destructive/20 px-3 py-2">
                              <p className="text-xs font-medium text-destructive mb-1">Error:</p>
                              <p className="text-sm text-destructive/90 whitespace-pre-wrap break-all">
                                {download.error_message}
                              </p>
                            </div>
                          )}

                          {/* Full description */}
                          {metadata?.description && (
                            <div className="pt-2 border-t">
                              <p className="text-xs font-medium text-muted-foreground mb-1">Description:</p>
                              <p className="text-sm whitespace-pre-wrap">{metadata.description}</p>
                            </div>
                          )}

                          {/* Tags */}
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

                          {/* Empty state */}
                          {files.length === 0 && !download.error_message && !metadata?.description && !metadata?.tags?.length && (
                            <p className="text-sm text-muted-foreground">No details available yet.</p>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  )}
                </Fragment>
              );
            })}
          </TableBody>
        </Table>
      </div>

      {totalPages > 1 && (
        <div className="flex items-center justify-between">
          <p className="text-sm text-muted-foreground">
            Showing {page * ITEMS_PER_PAGE + 1} to{" "}
            {Math.min((page + 1) * ITEMS_PER_PAGE, downloads.length)} of{" "}
            {downloads.length} downloads
          </p>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => setPage((p) => Math.max(0, p - 1))}
              disabled={page === 0}
            >
              <ChevronLeft className="h-4 w-4" />
              Previous
            </Button>
            <span className="text-sm">
              Page {page + 1} of {totalPages}
            </span>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setPage((p) => Math.min(totalPages - 1, p + 1))}
              disabled={page >= totalPages - 1}
            >
              Next
              <ChevronRight className="h-4 w-4" />
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

function eagleImportLabel(status: string): string {
  return ({ importing: "Importing", imported: "Imported", linked: "Linked", partial: "Partly imported", failed: "Import needs attention", pending: "Awaiting verification" } as Record<string, string>)[status] || "Not checked";
}

function eagleCaptionLabel(status: string): string {
  return ({ synced: "Synced", missing: "Missing", partial: "Partly synced", failed: "Sync failed", skipped: "Existing notes kept", needs_attention: "Needs attention", unknown: "Not checked" } as Record<string, string>)[status] || "Not checked";
}
