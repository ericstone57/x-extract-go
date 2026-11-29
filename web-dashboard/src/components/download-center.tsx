"use client";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { useTaskEvents } from "@/hooks/use-task-events";
import { useCustom } from "@refinedev/core";
import {
  RiDownload2Line,
  RiInbox2Line,
  RiFolderHistoryLine,
  RiSettings3Line,
  RiAddLine,
  RiSearchLine,
  RiRefreshLine,
  RiArrowLeftSLine,
  RiArrowRightSLine,
  RiArchiveLine,
} from "@remixicon/react";
import { api } from "@/lib/api";
import { useRefresh } from "@/app/client-layout";
import { useToast } from "@/components/ui/toast";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { SourceIcon, StatusIcon, OriginalLink, fileSize } from "./center-ui";
import { TaskInspector } from "./task-inspector";
import type { CatalogTask, FileRecord, CatalogPage } from "@/lib/types";
export function DownloadCenter() {
  const [section, setSection] = useState<"tasks" | "files">("tasks"),
    [view, setView] = useState("all"),
    [search, setSearch] = useState(""),
    [term, setTerm] = useState(""),
    [platform, setPlatform] = useState(""),
    [cursors, setCursors] = useState<string[]>([""]),
    [selected, setSelected] = useState<{
      id: string;
      title: string;
      file?: FileRecord;
    } | null>(null),
    [checked, setChecked] = useState<string[]>([]),
    [settings, setSettings] = useState(false),
    [token, setToken] = useState(""),
    [online, setOnline] = useState<boolean | null>(null),
    [busy, setBusy] = useState(false);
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
        CatalogTask | undefined;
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
      <aside className="center-sidebar">
        <Link className="center-brand" href="/" aria-label="X-Extract home">
          <span>
            <RiDownload2Line size={22} />
          </span>
          X-Extract
        </Link>
        <p className="nav-label">WORKSPACE</p>
        <nav aria-label="Main navigation">
          {[
            ["tasks", "Tasks", RiInbox2Line],
            ["files", "File history", RiFolderHistoryLine],
          ].map(([id, label, Icon]) => {
            const NavIcon = Icon as typeof RiInbox2Line;
            return (
              <button
                key={id as string}
                className={section === id ? "active" : ""}
                onClick={() => {
                  setSection(id as "tasks" | "files");
                  reset();
                  setSelected(null);
                }}
              >
                <NavIcon size={19} />
                {label as string}
              </button>
            );
          })}
        </nav>
        <div className="sidebar-footer">
          <span className="server-state">
            <i className={online ? "online" : ""} />
            {online === null
              ? "Connecting"
              : online
                ? "Server online"
                : "Server unavailable"}
          </span>
          <button
            onClick={() => {
              setToken(api.getRemoteToken());
              setSettings(true);
            }}
          >
            <RiSettings3Line size={18} />
            Settings
          </button>
        </div>
      </aside>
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
            {[
              ["all", "All tasks"],
              ["active", "Active"],
              ["attention", "Needs attention"],
              ["finished", "Finished"],
              ["archived", "Archived"],
            ].map(([id, label]) => (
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
        <div className="table-scroll">
          <table className="center-table">
            <colgroup>
              {section === "tasks" && <col style={{ width: 38 }} />}
              <col />
              <col style={{ width: 54 }} />
              {section === "tasks" && <col style={{ width: 54 }} />}
              <col style={{ width: section === "tasks" ? 60 : 105 }} />
              <col style={{ width: 100 }} />
              <col style={{ width: 44 }} />
            </colgroup>
            <thead>
              <tr>
                {section === "tasks" && (
                  <th>
                    <input
                      type="checkbox"
                      aria-label="Select current page"
                      checked={
                        !!page?.items.length &&
                        checked.length === page.items.length
                      }
                      onChange={(e) =>
                        setChecked(
                          e.target.checked
                            ? page?.items.map((t) => t.id) || []
                            : [],
                        )
                      }
                    />
                  </th>
                )}
                <th>{section === "tasks" ? "Content" : "File"}</th>
                <th className="centered">Source</th>
                {section === "tasks" && <th className="centered">Status</th>}
                <th>{section === "tasks" ? "Files" : "Size"}</th>
                <th>Saved to</th>
                <th>
                  <span className="sr-only">Original post</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {page?.items.map((item) =>
                section === "tasks"
                  ? (() => {
                      const t = item as CatalogTask;
                      return (
                        <tr
                          key={t.id}
                          className={selected?.id === t.id ? "selected" : ""}
                        >
                          <td>
                            <input
                              type="checkbox"
                              aria-label={`Select ${t.title}`}
                              checked={checked.includes(t.id)}
                              onChange={(e) =>
                                setChecked(
                                  e.target.checked
                                    ? [...checked, t.id]
                                    : checked.filter((id) => id !== t.id),
                                )
                              }
                            />
                          </td>
                          <td>
                            <button
                              className="row-title"
                              title={t.title}
                              onClick={() =>
                                setSelected({ id: t.id, title: t.title })
                              }
                            >
                              {t.title}
                            </button>
                          </td>
                          <td className="centered">
                            <SourceIcon platform={t.platform} />
                          </td>
                          <td className="centered">
                            <StatusIcon
                              status={t.status}
                              attention={t.needs_attention}
                            />
                          </td>
                          <td className="numeric">{t.file_count || "—"}</td>
                          <td className="destination">
                            {t.destination === "eagle"
                              ? "Eagle"
                              : t.destination === "multiple"
                                ? "Multiple"
                                : t.destination === "recorded"
                                  ? "Recorded"
                                  : "—"}
                          </td>
                          <td>
                            <OriginalLink url={t.url} />
                          </td>
                        </tr>
                      );
                    })()
                  : (() => {
                      const f = item as FileRecord;
                      return (
                        <tr
                          key={f.id}
                          className={
                            selected?.file?.id === f.id ? "selected" : ""
                          }
                        >
                          <td>
                            <button
                              className="row-title"
                              title={f.name}
                              onClick={() =>
                                setSelected({
                                  id: f.task_id,
                                  title: f.name,
                                  file: f,
                                })
                              }
                            >
                              {f.name}
                            </button>
                          </td>
                          <td className="centered">
                            <SourceIcon platform={f.platform} />
                          </td>
                          <td className="muted">{fileSize(f.size)}</td>
                          <td className="destination">
                            {f.destinations?.length
                              ? f.destinations.some((d) => d.kind === "eagle")
                                ? "Eagle"
                                : f.destinations[0].name
                              : "—"}
                          </td>
                          <td>
                            <OriginalLink url={f.source_url} />
                          </td>
                        </tr>
                      );
                    })(),
              )}
            </tbody>
          </table>
          {query.isLoading ? (
            <div className="empty-state">Loading your history…</div>
          ) : query.isError ? (
            <div className="empty-state" role="alert">
              Could not load history.<p>{query.error?.message}</p>
              <button onClick={() => void refresh()}>Try again</button>
            </div>
          ) : !page?.items.length ? (
            <div className="empty-state">
              <RiInbox2Line size={28} />
              <h2>
                {term || platform ? "No matching records" : "Nothing here yet"}
              </h2>
              <p>
                {term || platform
                  ? "Try another search or source."
                  : "Add a download to start your collection."}
              </p>
            </div>
          ) : null}
        </div>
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
      <Dialog open={settings} onOpenChange={setSettings}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Settings</DialogTitle>
          </DialogHeader>
          <label className="field-label">
            Remote access token
            <input
              type="password"
              autoComplete="off"
              value={token}
              onChange={(e) => setToken(e.target.value)}
            />
          </label>
          <p className="muted text-xs mt-2">
            Only needed when accessing your server remotely.
          </p>
          <label className="field-label mt-5">
            Appearance
            <select
              defaultValue={
                typeof document !== "undefined" &&
                document.documentElement.classList.contains("dark")
                  ? "dark"
                  : "light"
              }
              onChange={(e) => {
                document.documentElement.classList.toggle(
                  "dark",
                  e.target.value === "dark",
                );
                localStorage.setItem("theme", e.target.value);
              }}
            >
              <option value="dark">Dark graphite</option>
              <option value="light">Light</option>
            </select>
          </label>
          <button
            className="primary-button mt-5"
            onClick={() => {
              api.setRemoteToken(token);
              setSettings(false);
              void refresh();
            }}
          >
            Save settings
          </button>
        </DialogContent>
      </Dialog>
    </div>
  );
}
