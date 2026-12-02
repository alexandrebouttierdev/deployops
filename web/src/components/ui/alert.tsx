import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

/** An error or notice block announced to assistive technologies. */
export function Alert({ tone = "fault", children }: { tone?: "fault" | "ok" | "warn"; children: ReactNode }) {
  return (
    <div
      role={tone === "fault" ? "alert" : "status"}
      className={cn(
        "rounded-control border px-3 py-2.5 text-sm",
        tone === "fault" && "border-fault/30 bg-fault-tint text-fault",
        tone === "ok" && "border-petrol/30 bg-petrol-tint text-petrol-strong",
        tone === "warn" && "border-amber/30 bg-amber-tint text-amber",
      )}
    >
      {children}
    </div>
  );
}
