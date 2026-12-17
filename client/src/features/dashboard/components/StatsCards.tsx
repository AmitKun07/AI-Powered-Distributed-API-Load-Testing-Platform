import { Card, CardContent } from "@/components/ui/card";

type Props = {
  title: string;
  value: string;
  subtitle?: string;
  accent?: string;
};

export default function StatsCard({ title, value, subtitle, accent }: Props) {
  return (
    <Card className="rounded-lg border border-[#2a2a2a] bg-[#161616] shadow-none">
      <CardContent className="p-4">
        <div className="text-[11px] font-medium uppercase tracking-wide text-zinc-500">
          {title}
        </div>
        <div className={`mt-1.5 font-mono text-2xl font-semibold ${accent || "text-zinc-100"}`}>
          {value}
        </div>
        {subtitle && (
          <div className="mt-1 text-[11px] text-zinc-500">
            {subtitle}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
