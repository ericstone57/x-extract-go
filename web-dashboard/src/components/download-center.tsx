"use client";

import { useEffect, useRef, useState } from "react";
import { useCustom } from "@refinedev/core";
import {
  RiAddLine,
  RiArchiveLine,
  RiArrowLeftSLine,
  RiArrowRightSLine,
  RiRefreshLine,
  RiSearchLine,
} from "@remixicon/react";
import { useTaskEvents } from "@/hooks/use-task-events";
import { api } from "@/lib/api";
import { useRefresh } from "@/app/client-layout";
import { useToast } from "@/components/ui/toast";
import type { CatalogPage, CatalogTask, FileRecord } from "@/lib/types";
import { CenterSidebar, type CenterSection } from "./center-sidebar";
import {
  CenterCatalogTable,
  type CenterSelection,
} from "./center-catalog-table";
import { CenterSettingsDialog } from "./center-settings-dialog";
import { TaskInspector } from "./task-inspector";

const TASK_VIEWS = [
  ["all", "All tasks"],
  ["active", "Active"],
  ["attention", "Needs attention"],
  ["finished", "Finished"],
  ["archived", "Archived"],
] as const;

export function DownloadCenter() {
  const [section, setSection] = useState<CenterSection>("tasks");
  const [view, setView] = useState("all");
  const [search, setSearch] = useState("");
  const [term, setTerm] = useState("");
  const [platform, setPlatform] = useState("");
  const [cursors, setCursors] = useState<string[]>([""]);
  const [selected, setSelected] = useState<CenterSelection | null>(null);
  const [checked, setChecked] = useState<string[]>([]);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [online, setOnline] = useState<boolean | null>(null);
  const [busy, setBusy] = useState(false);

  const { openAddDownload, registerRefresh } = useRefresh();
  const refetchRef = useRef<() => void>(() => {});
  const streaming = useTaskEvents(() => refetchRef.current());
  const { addToast } = useToast();

  useEffect(() => {
    const timer = setTimeout(() => {
      setTerm(search);
      setCursors([""]);
      setChecked([]);
    }, 250);
    return () => clearTimeout(timer);
  }, [search]);

  const { query } = useCustom<CatalogPage<CatalogTask | FileRecord>>({
    url: `/catalog/${section}`,
    method: "get",
    config: {
      query: {
        view: section === "tasks" ? view : "",
        search: term,
        platform,
        cursor: cursors[cursors.length - 1],
        limit: 50,
      },
    },
    queryOptions: {
      // Server events drive refreshes; poll only while the stream is down.
      refetchInterval: streaming ? false : 15000,
      refetchIntervalInBackground: false,
    },
  });

  const page = query.data?.data;

  useEffect(() => {
    if (section !== "tasks") return;
    setSelected((previous) => {
      if (!previous || previous.file) return previous;
      const row = page?.items.find((item) => item.id === previous.id) as
        | CatalogTask
        | undefined;
      return row && row.title !== previous.title
        ? { ...previous, title: row.title }
        : previous;
    });
  }, [page, section]);

  const refresh = query.refetch;
  refetchRef.current = () => void refresh();

  useEffect(() => {
    registerRefresh(() => {
      void refresh();
    });
  }, [registerRefresh, refresh]);

  useEffect(() => {
    let live = true;
    const check = () =>
      api.checkHealth().then((ok) => {
        if (live) setOnline(ok);
      });
    void check();
    const timer = setInterval(check, 30000);
    return () => {
      live = false;
      clearInterval(timer);
    };
  }, []);

  const reset = () => {
    setCursors([""]);
    setChecked([]);
  };

  async function archive() {
    setBusy(true);
    const results = await Promise.allSettled(
      checked.map((id) =>
        api.request(`/catalog/tasks/${id}/archive`, {
          method: "POST",
          body: JSON.stringify({ archived: view !== "archived" }),
        }),
      ),
    );
    const failed = results.filter((r) => r.status === "rejected").length;
    addToast({
      type: failed ? "error" : "success",
      title: failed
        ? `${failed} task(s) could not be changed`
        : `${checked.length} task(s) ${view === "archived" ? "restored" : "archived"}`,
      description: failed
        ? "Active downloads cannot be archived."
        : "File history is retained.",
    });
    setBusy(false);
    setChecked([]);
    void refresh();
  }

  return (
    <div className={`download-center ${selected ? "has-inspector" : ""}`}>
      <CenterSidebar
        section={section}
        online={online}
        onSelectSection={(next) => {
          setSection(next);
          reset();
          setSelected(null);
        }}
        onOpenSettings={() => setSettingsOpen(true)}
      />

      <main className="center-main">
        <header className="center-heading">
          <div>
            <p className="eyebrow">YOUR PERSONAL DOWNLOAD CENTER</p>
            <h1>{section === "tasks" ? "Tasks" : "File history"}</h1>
            <p className="muted">
              {section === "tasks"
                ? "Everything you collect, in one place."
                : "Your download records, wherever the files go."}
            </p>
          </div>
          <button className="primary-button" onClick={openAddDownload}>
            <RiAddLine size={18} />
            Add download
          </button>
        </header>

        {section === "tasks" && (
          <nav className="view-tabs" aria-label="Task views">
            {TASK_VIEWS.map(([id, label]) => (
              <button
                key={id}
                aria-current={view === id ? "page" : undefined}
                className={view === id ? "active" : ""}
                onClick={() => {
                  setView(id);
                  reset();
                }}
              >
                {label}
              </button>
            ))}
          </nav>
        )}

        <div className="list-toolbar">
          <label className="search-field">
            <RiSearchLine size={17} />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={
                section === "tasks"
                  ? "Search content, link or task ID…"
                  : "Search file name or original link…"
              }
              aria-label="Search history"
            />
            {search && (
              <button aria-label="Clear search" onClick={() => setSearch("")}>
                ×
              </button>
            )}
          </label>
          <select
            aria-label="Filter source"
            value={platform}
            onChange={(e) => {
              setPlatform(e.target.value);
              reset();
            }}
          >
            <option value="">All sources</option>
            <option value="telegram">Telegram</option>
            <option value="x">X</option>
            <option value="instagram">Instagram</option>
            <option value="threads">Threads</option>
            <option value="gallery">Gallery</option>
          </select>
          <button
            className="icon-button"
            aria-label="Refresh list"
            onClick={() => void refresh()}
          >
            <RiRefreshLine
              size={18}
              className={query.isFetching ? "animate-spin" : ""}
            />
          </button>
        </div>

        {checked.length > 0 && (
          <div className="selection-bar">
            <span>{checked.length} selected</span>
            <button disabled={busy} onClick={archive}>
              <RiArchiveLine size={16} />
              {view === "archived" ? "Restore" : "Archive"} selected
            </button>
            <button onClick={() => setChecked([])}>Clear</button>
          </div>
        )}

        <CenterCatalogTable
          section={section}
          page={page}
          isLoading={query.isLoading}
          isError={query.isError}
          errorMessage={query.error?.message}
          hasActiveFilter={Boolean(term || platform)}
          selected={selected}
          checked={checked}
          onCheckedChange={setChecked}
          onSelect={setSelected}
          onRetry={() => void refresh()}
        />

        <footer className="list-footer">
          <span>
            {page?.total.toLocaleString() ?? "—"}{" "}
            {section === "tasks" ? "tasks" : "files"}
            <span className="footer-note"> · 50 per page</span>
          </span>
          <div>
            <button
              className="icon-button"
              disabled={cursors.length === 1 || query.isFetching}
              aria-label="Previous page"
              onClick={() => {
                setCursors(cursors.slice(0, -1));
                setChecked([]);
              }}
            >
              <RiArrowLeftSLine size={20} />
            </button>
            <span>Page {cursors.length}</span>
            <button
              className="icon-button"
              disabled={!page?.next_cursor || query.isFetching}
              aria-label="Next page"
              onClick={() => {
                setCursors([...cursors, page!.next_cursor!]);
                setChecked([]);
              }}
            >
              <RiArrowRightSLine size={20} />
            </button>
          </div>
        </footer>
      </main>

      {selected && (
        <TaskInspector
          key={`${selected.id}-${selected.file?.id || ""}`}
          selection={selected}
          onClose={() => setSelected(null)}
          onChange={() => void refresh()}
          archived={view === "archived"}
        />
      )}

      <CenterSettingsDialog
        open={settingsOpen}
        onOpenChange={setSettingsOpen}
        onSaved={() => void refresh()}
      />
    </div>
  );
}
