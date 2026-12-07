"use client";

import { RiInbox2Line } from "@remixicon/react";
import type { CatalogPage, CatalogTask, FileRecord } from "@/lib/types";
import { OriginalLink, SourceIcon, StatusIcon, fileSize } from "./center-ui";
import type { CenterSection } from "./center-sidebar";

export interface CenterSelection {
  id: string;
  title: string;
  file?: FileRecord;
}

interface CenterCatalogTableProps {
  section: CenterSection;
  page?: CatalogPage<CatalogTask | FileRecord>;
  isLoading: boolean;
  isError: boolean;
  errorMessage?: string;
  hasActiveFilter: boolean;
  selected: CenterSelection | null;
  checked: string[];
  onCheckedChange: (ids: string[]) => void;
  onSelect: (selection: CenterSelection) => void;
  onRetry: () => void;
}

function taskDestinationLabel(destination: string): string {
  if (destination === "eagle") return "Eagle";
  if (destination === "multiple") return "Multiple";
  if (destination === "recorded") return "Recorded";
  return "—";
}

function fileDestinationLabel(file: FileRecord): string {
  if (!file.destinations?.length) return "—";
  if (file.destinations.some((d) => d.kind === "eagle")) return "Eagle";
  return file.destinations[0].name;
}

export function CenterCatalogTable({
  section,
  page,
  isLoading,
  isError,
  errorMessage,
  hasActiveFilter,
  selected,
  checked,
  onCheckedChange,
  onSelect,
  onRetry,
}: CenterCatalogTableProps) {
  return (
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
                  checked={!!page?.items.length && checked.length === page.items.length}
                  onChange={(e) =>
                    onCheckedChange(
                      e.target.checked ? page?.items.map((t) => t.id) || [] : [],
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
            section === "tasks" ? (
              <TaskRow
                key={item.id}
                task={item as CatalogTask}
                isSelected={selected?.id === item.id}
                isChecked={checked.includes(item.id)}
                onToggleCheck={(next) =>
                  onCheckedChange(
                    next
                      ? [...checked, item.id]
                      : checked.filter((id) => id !== item.id),
                  )
                }
                onSelect={() => onSelect({ id: item.id, title: (item as CatalogTask).title })}
              />
            ) : (
              <FileRow
                key={item.id}
                file={item as FileRecord}
                isSelected={selected?.file?.id === item.id}
                onSelect={() => {
                  const file = item as FileRecord;
                  onSelect({ id: file.task_id, title: file.name, file });
                }}
              />
            ),
          )}
        </tbody>
      </table>
      {isLoading ? (
        <div className="empty-state">Loading your history…</div>
      ) : isError ? (
        <div className="empty-state" role="alert">
          Could not load history.<p>{errorMessage}</p>
          <button onClick={onRetry}>Try again</button>
        </div>
      ) : !page?.items.length ? (
        <div className="empty-state">
          <RiInbox2Line size={28} />
          <h2>{hasActiveFilter ? "No matching records" : "Nothing here yet"}</h2>
          <p>
            {hasActiveFilter
              ? "Try another search or source."
              : "Add a download to start your collection."}
          </p>
        </div>
      ) : null}
    </div>
  );
}

function TaskRow({
  task,
  isSelected,
  isChecked,
  onToggleCheck,
  onSelect,
}: {
  task: CatalogTask;
  isSelected: boolean;
  isChecked: boolean;
  onToggleCheck: (checked: boolean) => void;
  onSelect: () => void;
}) {
  return (
    <tr className={isSelected ? "selected" : ""}>
      <td>
        <input
          type="checkbox"
          aria-label={`Select ${task.title}`}
          checked={isChecked}
          onChange={(e) => onToggleCheck(e.target.checked)}
        />
      </td>
      <td>
        <button className="row-title" title={task.title} onClick={onSelect}>
          {task.title}
        </button>
      </td>
      <td className="centered">
        <SourceIcon platform={task.platform} />
      </td>
      <td className="centered">
        <StatusIcon status={task.status} attention={task.needs_attention} />
      </td>
      <td className="numeric">{task.file_count || "—"}</td>
      <td className="destination">{taskDestinationLabel(task.destination)}</td>
      <td>
        <OriginalLink url={task.url} />
      </td>
    </tr>
  );
}

function FileRow({
  file,
  isSelected,
  onSelect,
}: {
  file: FileRecord;
  isSelected: boolean;
  onSelect: () => void;
}) {
  return (
    <tr className={isSelected ? "selected" : ""}>
      <td>
        <button className="row-title" title={file.name} onClick={onSelect}>
          {file.name}
        </button>
      </td>
      <td className="centered">
        <SourceIcon platform={file.platform} />
      </td>
      <td className="muted">{fileSize(file.size)}</td>
      <td className="destination">{fileDestinationLabel(file)}</td>
      <td>
        <OriginalLink url={file.source_url} />
      </td>
    </tr>
  );
}
