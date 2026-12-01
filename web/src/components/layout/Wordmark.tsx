import { cn } from "@/lib/utils";

/** DeployOps mark (rail with two stops) and name. */
export function Wordmark({ className }: { className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-2.5 text-lg font-semibold tracking-tight", className)}>
      <svg aria-hidden="true" viewBox="0 0 32 32" className="size-7">
        <rect width="32" height="32" rx="7" className="fill-ink-raised" />
        <path d="M9 8v16" className="stroke-petrol-soft" strokeWidth="2.5" strokeLinecap="round" />
        <circle cx="9" cy="10" r="2.5" className="fill-ink-text" />
        <circle cx="9" cy="22" r="2.5" className="fill-ink-text" />
        <path d="M15 12h8M15 20h5" className="stroke-ink-text" strokeWidth="2.5" strokeLinecap="round" />
      </svg>
      DeployOps
    </span>
  );
}
