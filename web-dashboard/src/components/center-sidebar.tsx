"use client";

import Link from "next/link";
import {
  RiDownload2Line,
  RiFolderHistoryLine,
  RiInbox2Line,
  RiSettings3Line,
} from "@remixicon/react";

export type CenterSection = "tasks" | "files";

const NAV_ITEMS: { id: CenterSection; label: string; Icon: typeof RiInbox2Line }[] = [
  { id: "tasks", label: "Tasks", Icon: RiInbox2Line },
  { id: "files", label: "File history", Icon: RiFolderHistoryLine },
];

interface CenterSidebarProps {
  section: CenterSection;
  online: boolean | null;
  onSelectSection: (section: CenterSection) => void;
  onOpenSettings: () => void;
}

export function CenterSidebar({
  section,
  online,
  onSelectSection,
  onOpenSettings,
}: CenterSidebarProps) {
  return (
    <aside className="center-sidebar">
      <Link className="center-brand" href="/" aria-label="X-Extract home">
        <span>
          <RiDownload2Line size={22} />
        </span>
        X-Extract
      </Link>
      <p className="nav-label">WORKSPACE</p>
      <nav aria-label="Main navigation">
        {NAV_ITEMS.map(({ id, label, Icon }) => (
          <button
            key={id}
            className={section === id ? "active" : ""}
            onClick={() => onSelectSection(id)}
          >
            <Icon size={19} />
            {label}
          </button>
        ))}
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
        <button onClick={onOpenSettings}>
          <RiSettings3Line size={18} />
          Settings
        </button>
      </div>
    </aside>
  );
}
