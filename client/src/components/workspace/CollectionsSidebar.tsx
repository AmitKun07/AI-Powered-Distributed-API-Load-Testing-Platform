import { useMemo, useState } from "react";
import {
  FiLock,
  FiPlus,
  FiChevronDown,
  FiChevronRight,
  FiSearch,
  FiDownload,
} from "react-icons/fi";

export type SidebarRequest = {
  id: string;
  method: "GET" | "POST";
  name: string;
  folder: string;
};

type TreeFolder = {
  id: string;
  name: string;
  requests: SidebarRequest[];
};

const FOLDERS: TreeFolder[] = [
  {
    id: "loadlab",
    name: "LoadLab API",
    requests: [
      {
        id: "get-results",
        method: "GET",
        name: "Get results",
        folder: "LoadLab API",
      },
      {
        id: "post-test",
        method: "POST",
        name: "Queue load test",
        folder: "LoadLab API",
      },
    ],
  },
  {
    id: "examples",
    name: "Examples",
    requests: [
      {
        id: "health",
        method: "GET",
        name: "Health check",
        folder: "Examples",
      },
    ],
  },
];

type CollectionsSidebarProps = {
  selectedRequestId: string;
  onSelectRequest: (r: SidebarRequest) => void;
};

function methodClass(m: "GET" | "POST") {
  if (m === "GET")
    return "text-[10px] font-semibold text-emerald-400 tabular-nums";
  return "text-[10px] font-semibold text-amber-400 tabular-nums";
}

function CollectionsSidebar({
  selectedRequestId,
  onSelectRequest,
}: CollectionsSidebarProps) {
  const [open, setOpen] = useState<Record<string, boolean>>({
    loadlab: true,
    examples: false,
  });
  const [query, setQuery] = useState("");

  const toggle = (id: string) =>
    setOpen((o) => ({ ...o, [id]: !o[id] }));

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return FOLDERS;
    return FOLDERS.map((f) => ({
      ...f,
      requests: f.requests.filter(
        (r) =>
          r.name.toLowerCase().includes(q) ||
          r.method.toLowerCase().includes(q)
      ),
    })).filter((f) => f.requests.length > 0);
  }, [query]);

  return (
    <div className="flex h-full w-[280px] shrink-0 flex-col border-r border-[#1e1e1e] bg-[#1c1c1c]">
      <div className="flex h-10 items-center justify-between gap-2 border-b border-[#1e1e1e] px-3">
        <div className="flex min-w-0 items-center gap-1.5">
          <FiLock className="h-3.5 w-3.5 shrink-0 text-zinc-500" aria-hidden />
          <span className="truncate text-[13px] font-semibold tracking-tight text-zinc-100">
            PREP
          </span>
        </div>
        <div className="flex shrink-0 gap-1.5">
          <button
            type="button"
            className="rounded border border-zinc-700/80 bg-[#2d2d2d] px-2.5 py-1 text-[11px] font-medium text-zinc-200 hover:bg-[#353535]"
          >
            New
          </button>
          <button
            type="button"
            className="rounded border border-zinc-700/80 bg-[#2d2d2d] px-2.5 py-1 text-[11px] font-medium text-zinc-200 hover:bg-[#353535]"
          >
            Import
          </button>
        </div>
      </div>

      <div className="border-b border-[#1e1e1e] px-2 py-2">
        <div className="flex items-center gap-1 rounded border border-[#2d2d2d] bg-[#141414] px-2">
          <button
            type="button"
            className="p-1 text-zinc-500 hover:text-zinc-400"
            aria-label="Add"
          >
            <FiPlus className="h-4 w-4" />
          </button>
          <FiSearch className="h-3.5 w-3.5 text-zinc-600" aria-hidden />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search collections"
            className="h-8 min-w-0 flex-1 bg-transparent text-[12px] text-zinc-200 placeholder:text-zinc-600 focus:outline-none"
          />
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-1 py-2">
        {filtered.map((folder) => {
          const isOpen = open[folder.id] ?? false;
          return (
            <div key={folder.id} className="mb-0.5">
              <button
                type="button"
                onClick={() => toggle(folder.id)}
                className="flex w-full items-center gap-1 rounded px-1.5 py-1 text-left text-[12px] text-zinc-400 hover:bg-[#252525] hover:text-zinc-300"
              >
                {isOpen ? (
                  <FiChevronDown className="h-3.5 w-3.5 shrink-0" />
                ) : (
                  <FiChevronRight className="h-3.5 w-3.5 shrink-0" />
                )}
                <span className="truncate font-medium">{folder.name}</span>
              </button>
              {isOpen && (
                <ul className="mt-0.5 space-y-px border-l border-[#2d2d2d] pl-2 ml-2">
                  {folder.requests.map((r) => {
                    const sel = r.id === selectedRequestId;
                    return (
                      <li key={r.id}>
                        <button
                          type="button"
                          onClick={() => onSelectRequest(r)}
                          className={[
                            "flex w-full items-center gap-2 rounded-r px-2 py-1.5 text-left text-[12px] transition-colors",
                            sel
                              ? "bg-[#2d2d2d] text-zinc-100"
                              : "text-zinc-500 hover:bg-[#252525] hover:text-zinc-400",
                          ].join(" ")}
                        >
                          <span className={methodClass(r.method)}>{r.method}</span>
                          <span className="min-w-0 flex-1 truncate">{r.name}</span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          );
        })}
      </div>

      <div className="border-t border-[#1e1e1e] p-2">
        <button
          type="button"
          className="flex w-full items-center justify-center gap-2 rounded border border-dashed border-zinc-700 py-2 text-[11px] text-zinc-500 hover:border-zinc-600 hover:text-zinc-400"
        >
          <FiDownload className="h-3.5 w-3.5" />
          Runner
        </button>
      </div>
    </div>
  );
}

export default CollectionsSidebar;
