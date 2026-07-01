"use client";

import { useState } from "react";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { useToast } from "@/components/ui/toast";
import { detectXURLType, detectInstagramURLType, detectThreadsURLType } from "@/lib/utils";
import type { Platform, DownloadMode } from "@/lib/types";
import { Loader2, ChevronDown, ChevronUp } from "lucide-react";

interface AddDownloadDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSuccess: () => void;
}

// ─── URL analysis ────────────────────────────────────────────────────────────

type URLInfo =
  | { kind: "x-single" }
  | { kind: "x-timeline" }
  | { kind: "telegram" }
  | { kind: "instagram-post" }
  | { kind: "instagram-account" }
  | { kind: "threads-post" }
  | { kind: "threads-account" }
  | { kind: "gallery" }
  | { kind: "unknown" };

function analyzeURL(url: string): URLInfo {
  if (!url.startsWith("http://") && !url.startsWith("https://"))
    return { kind: "unknown" };
  if (url.includes("t.me")) return { kind: "telegram" };
  const xType = detectXURLType(url);
  if (xType === "single") return { kind: "x-single" };
  if (xType === "timeline") return { kind: "x-timeline" };
  const igType = detectInstagramURLType(url);
  if (igType === "post") return { kind: "instagram-post" };
  if (igType === "account") return { kind: "instagram-account" };
  const threadsType = detectThreadsURLType(url);
  if (threadsType === "post") return { kind: "threads-post" };
  if (threadsType === "account") return { kind: "threads-account" };
  return { kind: "gallery" };
}

// ─── URL info badge ───────────────────────────────────────────────────────────

function URLInfoBadge({ info }: { info: URLInfo }) {
  if (info.kind === "unknown") return null;

  const configs = {
    "x-single": {
      emoji: "🐦",
      label: "Single tweet",
      tool: "yt-dlp",
      color: "bg-sky-50 border-sky-200 text-sky-800 dark:bg-sky-950 dark:border-sky-800 dark:text-sky-300",
    },
    "x-timeline": {
      emoji: "📋",
      label: "Account timeline",
      tool: "gallery-dl",
      color: "bg-violet-50 border-violet-200 text-violet-800 dark:bg-violet-950 dark:border-violet-800 dark:text-violet-300",
    },
    telegram: {
      emoji: "✈️",
      label: "Telegram",
      tool: "tdl",
      color: "bg-blue-50 border-blue-200 text-blue-800 dark:bg-blue-950 dark:border-blue-800 dark:text-blue-300",
    },
    "instagram-post": {
      emoji: "📸",
      label: "Instagram post",
      tool: "gallery-dl",
      color: "bg-pink-50 border-pink-200 text-pink-800 dark:bg-pink-950 dark:border-pink-800 dark:text-pink-300",
    },
    "instagram-account": {
      emoji: "👤",
      label: "Instagram account",
      tool: "gallery-dl",
      color: "bg-fuchsia-50 border-fuchsia-200 text-fuchsia-800 dark:bg-fuchsia-950 dark:border-fuchsia-800 dark:text-fuchsia-300",
    },
    "threads-post": {
      emoji: "#",
      label: "Threads post",
      tool: "native",
      color: "bg-zinc-50 border-zinc-200 text-zinc-800 dark:bg-zinc-950 dark:border-zinc-800 dark:text-zinc-300",
    },
    "threads-account": {
      emoji: "@",
      label: "Threads account",
      tool: "post URLs only",
      color: "bg-neutral-50 border-neutral-200 text-neutral-800 dark:bg-neutral-950 dark:border-neutral-800 dark:text-neutral-300",
    },
    gallery: {
      emoji: "🖼️",
      label: "Gallery (100+ sites)",
      tool: "gallery-dl",
      color: "bg-emerald-50 border-emerald-200 text-emerald-800 dark:bg-emerald-950 dark:border-emerald-800 dark:text-emerald-300",
    },
  } as const;

  const c = configs[info.kind as keyof typeof configs];
  return (
    <div className={`flex items-center gap-2 rounded-md border px-3 py-2 text-sm font-medium ${c.color}`}>
      <span>{c.emoji}</span>
      <span>{c.label}</span>
      <span className="mx-1 opacity-40">→</span>
      <span className="font-mono text-xs opacity-70">{c.tool}</span>
    </div>
  );
}

