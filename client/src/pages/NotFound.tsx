import { useNavigate } from "react-router-dom";
import MainLayout from "@/components/layout/MainLayout";

export default function NotFound() {
  const navigate = useNavigate();

  return (
    <MainLayout>
      <div className="flex flex-col items-center justify-center py-20 text-center font-mono">
        <div className="text-4xl font-bold text-[#F4793A]">404</div>
        <h1 className="mt-2 text-lg font-semibold text-zinc-100">Page Not Found</h1>
        <p className="mt-1 text-xs text-zinc-500">
          The requested route does not exist in LoadTest AI.
        </p>
        <button
          type="button"
          onClick={() => navigate("/")}
          className="mt-5 rounded bg-[#F4793A] px-4 py-2 text-xs font-semibold text-white hover:bg-[#e5682e]"
        >
          Back to Dashboard
        </button>
      </div>
    </MainLayout>
  );
}
