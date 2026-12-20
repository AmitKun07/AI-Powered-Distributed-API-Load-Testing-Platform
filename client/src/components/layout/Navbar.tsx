import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { ArrowLeft, ArrowRight, Menu, Search, Settings } from "lucide-react";

type NavbarProps = {
  onToggleSidebar?: () => void;
};

export default function NavBar({ onToggleSidebar }: NavbarProps) {
  const [searchFocused, setSearchFocused] = useState(false);
  const [searchVal, setSearchVal] = useState("");
  const navigate = useNavigate();

  const handleSearch = (e: React.FormEvent) => {
    e.preventDefault();
    const q = searchVal.trim();
    navigate(q ? `/results?search=${encodeURIComponent(q)}` : "/results");
  };

  return (
    <header className="flex h-12 w-full shrink-0 items-center gap-2 border-b border-[#1e1e1e] bg-[#111111] px-3 font-mono text-zinc-200">
      <div className="flex shrink-0 items-center gap-1">
        <button
          type="button"
          onClick={onToggleSidebar}
          title="Toggle navigation"
          aria-label="Toggle navigation"
          className="rounded p-1.5 text-zinc-400 transition hover:bg-[#222] hover:text-zinc-100"
        >
          <Menu className="h-4 w-4" />
        </button>
        <button
          type="button"
          onClick={() => navigate(-1)}
          title="Back"
          aria-label="Back"
          className="hidden rounded p-1.5 text-zinc-500 transition hover:bg-[#222] hover:text-zinc-200 sm:flex"
        >
          <ArrowLeft className="h-4 w-4" />
        </button>
        <button
          type="button"
          onClick={() => navigate(1)}
          title="Forward"
          aria-label="Forward"
          className="hidden rounded p-1.5 text-zinc-500 transition hover:bg-[#222] hover:text-zinc-200 sm:flex"
        >
          <ArrowRight className="h-4 w-4" />
        </button>
      </div>

      <button
        type="button"
        onClick={() => navigate("/")}
        className="ml-1 flex shrink-0 items-center gap-2 text-left"
      >
        <img src="/favicon.svg" alt="LoadTest AI" className="h-5 w-5 rounded" />
        <span className="text-[13px] font-bold tracking-wide text-zinc-100">
          LOADTEST AI
        </span>
      </button>

      <form onSubmit={handleSearch} className="flex min-w-0 flex-1 justify-center px-2">
        <div
          className={`flex w-full max-w-sm items-center gap-2 rounded-md border bg-[#1a1a1a] px-3 py-1.5 transition ${
            searchFocused ? "border-[#F4793A]/60" : "border-[#282828]"
          }`}
        >
          <Search className="h-3.5 w-3.5 shrink-0 text-zinc-500" />
          <input
            value={searchVal}
            onChange={(e) => setSearchVal(e.target.value)}
            onFocus={() => setSearchFocused(true)}
            onBlur={() => setSearchFocused(false)}
            placeholder="Search tests by URL or name…"
            className="w-full min-w-0 bg-transparent text-xs text-zinc-200 placeholder:text-zinc-600 focus:outline-none"
          />
        </div>
      </form>

      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          onClick={() => navigate("/load-test")}
          className="hidden rounded bg-[#F4793A] px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-[#e5682e] sm:inline-flex"
        >
          New Load Test
        </button>
        <button
          type="button"
          onClick={() => navigate("/settings")}
          title="Settings"
          aria-label="Settings"
          className="rounded p-1.5 text-zinc-400 transition hover:bg-[#222] hover:text-zinc-100"
        >
          <Settings className="h-4 w-4" />
        </button>
      </div>
    </header>
  );
}
