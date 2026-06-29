"use client";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import { useEffect, useState } from "react";
import { useServerHealth } from "@/hooks/use-server-health";
import { Download, Moon, Sun, Plus, AlertCircle, CheckCircle, KeyRound } from "lucide-react";

interface HeaderProps {
  onAddDownload: () => void;
}

export function Header({ onAddDownload }: HeaderProps) {
  const [isDark, setIsDark] = useState(false);
  const [authOpen, setAuthOpen] = useState(false);
  const [remoteToken, setRemoteToken] = useState("");
  const serverOnline = useServerHealth();

  // Sync with whatever the anti-flash script already applied
  useEffect(() => {
    setIsDark(document.documentElement.classList.contains("dark"));
    setRemoteToken(api.getRemoteToken());
  }, []);

  const toggleTheme = () => {
    const next = !isDark;
    document.documentElement.classList.toggle("dark", next);
    setIsDark(next);
    try { localStorage.setItem("theme", next ? "dark" : "light"); } catch {}
  };

  const saveRemoteToken = () => {
    api.setRemoteToken(remoteToken);
    setAuthOpen(false);
    window.location.reload();
  };

  return (
    <>
      <header className="sticky top-0 z-40 w-full border-b bg-background/95 backdrop-blur supports-[backdrop-filter]:bg-background/60">
        <div className="container mx-auto px-4 flex h-14 items-center gap-4">
          {/* Logo */}
          <div className="flex items-center gap-2 font-bold">
            <Download className="h-5 w-5" />
            <span>X-Extract</span>
          </div>

          <div className="flex flex-1 items-center justify-end gap-2">
            {/* Server status */}
            <div className={cn(
              "flex items-center gap-1.5 text-sm",
              serverOnline === null ? "text-muted-foreground" :
              serverOnline ? "text-green-600 dark:text-green-500" :
              "text-destructive"
            )}>
              {serverOnline === null ? (
                <div className="h-2 w-2 rounded-full bg-muted-foreground animate-pulse" />
              ) : serverOnline ? (
                <CheckCircle className="h-4 w-4" />
              ) : (
                <AlertCircle className="h-4 w-4" />
              )}
              <span className="hidden sm:inline font-medium">
                {serverOnline === null ? "Checking…" : serverOnline ? "Server Running" : "Server Stopped"}
              </span>
            </div>

            <Button
              size="sm"
              onClick={onAddDownload}
              disabled={!serverOnline}
              title={serverOnline ? "Add download" : "Server is not running"}
            >
              <Plus className="h-4 w-4 mr-1" />
              Add Download
            </Button>

            <Button variant="ghost" size="icon" onClick={() => setAuthOpen(true)} title="Remote token">
              <KeyRound className="h-4 w-4" />
            </Button>

            <Button variant="ghost" size="icon" onClick={toggleTheme} title="Toggle theme">
              {isDark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </Button>
          </div>
        </div>
      </header>

      <Dialog open={authOpen} onOpenChange={setAuthOpen}>
        <DialogContent className="sm:max-w-[420px]">
          <DialogHeader>
            <DialogTitle>Remote Token</DialogTitle>
          </DialogHeader>
          <div className="space-y-2 py-2">
            <label htmlFor="remote-token" className="text-sm font-medium">Token</label>
            <Input
              id="remote-token"
              type="password"
              value={remoteToken}
              onChange={(event) => setRemoteToken(event.target.value)}
              placeholder="Paste remote.auth_token"
            />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoteToken("")}>Clear</Button>
            <Button onClick={saveRemoteToken}>Save</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