// ─── Timeline filters panel ───────────────────────────────────────────────────

interface TimelineFiltersProps {
  skipReplies: boolean;
  skipRetweets: boolean;
  dateFrom: string;
  onSkipRepliesChange: (v: boolean) => void;
  onSkipRetweetsChange: (v: boolean) => void;
  onDateFromChange: (v: string) => void;
}

function TimelineFilters({
  skipReplies, skipRetweets, dateFrom,
  onSkipRepliesChange, onSkipRetweetsChange, onDateFromChange,
}: TimelineFiltersProps) {
  const [open, setOpen] = useState(false);
  const activeCount = [skipReplies, skipRetweets, dateFrom !== ""].filter(Boolean).length;

  return (
    <div className="rounded-md border border-dashed">
      <button
        type="button"
        className="flex w-full items-center justify-between px-3 py-2 text-sm text-muted-foreground hover:text-foreground transition-colors"
        onClick={() => setOpen((o) => !o)}
      >
        <span>
          Timeline filters
          {activeCount > 0 && (
            <span className="ml-2 rounded-full bg-primary text-primary-foreground text-xs px-1.5 py-0.5">
              {activeCount}
            </span>
          )}
        </span>
        {open ? <ChevronUp className="h-4 w-4" /> : <ChevronDown className="h-4 w-4" />}
      </button>

      {open && (
        <div className="border-t px-3 py-3 space-y-3">
          <label className="flex items-center gap-2 text-sm cursor-pointer select-none">
            <input
              type="checkbox"
              checked={skipReplies}
              onChange={(e) => onSkipRepliesChange(e.target.checked)}
              className="rounded border-input"
            />
            Skip replies
          </label>
          <label className="flex items-center gap-2 text-sm cursor-pointer select-none">
            <input
              type="checkbox"
              checked={skipRetweets}
              onChange={(e) => onSkipRetweetsChange(e.target.checked)}
              className="rounded border-input"
            />
            Skip retweets
          </label>
          <div className="space-y-1">
            <label className="text-sm text-muted-foreground">Download from date</label>
            <Input
              type="date"
              value={dateFrom}
              onChange={(e) => onDateFromChange(e.target.value)}
              className="h-8 text-sm"
            />
          </div>
        </div>
      )}
    </div>
  );
}

// ─── Main dialog ──────────────────────────────────────────────────────────────

