"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

interface CenterSettingsDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}

export function CenterSettingsDialog({
  open,
  onOpenChange,
  onSaved,
}: CenterSettingsDialogProps) {
  const [token, setToken] = useState("");

  useEffect(() => {
    if (open) setToken(api.getRemoteToken());
  }, [open]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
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
            onOpenChange(false);
            onSaved();
          }}
        >
          Save settings
        </button>
      </DialogContent>
    </Dialog>
  );
}
