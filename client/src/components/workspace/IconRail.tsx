import { FiLayers, FiBox, FiClock, FiGitBranch, FiFolder } from "react-icons/fi";

type RailSection = "collections" | "environments" | "history" | "flows";

type IconRailProps = {
  active: RailSection;
  onSelect: (s: RailSection) => void;
};

const btn = (active: boolean) =>
  [
    "flex h-11 w-full flex-col items-center justify-center gap-0.5 border-l-2 text-[10px] font-medium transition-colors",
    active
      ? "border-orange-500 bg-[#2d2d2d] text-zinc-100"
      : "border-transparent text-zinc-500 hover:bg-[#2a2a2a] hover:text-zinc-400",
  ].join(" ");

function IconRail({ active, onSelect }: IconRailProps) {
  return (
    <nav
      className="flex w-[52px] shrink-0 flex-col border-r border-[#1e1e1e] bg-[#1c1c1c]"
      aria-label="Primary navigation"
    >
      <button
        type="button"
        className={btn(active === "collections")}
        onClick={() => onSelect("collections")}
        title="Collections"
      >
        <FiLayers className="h-[18px] w-[18px]" aria-hidden />
        <span className="max-w-[48px] truncate px-0.5 leading-none">Collections</span>
      </button>
      <button
        type="button"
        className={btn(active === "environments")}
        onClick={() => onSelect("environments")}
        title="Environments"
      >
        <FiBox className="h-[18px] w-[18px]" aria-hidden />
        <span className="max-w-[48px] truncate px-0.5 leading-none">Environments</span>
      </button>
      <button
        type="button"
        className={btn(active === "history")}
        onClick={() => onSelect("history")}
        title="History"
      >
        <FiClock className="h-[18px] w-[18px]" aria-hidden />
        <span className="max-w-[48px] truncate px-0.5 leading-none">History</span>
      </button>
      <button
        type="button"
        className={btn(active === "flows")}
        onClick={() => onSelect("flows")}
        title="Flows"
      >
        <FiGitBranch className="h-[18px] w-[18px]" aria-hidden />
        <span className="max-w-[48px] truncate px-0.5 leading-none">Flows</span>
      </button>

      <div className="flex-1" />

      <div className="border-t border-[#1e1e1e] p-1.5">
        <button
          type="button"
          className="flex w-full flex-col items-center gap-1 rounded py-2 text-zinc-500 hover:bg-[#2a2a2a] hover:text-zinc-400"
          title="Files"
        >
          <FiFolder className="h-[18px] w-[18px]" aria-hidden />
          <span className="text-[10px]">Files</span>
          <span className="rounded bg-violet-600 px-1 py-px text-[8px] font-bold uppercase leading-none text-white">
            Beta
          </span>
        </button>
      </div>
    </nav>
  );
}

export default IconRail;
