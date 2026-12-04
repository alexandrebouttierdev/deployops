import { Link } from "react-router";
import { Panel } from "@/components/layout/Panel";
import { PipelineTrack } from "@/components/pipeline/PipelineTrack";
import { Alert } from "@/components/ui/alert";
import { buttonVariants } from "@/components/ui/button";
import { ENVIRONMENT_LABELS } from "@/features/applications/api";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import { isTerminal, TRIGGER_LABELS, useRecentDeployments } from "./api";
import { DeploymentStatusBadge } from "./StatusBadge";

const PER_PAGE = 8;

/** The latest deployments of every application (dashboard). */
export function RecentDeploymentsPanel() {
  const { data, isPending, error } = useRecentDeployments(PER_PAGE);
  const active = data?.items.filter((d) => !isTerminal(d.status)).length ?? 0;

  return (
    <Panel
      title="Derniers déploiements"
      aside={active > 0 && <span className="text-sm text-muted">{active === 1 ? "1 en cours" : `${String(active)} en cours`}</span>}
    >
      {isPending ? (
        <p role="status" className="text-muted">
          Chargement des déploiements…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : data.items.length === 0 ? (
        <>
          <PipelineTrack orientation="horizontal" className="pt-2 pb-5" />
          <div className="border-t border-line pt-4">
            <p className="font-medium">Aucun déploiement pour l'instant</p>
            <p className="mt-1 max-w-[65ch] text-muted">
              Chaque déploiement suivra ces étapes. Son avancement et ses journaux apparaîtront ici dès
              qu'une application sera déployée.
            </p>
            <Link to="/applications" className={buttonVariants({ variant: "secondary", size: "sm", className: "mt-4" })}>
              Voir les applications
            </Link>
          </div>
        </>
      ) : (
        <>
          <ul className="divide-y divide-line">
            {data.items.map((d) => (
              <li key={d.id}>
                <Link
                  to={`/deployments/${d.id}`}
                  className="flex flex-wrap items-center justify-between gap-3 py-3 hover:bg-paper focus-visible:outline-offset-[-2px]"
                >
                  <div className="min-w-0">
                    <p className="font-medium">
                      {d.application_name} · {ENVIRONMENT_LABELS[d.environment]} ·{" "}
                      <span className="font-mono text-sm">{d.commit_sha.slice(0, 7)}</span>{" "}
                      <span className="font-normal text-muted">{d.commit_message}</span>
                    </p>
                    <p className="text-sm text-muted">
                      {TRIGGER_LABELS[d.trigger]} · {formatDateTime(d.queued_at)}
                      {d.error_summary && (d.status === "failed" || d.status === "blocked") && <> · {d.error_summary}</>}
                    </p>
                  </div>
                  <DeploymentStatusBadge status={d.status} />
                </Link>
              </li>
            ))}
          </ul>
          <p className="mt-3 border-t border-line pt-3 text-sm text-muted">
            {data.total > data.items.length
              ? `${String(data.items.length)} plus récents sur ${String(data.total)}. L'historique complet est sur la page de chaque application.`
              : "L'historique complet est aussi sur la page de chaque application."}{" "}
            <Link to="/applications" className="underline">
              Voir les applications
            </Link>
          </p>
        </>
      )}
    </Panel>
  );
}
