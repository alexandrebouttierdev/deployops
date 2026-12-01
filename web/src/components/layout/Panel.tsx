import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

interface PanelProps {
  title: string;
  /** Optional element aligned with the title, e.g. an action. */
  aside?: ReactNode;
  children: ReactNode;
  className?: string;
}

/** A titled section of the workspace. */
export function Panel({ title, aside, children, className }: PanelProps) {
  const headingId = `panel-${title.toLowerCase().replace(/[^a-z0-9]+/g, "-")}`;
  return (
    <section aria-labelledby={headingId} className={cn("rounded-panel border border-line bg-surface", className)}>
      <div className="flex items-center justify-between gap-4 border-b border-line px-5 py-3.5">
        <h2 id={headingId} className="text-lg font-semibold">
          {title}
        </h2>
        {aside}
      </div>
      <div className="px-5 py-4">{children}</div>
    </section>
  );
}