export function AddDownloadDialog({ open, onOpenChange, onSuccess }: AddDownloadDialogProps) {
  const [url, setUrl] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  // Timeline filters
  const [skipReplies, setSkipReplies] = useState(false);
  const [skipRetweets, setSkipRetweets] = useState(false);
  const [dateFrom, setDateFrom] = useState("");
  // Telegram mode
  const [telegramMode, setTelegramMode] = useState<"group" | "single">("group");
  const { addToast } = useToast();

  const info = analyzeURL(url.trim());
  const isXTimeline = info.kind === "x-timeline";
  const isTimeline = isXTimeline; // alias kept for TimelineFilters visibility
  const isTelegram = info.kind === "telegram";

  const buildFilters = (): string | undefined => {
    if (!isXTimeline) return undefined;
    const parts: string[] = [];
    if (skipReplies) parts.push("replies=false");
    if (skipRetweets) parts.push("retweets=false");
    if (dateFrom) parts.push(`date-min=${dateFrom}`);
    return parts.length > 0 ? parts.join("|") : undefined;
  };

  const resolvePlatform = (): Platform | null => {
    switch (info.kind) {
      case "x-single":          return "x";
      case "x-timeline":        return "gallery";
      case "telegram":          return "telegram";
      case "instagram-post":    return "instagram";
      case "instagram-account": return "instagram";
      case "threads-post":      return "threads";
      case "gallery":           return "gallery";
      default:                  return null;
    }
  };

  const resolveMode = (): DownloadMode | undefined => {
    if (isTelegram) return telegramMode;
    return undefined;
  };

  const reset = () => {
    setUrl("");
    setError("");
    setSkipReplies(false);
    setSkipRetweets(false);
    setDateFrom("");
    setTelegramMode("group");
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");

    const trimmedUrl = url.trim();
    if (!trimmedUrl) { setError("URL is required"); return; }

    const platform = resolvePlatform();
    if (info.kind === "threads-account") { setError("Threads support currently expects a post URL."); return; }
    if (!platform) { setError("Enter a valid http/https URL."); return; }

    setLoading(true);
    try {
      await api.createDownload({ url: trimmedUrl, platform, mode: resolveMode(), filters: buildFilters() });
      addToast({ type: "success", title: "Queued", description: "Download added to queue." });
      reset();
      onOpenChange(false);
      onSuccess();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Failed to add download";
      setError(msg);
    } finally {
      setLoading(false);
    }
  };

  const handleOpenChange = (v: boolean) => {
    if (!loading) { if (!v) reset(); onOpenChange(v); }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle>Add Download</DialogTitle>
          <DialogDescription>
            Paste a tweet, account, Instagram, Threads, Telegram, or any supported URL.
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="space-y-4 py-2">
          {/* URL input */}
          <div className="space-y-2">
            <label htmlFor="url" className="text-sm font-medium">URL</label>
            <Input
              id="url"
              placeholder="https://x.com/…  https://threads.com/…  https://instagram.com/…"
              value={url}
              onChange={(e) => { setUrl(e.target.value); setError(""); }}
              disabled={loading}
              autoFocus
            />
          </div>

          {/* Detection badge */}
          {url.trim() && <URLInfoBadge info={info} />}

          {/* Telegram mode selector */}
          {isTelegram && (
            <div className="space-y-1.5">
              <label className="text-sm font-medium">Download mode</label>
              <div className="grid grid-cols-2 gap-2">
                <button
                  type="button"
                  onClick={() => setTelegramMode("group")}
                  className={`rounded-md border px-3 py-2 text-sm text-left transition-colors ${
                    telegramMode === "group"
                      ? "border-primary bg-primary/10 text-primary font-medium"
                      : "border-input hover:bg-muted"
                  }`}
                >
                  <div className="font-medium">Group</div>
                  <div className="text-xs text-muted-foreground mt-0.5">All files in the album/channel</div>
                </button>
                <button
                  type="button"
                  onClick={() => setTelegramMode("single")}
                  className={`rounded-md border px-3 py-2 text-sm text-left transition-colors ${
                    telegramMode === "single"
                      ? "border-primary bg-primary/10 text-primary font-medium"
                      : "border-input hover:bg-muted"
                  }`}
                >
                  <div className="font-medium">Single</div>
                  <div className="text-xs text-muted-foreground mt-0.5">Only the linked message</div>
                </button>
              </div>
            </div>
          )}

          {/* Timeline filters */}
          {isTimeline && (
            <TimelineFilters
              skipReplies={skipReplies}
              skipRetweets={skipRetweets}
              dateFrom={dateFrom}
              onSkipRepliesChange={setSkipReplies}
              onSkipRetweetsChange={setSkipRetweets}
              onDateFromChange={setDateFrom}
            />
          )}

          {error && <p className="text-sm text-destructive">{error}</p>}

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => handleOpenChange(false)} disabled={loading}>
              Cancel
            </Button>
            <Button type="submit" disabled={loading || info.kind === "unknown" || info.kind === "threads-account"}>
              {loading && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
              Add Download
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
