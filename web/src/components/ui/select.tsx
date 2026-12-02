import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

/** Native select styled like Input: accessible and keyboard friendly. */
export function Select({ className, ...props }: ComponentProps<"select">) {
  return (
    <select
      className={cn(
        "h-10 w-full rounded-control border border-line bg-surface px-3 text-base text-text",
        "focus-visible:border-petrol focus-visible:outline-2 focus-visible:outline-offset-0 focus-visible:outline-petrol/30",
        "aria-invalid:border-fault disabled:cursor-not-allowed disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}
