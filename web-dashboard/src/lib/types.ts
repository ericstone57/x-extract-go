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
  eagle?: EagleTaskState;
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

export interface CaptionRefreshResult extends ApiMessage {
  updated: number;
  unchanged: number;
  skipped: number;
}

export interface EagleTaskItem {
  item_id: string;
  file_path?: string;
  import_status: string;
  caption_status: string;
  imported_at?: string;
  caption_synced_at?: string;
}

export interface EagleTaskState {
  library: { name: string; path: string };
  import_status: string;
  caption_status: string;
  items: EagleTaskItem[];
  checked_at: string;
  import_error?: string;
  caption_error?: string;
}

export interface CatalogTask {
 id: string; url: string; platform: Platform; title: string; status: DownloadStatus;
 file_count: number; destination: string; caption_status: string; import_status: string;
 needs_attention: boolean; archived: boolean; created_at: string; updated_at: string;
}
export interface FileDestination {
 id: string; file_id: string; kind: string; name: string; location: string;
 external_id?: string; status: string; imported_at?: string; checked_at?: string;
}
export interface FileRecord {
 id: string; task_id: string; name: string; original_path: string; size: number | null;
 content_type: string; source_url: string; platform: Platform; recorded_at: string;
 evidence: string; destinations: FileDestination[] | null;
}
export interface CatalogPage<T> { items: T[]; next_cursor?: string; total: number }
