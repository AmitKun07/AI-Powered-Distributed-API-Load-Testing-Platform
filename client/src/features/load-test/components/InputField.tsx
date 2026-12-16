import type { ChangeEventHandler, InputHTMLAttributes } from "react";

type InputFieldProps = Omit<InputHTMLAttributes<HTMLInputElement>, "onChange"> & {
  variant?: "coral";
  label: string;
  onChange?: ChangeEventHandler<HTMLInputElement>;
};

export default function InputField({ label, variant: _variant, className = "", ...props }: InputFieldProps) {
  return (
    <label className="flex min-w-0 flex-col gap-2 text-xs text-zinc-400">
      {label}
      <input {...props} className={`h-9 rounded border border-[#333] bg-[#1c1c1c] px-3 text-sm text-zinc-100 outline-none focus:border-orange-500 ${className}`} />
    </label>
  );
}
