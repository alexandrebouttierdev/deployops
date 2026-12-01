import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

export function Input({ className, type = "text", ...props }: ComponentProps<"input">) {
  return (
    <input
      type={type}
      className={cn(
        "h-10 w-full rounded-control border border-line bg-surface px-3 text-base text-text",
        "placeholder:text-muted/70 focus-visible:border-petrol focus-visible:outline-2 focus-visible:outline-offset-0 focus-visible:outline-petrol/30",
        "aria-invalid:border-fault aria-invalid:focus-visible:outline-fault/30",
        "disabled:cursor-not-allowed disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}
