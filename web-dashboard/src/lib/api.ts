import type {
  Download,
  CaptionRefreshResult,
  EagleTaskState,
  DownloadProgress,
  DownloadFile,
  DownloadFilesResponse,
  DownloadStats,
  CreateDownloadRequest,
  DownloadFilters,
  ApiError,
  ApiMessage,
  SendFilesRequest,
} from "./types";

const API_BASE = "/api/v1";
const REMOTE_TOKEN_KEY = "x-extract-remote-token";
const REMOTE_TOKEN_COOKIE = "x_extract_remote_token";

class ApiClient {
  getRemoteToken(): string {
    if (typeof window === "undefined") return "";
    try {
      return localStorage.getItem(REMOTE_TOKEN_KEY) || "";
    } catch {
      return "";
    }
  }

  setRemoteToken(token: string): void {
    if (typeof window === "undefined") return;
    const trimmed = token.trim();
    try {
      if (trimmed) {
        localStorage.setItem(REMOTE_TOKEN_KEY, trimmed);
        document.cookie = `${REMOTE_TOKEN_COOKIE}=${encodeURIComponent(trimmed)}; path=/; max-age=31536000; SameSite=Lax`;
      } else {
        localStorage.removeItem(REMOTE_TOKEN_KEY);
        document.cookie = `${REMOTE_TOKEN_COOKIE}=; path=/; max-age=0; SameSite=Lax`;
      }
    } catch {}
  }

  withAuthParam(url: string): string {
    const token = this.getRemoteToken();
    if (!token) return url;
    const separator = url.includes("?") ? "&" : "?";
    return `${url}${separator}token=${encodeURIComponent(token)}`;
  }

  private authHeaders(): Record<string, string> {
    const token = this.getRemoteToken();
    return token ? { Authorization: `Bearer ${token}` } : {};
  }

  async request<T>(
    endpoint: string,
    options: RequestInit = {}
  ): Promise<T> {
    const url = `${API_BASE}${endpoint}`;
    const response = await fetch(url, {
      ...options,
      headers: {
        "Content-Type": "application/json",
        ...this.authHeaders(),
        ...options.headers,
      },
    });

    if (!response.ok) {
      const error: ApiError = await response.json().catch(() => ({
        error: `HTTP error ${response.status}`,
      }));
      throw new Error(error.error);
    }

    return response.json();
  }

  // Downloads
  async getDownloads(filters?: DownloadFilters): Promise<Download[]> {
    const params = new URLSearchParams();
    if (filters?.status) params.append("status", filters.status);
    if (filters?.platform) params.append("platform", filters.platform);
    const query = params.toString();
    return this.request<Download[]>(`/downloads${query ? `?${query}` : ""}`);
  }

  async getDownload(id: string): Promise<Download> {
    return this.request<Download>(`/downloads/${id}`);
  }

  async createDownload(data: CreateDownloadRequest): Promise<Download> {
    return this.request<Download>("/downloads", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async retryDownload(id: string): Promise<ApiMessage> {
    return this.request<ApiMessage>(`/downloads/${id}/retry`, {
      method: "POST",
    });
  }

  async linkEagleItems(id: string): Promise<ApiMessage & { eagle: EagleTaskState }> {
    return this.request(`/downloads/${encodeURIComponent(id)}/eagle-link`, { method: "POST" });
  }

  async refreshCaption(id: string): Promise<CaptionRefreshResult> {
    return this.request<CaptionRefreshResult>(`/downloads/${encodeURIComponent(id)}/refresh-caption`, {
      method: "POST",
    });
  }

  async cancelDownload(id: string): Promise<ApiMessage> {
    return this.request<ApiMessage>(`/downloads/${id}/cancel`, {
      method: "POST",
    });
  }

  async deleteDownload(id: string): Promise<ApiMessage> {
    return this.request<ApiMessage>(`/downloads/${id}`, {
      method: "DELETE",
    });
  }

  async getDownloadProgress(id: string): Promise<DownloadProgress | null> {
    try {
      const data = await this.request<DownloadProgress & { id: string }>(
        `/downloads/${id}/progress`
      );
      return data;
    } catch {
      return null;
    }
  }

  eventsURL(): string {
    // EventSource cannot send headers, so the remote token goes in the query.
    return this.withAuthParam(`${API_BASE}/events`);
  }

  downloadLogURL(id: string): string {
    return this.withAuthParam(`${API_BASE}/downloads/${encodeURIComponent(id)}/logs`);
  }

  async getDownloadFiles(id: string): Promise<DownloadFile[]> {
    const data = await this.request<DownloadFilesResponse>(`/downloads/${id}/files`);
    return data.files;
  }

  async sendDownloadFiles(id: string, data: SendFilesRequest = {}): Promise<ApiMessage> {
    return this.request<ApiMessage>(`/downloads/${id}/send`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  fileURL(url: string): string {
    return this.withAuthParam(url);
  }

  // Stats
  async getStats(): Promise<DownloadStats> {
    return this.request<DownloadStats>("/downloads/stats");
  }

  // Health check - check if the backend server is responding
  async checkHealth(): Promise<boolean> {
    try {
      const controller = new AbortController();
      const timeoutId = setTimeout(() => controller.abort(), 2000); // 2 second timeout

      // Use relative path so it works regardless of server port
      // The static dashboard is served by the Go server, so same origin
      const response = await fetch("/ready", {
        method: "GET",
        signal: controller.signal,
        cache: "no-store",
        headers: this.authHeaders(),
      });

      clearTimeout(timeoutId);
      return response.ok;
    } catch (error) {
      // Network error, timeout, or abort means server is offline
      if (error instanceof Error && error.name !== "AbortError") {
        console.debug("Server health check failed:", error.message);
      }
      return false;
    }
  }
}

export const api = new ApiClient();
