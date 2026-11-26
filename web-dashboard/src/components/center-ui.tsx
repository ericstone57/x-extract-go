"use client";
import * as Tooltip from "@radix-ui/react-tooltip";
import {
  RiTwitterXLine,
  RiTelegram2Fill,
  RiInstagramLine,
  RiThreadsLine,
  RiGlobalLine,
  RiCheckLine,
  RiTimeLine,
  RiLoader4Line,
  RiCloseCircleLine,
  RiStopCircleLine,
  RiAlertLine,
  RiExternalLinkLine,
} from "@remixicon/react";
import type { Platform, DownloadStatus } from "@/lib/types";
import { PLATFORM_LABELS, STATUS_LABELS } from "@/lib/types";
export function Hint({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <Tooltip.Root>
      <Tooltip.Trigger asChild>{children}</Tooltip.Trigger>
      <Tooltip.Portal>
        <Tooltip.Content className="center-tooltip" sideOffset={6}>
          {label}
          <Tooltip.Arrow />
        </Tooltip.Content>
      </Tooltip.Portal>
    </Tooltip.Root>
  );
}
export function SourceIcon({ platform }: { platform: Platform }) {
  const Icon =
    {
      x: RiTwitterXLine,
      telegram: RiTelegram2Fill,
      instagram: RiInstagramLine,
      threads: RiThreadsLine,
      gallery: RiGlobalLine,
    }[platform] || RiGlobalLine;
  return (
    <Hint label={PLATFORM_LABELS[platform] || platform}>
      <span
        tabIndex={0}
        className="source-icon"
        aria-label={PLATFORM_LABELS[platform] || platform}
      >
        <Icon size={17} />
      </span>
    </Hint>
  );
}
export function StatusIcon({
  status,
  attention = false,
}: {
  status: DownloadStatus;
  attention?: boolean;
}) {
  const Icon = attention
    ? RiAlertLine
    : {
        queued: RiTimeLine,
        processing: RiLoader4Line,
        completed: RiCheckLine,
        failed: RiCloseCircleLine,
        cancelled: RiStopCircleLine,
      }[status];
  const label = attention
    ? `${STATUS_LABELS[status]} · Needs attention`
    : STATUS_LABELS[status];
  return (
    <Hint label={label}>
      <span
        tabIndex={0}
        aria-label={label}
        className={`status-icon ${attention ? "attention" : status}`}
      >
        <Icon
          size={18}
          className={status === "processing" ? "animate-spin" : ""}
        />
      </span>
    </Hint>
  );
}
export function OriginalLink({ url }: { url: string }) {
  if (!/^https?:\/\//i.test(url)) return null;
  return (
    <Hint label="Open original post">
      <a
        href={url}
        target="_blank"
        rel="noopener noreferrer"
        className="icon-button original-link"
        aria-label="Open original post"
        onClick={(e) => e.stopPropagation()}
      >
        <RiExternalLinkLine size={16} />
      </a>
    </Hint>
  );
}
export function fileSize(n: number | null | undefined) {
  if (n == null) return "Size unknown";
  if (n < 1024) return `${n} B`;
  const unit = Math.min(3, Math.floor(Math.log(n) / Math.log(1024)));
  return `${(n / 1024 ** unit).toFixed(1)} ${["B", "KB", "MB", "GB"][unit]}`;
}
export function dateLabel(value?: string) {
  return value ? new Date(value).toLocaleString() : "Not recorded";
}
