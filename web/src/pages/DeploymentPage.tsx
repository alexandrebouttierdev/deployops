import { ArrowLeft, Check, CircleDashed, LoaderCircle, Minus, X } from "lucide-react";
import { useEffect, useRef } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { ENVIRONMENT_LABELS } from "@/features/applications/api";
import { can } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import {
  STEP_LABELS,
  TRIGGER_LABELS,
  isTerminal,
  useCancelDeployment,
  useDeployment,
  useDeploymentLogs,
  useRedeploy,
  type DeploymentStep,
  type LogLine,
} from "@/features/deployments/api";
import { DeploymentStatusBadge } from "@/features/deployments/StatusBadge";
import { DeploymentSecurity } from "@/features/security/DeploymentSecurity";
import { ApiError } from "@/lib/api/client";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";

function duration(step: DeploymentStep): string | null {
  if (!step.started_at) return null;
  const end = step.ended_at ? new Date(step.ended_at).getTime() : Date.now();
  const s = Math.max(0, Math.round((end - new Date(step.started_at).getTime()) / 1000));
  return s < 60 ? `${String(s)} s` : `${String(Math.floor(s / 60))} min ${String(s % 60)} s`;
}

const STEP_STATUS_LABELS: Record<DeploymentStep["status"], string> = {
  pending: "En attente",
  running: "En cours",
  succeeded: "Réussie",
  failed: "Échouée",
  skipped: "Non exécutée",
  cancelled: "Annulée",
};

function StepIcon({ status }: { status: DeploymentStep["status"] }) {
  const cls = "size-4 shrink-0";
  switch (status) {
    case "succeeded":
      return <Check aria-hidden="true" className={cn(cls, "text-petrol")} />;
    case "failed":
      return <X aria-hidden="true" className={cn(cls, "text-fault")} />;
    case "running":
      return <LoaderCircle aria-hidden="true" className={cn(cls, "text-amber motion-safe:animate-spin")} />;
    case "skipped":
    case "cancelled":
      return <Minus aria-hidden="true" className={cn(cls, "text-muted")} />;
    default:
      return <CircleDashed aria-hidden="true" className={cn(cls, "text-muted")} />;
  }
}

function LogView({ lines, live }: { lines: LogLine[]; live: boolean }) {
  const ref = useRef<HTMLOListElement>(null);
  const atBottom = useRef(true);
  useEffect(() => {
    const el = ref.current;
    if (el && atBottom.current) el.scrollTop = el.scrollHeight;
  }, [lines.length]);

  if (lines.length === 0) {
    return <p className="text-sm text-muted">{live ? "En attente des premières lignes…" : "Aucune ligne de log."}</p>;
  }
  return (
    <ol
      ref={ref}
      aria-label="Logs du déploiement"
      onScroll={(e) => {
        const el = e.currentTarget;
        atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
      }}
      className="max-h-[32rem] overflow-auto rounded-control bg-ink p-3 font-mono text-xs leading-5 text-ink-text"
    >
      {lines.map((l) => (
        <li key={l.seq} className="grid grid-cols-[auto_auto_1fr] gap-3">
          <time dateTime={l.created_at} className="text-ink-muted tabular-nums">
            {new Date(l.created_at).toLocaleTimeString("fr-FR")}
          </time>
          <span className="w-16 text-ink-muted">{l.step}</span>
          <span
            className={cn(
              "break-all whitespace-pre-wrap",
              l.stream === "system" && "text-petrol-soft",
              l.stream === "stderr" && "text-ink-muted",
            )}
          >
            {l.line}
          </span>
        </li>
      ))}
    </ol>
  );
}

