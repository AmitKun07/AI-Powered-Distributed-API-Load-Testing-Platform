import { NavLink } from "react-router-dom";
import {
  LayoutDashboard,
  Zap,
  Layers,
  History,
  Send,
  Settings,
  X,
} from "lucide-react";

type SidebarProps = {
  open: boolean;
  onClose: () => void;
};

const NAV_LINKS = [
  { to: "/", label: "Dashboard", icon: LayoutDashboard, description: "Overview & charts" },
  { to: "/load-test", label: "Load Test", icon: Zap, description: "Configure & run tests" },
  { to: "/bulk-tests", label: "Bulk Suites", icon: Layers, description: "Batch target runs" },
  { to: "/results", label: "Results & History", icon: History, description: "Search & inspect runs" },
  { to: "/requests", label: "Request Workspace", icon: Send, description: "Single HTTP probe" },
  { to: "/settings", label: "Settings", icon: Settings, description: "Health & session" },
];

export default function Sidebar({ open, onClose }: SidebarProps) {
  return (
    <>
      {open && (
        <div
          className="fixed inset-0 z-30 bg-black/60 lg:hidden"
          onClick={onClose}
          aria-hidden="true"
        />
      )}
      <aside
        className={[
          "fixed inset-y-0 left-0 z-40 flex w-60 shrink-0 flex-col border-r border-[#222] bg-[#141414] font-mono text-zinc-300 transition-transform duration-200 lg:static lg:translate-x-0",
          open ? "translate-x-0" : "-translate-x-full lg:hidden",
        ].join(" ")}
      >
        <div className="flex items-center justify-between border-b border-[#1e1e1e] px-4 py-3 lg:hidden">
          <span className="text-xs font-bold uppercase tracking-wider text-zinc-400">
            Navigation
          </span>
          <button
            type="button"
            onClick={onClose}
            className="rounded p-1 text-zinc-400 hover:bg-[#242424] hover:text-zinc-100"
            aria-label="Close navigation"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <nav className="flex-1 space-y-1 p-3" aria-label="Primary navigation">
          {NAV_LINKS.map(({ to, label, icon: Icon, description }) => (
            <NavLink
              key={to}
              to={to}
              end={to === "/"}
              onClick={onClose}
              className={({ isActive }) =>
                [
                  "flex items-start gap-3 rounded-lg border px-3 py-2.5 transition",
                  isActive
                    ? "border-[#F4793A]/40 bg-[#221a16] text-zinc-100"
                    : "border-transparent text-zinc-400 hover:border-[#262626] hover:bg-[#1c1c1c] hover:text-zinc-200",
                ].join(" ")
              }
            >
              <Icon className="mt-0.5 h-4 w-4 shrink-0 text-[#F4793A]" />
              <div className="min-w-0">
                <div className="truncate text-xs font-semibold">{label}</div>
                <div className="truncate text-[10px] text-zinc-500">{description}</div>
              </div>
            </NavLink>
          ))}
        </nav>

        <div className="border-t border-[#1e1e1e] p-3 text-[11px] text-zinc-500">
          <div className="rounded border border-[#242424] bg-[#181818] p-2.5">
            <div className="font-semibold text-zinc-300">Distributed Pipeline</div>
            <div className="mt-1 text-[10px] leading-relaxed text-zinc-500">
              Gateway → Kafka → Go Workers → Metrics Processor → PostgreSQL + Redis + Gemini AI
            </div>
          </div>
        </div>
      </aside>
    </>
  );
}
