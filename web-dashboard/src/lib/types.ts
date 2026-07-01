// Structured progress fields returned by GET /api/v1/downloads/:id/progress
export interface DownloadProgress {
  percent?: string;
  downloaded?: string;
  speed?: string;
  eta?: string;
  elapsed?: string;
  files?: number;
  message?: string;
}

// Download status types
export type DownloadStatus = "queued" | "processing" | "completed" | "failed" | "cancelled";

// Platform types
export type Platform = "x" | "telegram" | "instagram" | "threads" | "gallery";

// Download mode types
export type DownloadMode = "default" | "single" | "group";

// Parsed download metadata
export interface DownloadMetadata {
  url: string;
  platform: string;
  mode: string;
  files?: string[];
  title?: string;
  description?: string;
  uploader?: string;
  uploader_id?: string;
  uploader_url?: string;
  webpage_url?: string;
  timestamp?: number;
  upload_date?: string;
  tags?: string[];
  extractor?: string;
  extractor_key?: string;
  note?: string;
}

// Download entity from API
export interface Download {
  id: string;
  url: string;
  platform: Platform;
  status: DownloadStatus;
  mode: DownloadMode;
  priority: number;
  retry_count: number;
  error_message?: string;
  file_path?: string;
  metadata?: string;
  process_log?: string;
  created_at: string;
  updated_at: string;
  started_at?: string;
  completed_at?: string;
}

// File produced by a completed download.
export interface DownloadFile {
  id: string;
  name: string;
  path: string;
  size: number;
  content_type: string;
  previewable: boolean;
  preview_url?: string;
  download_url: string;
  modified_at: string;
}

export interface DownloadFilesResponse {
  download_id: string;
  files: DownloadFile[];
}

export interface SendFilesRequest {
  file_ids?: string[];
}

// Statistics from API
export interface DownloadStats {
  total: number;
  queued: number;
  processing: number;
  completed: number;
  failed: number;
  cancelled: number;
}

// Request to create a download
export interface CreateDownloadRequest {
  url: string;
  platform?: Platform;
  mode?: DownloadMode;
  /** Pipe-delimited gallery-dl -o options, e.g. "replies=false|retweets=false" */
  filters?: string;
}

// Instagram URL type
export type InstagramURLType = "post" | "account";

// Threads URL type
export type ThreadsURLType = "post" | "account";

// X/Twitter URL type
export type XURLType = "single" | "timeline";

// Filter parameters for listing downloads
export interface DownloadFilters {
  status?: DownloadStatus;
  platform?: Platform;
  search?: string;
  page?: number;
  limit?: number;
}

// API error response
export interface ApiError {
  error: string;
}

// API success message response
export interface ApiMessage {
  message: string;
}

// Status colors for UI
export const STATUS_COLORS: Record<DownloadStatus, string> = {
  queued: "bg-yellow-100 text-yellow-800 dark:bg-yellow-900 dark:text-yellow-300",
  processing: "bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-300",
  completed: "bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-300",
  failed: "bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-300",
  cancelled: "bg-gray-100 text-gray-800 dark:bg-gray-700 dark:text-gray-300",
};

// Human-readable status labels
export const STATUS_LABELS: Record<DownloadStatus, string> = {
  queued: "Pending",
  processing: "Downloading",
  completed: "Completed",
  failed: "Failed",
  cancelled: "Cancelled",
};

// Platform icons/labels
export const PLATFORM_LABELS: Record<Platform, string> = {
  x: "X/Twitter",
  telegram: "Telegram",
  instagram: "Instagram",
  threads: "Threads",
  gallery: "Gallery",
};
