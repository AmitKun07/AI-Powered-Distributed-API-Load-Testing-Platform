type Props = {
  disabled?: boolean;
  loading?: boolean;
  onClick: () => void;
  label?: string;
};

export default function LoadTestCoralSubmit({ disabled = false, loading = false, onClick, label = "Submit" }: Props) {
  return (
    <button type="button" disabled={disabled || loading} onClick={onClick} className="rounded bg-orange-600 px-4 py-2 text-sm font-semibold text-white hover:bg-orange-500 disabled:cursor-not-allowed disabled:opacity-50">
      {loading ? "Queueing…" : label}
    </button>
  );
}
