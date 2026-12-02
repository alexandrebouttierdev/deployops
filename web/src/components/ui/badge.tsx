import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export type BadgeTone = "ok" | "warn" | "fault" | "neutral";

/** A status label: color is always paired with text. */
export function Badge({ tone, children }: { tone: BadgeTone; children: ReactNode }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 rounded-full px-2.5 py-0.5 text-sm font-medium whitespace-nowrap",
        tone === "ok" && "bg-petrol-tint text-petrol-strong",
        tone === "warn" && "bg-amber-tint text-amber",
        tone === "fault" && "bg-fault-tint text-fault",
        tone === "neutral" && "bg-paper text-muted",
      )}
    >
      {children}
    </span>
  );
}
