import { Rocket } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button, buttonVariants } from "@/components/ui/button";
import { ENVIRONMENT_LABELS, type Application, type EnvironmentName } from "@/features/applications/api";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { TRIGGER_LABELS, useDeployments, useTriggerDeployment } from "./api";
import { DeploymentStatusBadge } from "./StatusBadge";

function DeployButton({ app, env }: { app: Application; env: EnvironmentName }) {
  const navigate = useNavigate();
  const trigger = useTriggerDeployment(app.id, env);
  return (
    <div>
      <Button
        size="sm"
        disabled={trigger.isPending}
        onClick={() => {
          trigger.mutate(undefined, { onSuccess: (d) => void navigate(`/deployments/${d.id}`) });
        }}
      >
        <Rocket aria-hidden="true" />
        {trigger.isPending ? "Création…" : `Déployer ${ENVIRONMENT_LABELS[env]}`}
      </Button>
      {trigger.isError && <p className="mt-1 text-sm text-fault">{errorMessage(trigger.error)}</p>}
    </div>
  );
}

/** Deployment history of an application, with deploy actions. */
export function DeploymentsPanel({ app, canTrigger }: { app: Application; canTrigger: boolean }) {
  const [env, setEnv] = useState<EnvironmentName | "">("");
  const [page, setPage] = useState(1);
  const { data, isPending, error } = useDeployments(app.id, env, page);
  const pages = data ? Math.max(1, Math.ceil(data.total / data.per_page)) : 1;

  return (
    <Panel title="Déploiements">
      <div className="space-y-4">
        {canTrigger && (
          <div className="flex flex-wrap gap-3">
            {app.environments.map((e) => (
              <DeployButton key={e.environment} app={app} env={e.environment} />
            ))}
          </div>
        )}

        <div role="group" aria-label="Filtrer par environnement" className="flex flex-wrap gap-1">
          {(["", ...app.environments.map((e) => e.environment)] as const).map((value) => (
            <button
              key={value || "all"}
              type="button"
              aria-pressed={env === value}
              onClick={() => {
                setEnv(value);
                setPage(1);
              }}
              className={cn(
                "rounded-full px-3 py-1 text-sm",
                env === value ? "bg-petrol-tint font-medium text-petrol-strong" : "text-muted hover:bg-paper",
              )}
            >
              {value ? ENVIRONMENT_LABELS[value] : "Tous"}
            </button>
          ))}
        </div>

        {isPending ? (
          <p role="status" className="text-muted">
            Chargement de l'historique…
          </p>
        ) : error ? (
          <Alert>{errorMessage(error)}</Alert>
        ) : data.items.length === 0 ? (
          <p className="text-muted">Aucun déploiement pour l'instant.</p>
        ) : (
          <ul className="divide-y divide-line">
            {data.items.map((d) => (
              <li key={d.id}>
                <Link
                  to={`/deployments/${d.id}`}
                  className="flex flex-wrap items-center justify-between gap-3 py-3 hover:bg-paper focus-visible:outline-offset-[-2px]"
                >
                  <div className="min-w-0">
                    <p className="font-medium">
                      {ENVIRONMENT_LABELS[d.environment]} · <span className="font-mono text-sm">{d.commit_sha.slice(0, 7)}</span>{" "}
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
        )}

        {pages > 1 && (
          <nav aria-label="Pagination des déploiements" className="flex items-center justify-between text-sm">
            <span className="text-muted">
              Page {page} sur {pages}
            </span>
            <div className="flex gap-2">
              <button type="button" className={buttonVariants({ variant: "secondary", size: "sm" })} disabled={page <= 1} onClick={() => { setPage(page - 1); }}>
                Précédente
              </button>
              <button type="button" className={buttonVariants({ variant: "secondary", size: "sm" })} disabled={page >= pages} onClick={() => { setPage(page + 1); }}>
                Suivante
              </button>
            </div>
          </nav>
        )}
      </div>
    </Panel>
  );
}
