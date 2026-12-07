"use client";

import { useState, useEffect } from "react";
import dynamic from "next/dynamic";
import { RefreshCw, Terminal } from "lucide-react";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import type { Download, DownloadProgress } from "@/lib/types";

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