export function DeploymentPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const { data: user } = useCurrentUser();
  const canTrigger = can(user, "deployments:trigger");
  const { data: d, isPending, error } = useDeployment(id);
  const live = d ? !isTerminal(d.status) : false;
  const logs = useDeploymentLogs(id, live);
  const cancel = useCancelDeployment(id);
  const redeploy = useRedeploy(id);

  if (isPending) {
    return (
      <p role="status" className="text-muted">
        Chargement du déploiement…
      </p>
    );
  }
  if (error) {
    return (
      <>
        <PageHeader title={error instanceof ApiError && error.status === 404 ? "Déploiement introuvable" : "Erreur"} />
        <Alert>{errorMessage(error)}</Alert>
      </>
    );
  }

  return (
    <>
      <Link
        to={`/applications/${d.application_id}`}
        className="mb-4 inline-flex items-center gap-1.5 text-sm text-muted hover:text-text"
      >
        <ArrowLeft aria-hidden="true" className="size-4" />
        Application
      </Link>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <PageHeader
          title={`Déploiement ${ENVIRONMENT_LABELS[d.environment]}`}
          description={
            <>
              {TRIGGER_LABELS[d.trigger]} · branche <span className="font-mono">{d.branch || "—"}</span> · commit{" "}
              <span className="font-mono">{d.commit_sha.slice(0, 12)}</span>
              {d.commit_message && <> · {d.commit_message}</>}
              <br />
              Créé le {formatDateTime(d.queued_at)}
              {d.finished_at && <> · terminé le {formatDateTime(d.finished_at)}</>}
            </>
          }
        />
        <div className="flex items-center gap-2">
          <DeploymentStatusBadge status={d.status} />
          {canTrigger && live && (
            <Button size="sm" variant="secondary" disabled={cancel.isPending || d.cancel_requested} onClick={() => { cancel.mutate(); }}>
              {d.cancel_requested ? "Annulation demandée…" : "Annuler"}
            </Button>
          )}
          {canTrigger && d.status === "succeeded" && (
            <Button
              size="sm"
              variant="secondary"
              disabled={redeploy.isPending}
              onClick={() => {
                if (window.confirm("Redéployer cette version (même image, sans build) ?")) {
                  redeploy.mutate(undefined, { onSuccess: (n) => void navigate(`/deployments/${n.id}`) });
                }
              }}
            >
              Redéployer cette version
            </Button>
          )}
        </div>
      </div>

      <div className="space-y-6">
        {(cancel.isError || redeploy.isError) && <Alert>{errorMessage(cancel.error ?? redeploy.error)}</Alert>}
        {(d.status === "failed" || d.status === "blocked") && d.error_summary && <Alert>{d.error_summary}</Alert>}

        <Panel title="Étapes">
          <ol className="divide-y divide-line">
            {d.steps.map((s) => (
              <li key={s.name} className="flex flex-wrap items-center justify-between gap-3 py-2.5">
                <div className="flex min-w-0 items-center gap-3">
                  <StepIcon status={s.status} />
                  <div className="min-w-0">
                    <p className="font-medium">{STEP_LABELS[s.name]}</p>
                    {s.error_summary && <p className="text-sm text-muted">{s.error_summary}</p>}
                  </div>
                </div>
                <p className="text-sm text-muted">
                  {STEP_STATUS_LABELS[s.status]}
                  {duration(s) && <> · {duration(s)}</>}
                </p>
              </li>
            ))}
          </ol>
        </Panel>

        <DeploymentSecurity id={d.id} evaluated={d.security_gate !== null} />

        <Panel title="Logs">
          {logs.error ? <Alert>{errorMessage(logs.error)}</Alert> : <LogView lines={logs.lines} live={live} />}
        </Panel>

        {d.image_digest && (
          <Panel title="Image">
            <dl className="grid gap-2 text-sm sm:grid-cols-[10rem_1fr]">
              <dt className="text-muted">Tag</dt>
              <dd className="font-mono break-all">{d.image_ref || "—"}</dd>
              <dt className="text-muted">Identifiant</dt>
              <dd className="font-mono break-all">{d.image_digest}</dd>
            </dl>
          </Panel>
        )}

        {d.compose_file && (
          <Panel title="Fichier Compose généré">
            <pre className="overflow-auto rounded-control bg-paper p-3 font-mono text-xs">{d.compose_file}</pre>
          </Panel>
        )}
      </div>
    </>
  );
}
