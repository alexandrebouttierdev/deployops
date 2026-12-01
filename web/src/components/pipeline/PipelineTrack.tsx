import { cn } from "@/lib/utils";
import { PIPELINE_STAGES } from "./stages";

interface PipelineTrackProps {
  /** Vertical on dark surfaces (login), horizontal in the workspace. */
  orientation: "vertical" | "horizontal";
  /** Plays the one-time fill animation (respects reduced motion). */
  animated?: boolean;
  className?: string;
}

const FILL_DURATION_MS = 2400;
const FILL_DELAY_MS = 300;

/**
 * The deployment pipeline as a rail of ordered stages. Stages are numbered
 * because they are a real sequence. In this version the track is
 * illustrative: no deployment state is bound to it yet.
 */
export function PipelineTrack({ orientation, animated = false, className }: PipelineTrackProps) {
  const count = PIPELINE_STAGES.length;

  if (orientation === "vertical") {
    return (
      <ol className={cn("relative", className)} aria-label="Étapes d'un déploiement">
        <span aria-hidden="true" className="absolute top-3 bottom-3 left-[13px] w-px bg-ink-line" />
        {animated && (
          <span aria-hidden="true" className="track-fill absolute top-3 bottom-3 left-[13px] w-px bg-petrol-soft" />
        )}
        {PIPELINE_STAGES.map((stage, index) => (
          <li key={stage.id} className="relative flex items-center gap-4 py-2.5">
            <span
              aria-hidden="true"
              className={cn(
                "z-10 grid size-[27px] shrink-0 place-items-center rounded-full border font-mono text-xs",
                animated
                  ? "stage-arrive border-petrol-soft bg-petrol text-ink-text"
                  : "border-ink-line bg-ink text-ink-muted",
              )}
              style={
                animated
                  ? { animationDelay: `${FILL_DELAY_MS + (FILL_DURATION_MS * index) / (count - 1)}ms` }
                  : undefined
              }
            >
              {index + 1}
            </span>
            <span className="text-base text-ink-text">{stage.label}</span>
          </li>
        ))}
      </ol>
    );
  }

  return (
    <ol className={cn("grid gap-3 sm:grid-cols-6 sm:gap-0", className)} aria-label="Étapes d'un déploiement">
      {PIPELINE_STAGES.map((stage, index) => (
        <li key={stage.id} className="flex items-center gap-3 sm:flex-col sm:items-start sm:gap-2">
          <div className="flex items-center sm:w-full" aria-hidden="true">
            <span className="grid size-6 shrink-0 place-items-center rounded-full border border-line bg-surface font-mono text-xs text-muted">
              {index + 1}
            </span>
            {index < count - 1 && <span className="hidden h-px flex-1 border-t border-dashed border-line sm:block" />}
          </div>
          <span className="text-sm text-muted sm:pr-3">{stage.label}</span>
        </li>
      ))}
    </ol>
  );
}
