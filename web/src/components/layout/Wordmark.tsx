import { useId } from "react";

import { cn } from "@/lib/utils";

/**
 * DeployOps mark and name. The mark is a D whose stem is the pipeline rail
 * with its two stops, around a "deploy" triangle (docs/assets/logo.svg).
 */
export function Wordmark({ className }: { className?: string }) {
  // Several wordmarks can share a page: each needs its own gradient id.
  const tile = `${useId()}-tile`;
  return (
    <span className={cn("inline-flex items-center gap-2.5 text-lg font-semibold tracking-tight", className)}>
      <svg aria-hidden="true" viewBox="0 0 64 64" className="size-7 shrink-0">
        <defs>
          <linearGradient id={tile} x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#11908a" />
            <stop offset="1" stopColor="#0a5e5a" />
          </linearGradient>
        </defs>
        <rect width="64" height="64" rx="15" fill={`url(#${tile})`} />
        <path
          d="M19.5 16.5h11a15.5 15.5 0 0 1 0 31h-11"
          fill="none"
          stroke="#f2f6f5"
          strokeWidth="5.5"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <path d="M19.5 16.5v31" stroke="#8fd0ca" strokeWidth="3" />
        <circle cx="19.5" cy="16.5" r="4.6" fill="#f2f6f5" />
        <circle cx="19.5" cy="47.5" r="4.6" fill="#f2f6f5" />
        <path d="M28 25.5 38 32 28 38.5Z" fill="#bfe3df" stroke="#bfe3df" strokeWidth="3" strokeLinejoin="round" />
      </svg>
      DeployOps
    </span>
  );
}
