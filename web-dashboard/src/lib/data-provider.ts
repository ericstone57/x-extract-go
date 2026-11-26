import type { DataProvider, BaseRecord, CustomParams } from "@refinedev/core";
import { api } from "./api";
import type { CatalogPage, CatalogTask } from "./types";

// Refine manages the query cache; paging/filtering remain on the Go server.
export const dataProvider: DataProvider = {
  getApiUrl: () => "/api/v1",
  getList: async <T extends BaseRecord>({
    meta,
  }: {
    meta?: Record<string, unknown>;
  }) => {
    const result = await api.request<CatalogPage<CatalogTask>>(
      `/catalog/tasks?${new URLSearchParams((meta?.query as Record<string, string>) || {})}`,
    );
    return { data: result.items as unknown as T[], total: result.total };
  },
  getOne: async <T extends BaseRecord>({ id }: { id: string | number }) => ({
    data: (await api.getDownload(String(id))) as unknown as T,
  }),
  create: async () => {
    throw new Error("Use the download form to add a task.");
  },
  update: async () => {
    throw new Error("Use the task actions to update a download.");
  },
  deleteOne: async () => {
    throw new Error("Archive tasks to keep file history.");
  },
  custom: async <T extends BaseRecord, TQuery = unknown, TPayload = unknown>({
    url,
    method,
    query,
    payload,
  }: CustomParams<TQuery, TPayload>) => {
    const params = new URLSearchParams();
    Object.entries(query || {}).forEach(([key, value]) => {
      if (value !== undefined && value !== "") params.set(key, String(value));
    });
    const suffix = params.toString();
    const data = await api.request<T>(`${url}${suffix ? `?${suffix}` : ""}`, {
      method: method.toUpperCase(),
      ...(payload ? { body: JSON.stringify(payload) } : {}),
    });
    return { data };
  },
};
