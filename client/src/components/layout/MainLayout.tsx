import { useState } from "react";
import { AlertTriangle, X } from "lucide-react";
import Sidebar from "./Sidebar";
import Navbar from "./Navbar";
import { useSession } from "@/contexts/useSession";

export default function MainLayout({ children }: { children: React.ReactNode }) {
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const { notice, dismissNotice, error, retryInit } = useSession();

  return (
    <div className="flex h-screen flex-col overflow-hidden bg-[#0f0f11] text-zinc-200">
      <Navbar onToggleSidebar={() => setSidebarOpen((v) => !v)} />

      <div className="flex flex-1 overflow-hidden">
        <Sidebar open={sidebarOpen} onClose={() => setSidebarOpen(false)} />

        <main className="flex-1 overflow-y-auto bg-[#1a1a1a] p-4 sm:p-6">
          <div className="mx-auto max-w-7xl space-y-4">
            {error && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-red-500/40 bg-red-950/30 px-4 py-2.5 font-mono text-xs text-red-200">
                <div className="flex items-center gap-2">
                  <AlertTriangle className="h-4 w-4 shrink-0 text-red-400" />
                  <span>Anonymous session unavailable: {error}</span>
                </div>
                <button
                  type="button"
                  onClick={retryInit}
                  className="rounded border border-red-400/40 bg-red-900/40 px-2.5 py-1 text-[11px] font-semibold hover:bg-red-800/50"
                >
                  Retry Session
                </button>
              </div>
            )}

            {notice && (
              <div className="flex items-center justify-between gap-2 rounded-lg border border-amber-500/40 bg-amber-950/30 px-4 py-2.5 font-mono text-xs text-amber-200">
                <span>{notice}</span>
                <button
                  type="button"
                  onClick={dismissNotice}
                  aria-label="Dismiss notice"
                  className="rounded p-1 text-amber-300 hover:bg-amber-900/40"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            )}

            {children}
          </div>
        </main>
      </div>
    </div>
  );
}
