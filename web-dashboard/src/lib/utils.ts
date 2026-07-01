import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";
import type { DownloadMetadata, InstagramURLType, ThreadsURLType } from "./types";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function formatDate(date: string | Date | null | undefined): string {
  if (!date) return "-";
  const d = typeof date === "string" ? new Date(date) : date;
  return d.toLocaleString();
}

export function formatBytes(bytes: number | null | undefined): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const exponent = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const value = bytes / Math.pow(1024, exponent);
  return `${value.toFixed(value >= 10 || exponent === 0 ? 0 : 1)} ${units[exponent]}`;
}

export function truncateUrl(url: string, maxLength: number = 50): string {
  if (url.length <= maxLength) return url;
  return url.substring(0, maxLength) + "...";
}

// Format duration in seconds to human readable string
export function formatDuration(seconds: number | null | undefined): string {
  if (!seconds || seconds <= 0) return "-";

  if (seconds < 60) {
    return `${seconds}s`;
  }

  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    const secs = seconds % 60;
    return secs > 0 ? `${minutes}m ${secs}s` : `${minutes}m`;
  }

  const hours = Math.floor(minutes / 60);
  const remainingMinutes = minutes % 60;
  if (hours < 24) {
    return remainingMinutes > 0 ? `${hours}h ${remainingMinutes}m` : `${hours}h`;
  }

  const days = Math.floor(hours / 24);
  const remainingHours = hours % 24;
  return remainingHours > 0 ? `${days}d ${remainingHours}h` : `${days}d`;
}

// Calculate duration between two dates in seconds
export function calculateDuration(
  startDate: string | Date | null | undefined,
  endDate: string | Date | null | undefined
): number | null {
  if (!startDate || !endDate) return null;
  const start = typeof startDate === "string" ? new Date(startDate) : startDate;
  const end = typeof endDate === "string" ? new Date(endDate) : endDate;
  return Math.floor((end.getTime() - start.getTime()) / 1000);
}

// Parse metadata JSON string
export function parseMetadata(metadataStr: string | null | undefined): DownloadMetadata | null {
  if (!metadataStr) return null;
  try {
    return JSON.parse(metadataStr) as DownloadMetadata;
  } catch {
    return null;
  }
}

// Get just the filename from a full path
export function getFileName(filePath: string): string {
  return filePath.split("/").pop() || filePath;
}

// Truncate text with ellipsis
export function truncateText(text: string, maxLength: number = 40): string {
  if (!text || text.length <= maxLength) return text;
  return text.substring(0, maxLength) + "...";
}

// Detect whether an X/Twitter URL is a single tweet or an account timeline.
// Returns "single" for /status/ URLs, "timeline" for account/profile URLs,
// and null for non-X URLs.
// Mirror of domain.DetectXURLType in Go (internal/domain/download.go) — keep in sync.
export function detectXURLType(url: string): "single" | "timeline" | null {
  if (!url.startsWith("https://x.com/") && !url.startsWith("https://twitter.com/"))
    return null;
  const path = url.split("?")[0];
  return path.includes("/status/") ? "single" : "timeline";
}

// Detect whether an Instagram URL is a single post or an account timeline.
// Returns "post" for /p/, /reel/, /reels/, /tv/ URLs and "account" for profile URLs.
// Returns null for non-Instagram URLs.
// Mirror of domain.DetectInstagramURLType in Go (internal/domain/download.go) — keep in sync.
export function detectInstagramURLType(url: string): InstagramURLType | null {
  if (!url.startsWith("https://www.instagram.com/") && !url.startsWith("https://instagram.com/"))
    return null;
  const path = url.split("?")[0];
  if (["/p/", "/reel/", "/reels/", "/tv/"].some((seg) => path.includes(seg))) return "post";
  return "account";
}

// Detect whether a Threads URL is a single post or an account page.
// Returns "post" for /@user/post/{shortcode} URLs and "account" for profile URLs.
// Returns null for non-Threads URLs.
// Mirror of domain.DetectThreadsURLType in Go (internal/domain/download.go) — keep in sync.
export function detectThreadsURLType(url: string): ThreadsURLType | null {
  if (
    !url.startsWith("https://www.threads.com/") &&
    !url.startsWith("https://threads.com/") &&
    !url.startsWith("https://www.threads.net/") &&
    !url.startsWith("https://threads.net/")
  ) return null;
  const path = url.split("?")[0];
  if (path.includes("/post/")) return "post";
  return "account";
}
