import { useState } from "react";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge, type BadgeTone } from "@/components/ui/badge";
import { buttonVariants } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { ACTION_FILTERS, ACTION_LABELS, AUDIT_PAGE, OUTCOME_LABELS, useAuditLog, type AuditEntry } from "@/features/audit/api";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";

const OUTCOME_TONES: Record<AuditEntry["outcome"], BadgeTone> = { success: "ok", denied: "warn", failure: "fault" };

function target(e: AuditEntry): string {
  const parts = [e.resource_type && e.resource_id ? `${e.resource_type} ${e.resource_id}` : e.resource_type];
  for (const [k, v] of Object.entries(e.details)) parts.push(`${k} ${v}`);
  return parts.filter(Boolean).join(" · ");
}

/** Audit log of sensitive actions (administrators). */
export function AuditPage() {
  const [action, setAction] = useState("");
  const [page, setPage] = useState(1);
  const { data, isPending, error } = useAuditLog(action, page);
  const pages = data ? Math.max(1, Math.ceil(data.total / AUDIT_PAGE)) : 1;

  return (
    <>
      <PageHeader
        title="Journal d'audit"
        description="Chaque modification et chaque tentative de connexion : qui, quoi, quand, d'où. Les valeurs saisies ne sont jamais enregistrées."
      />
      <Panel title="Actions">
        <div className="space-y-4">
          <label className="block max-w-xs space-y-1.5 text-sm">
            <span className="font-medium">Type d'action</span>
            <Select
              value={action}
              onChange={(e) => {
                setAction(e.target.value);
                setPage(1);
              }}
            >
              {ACTION_FILTERS.map((f) => (
                <option key={f.value} value={f.value}>
                  {f.label}
                </option>
              ))}
            </Select>
          </label>
          {isPending ? (
            <p role="status" className="text-muted">
              Chargement du journal…
            </p>
          ) : error ? (
            <Alert>{errorMessage(error)}</Alert>
          ) : data.items.length === 0 ? (
            <p className="text-muted">Aucune action enregistrée.</p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <caption className="sr-only">Entrées du journal d'audit</caption>
                <thead className="text-left text-muted">
                  <tr>
                    <th className="py-1 pr-3 font-normal">Date</th>
                    <th className="py-1 pr-3 font-normal">Acteur</th>
                    <th className="py-1 pr-3 font-normal">Action</th>
                    <th className="py-1 pr-3 font-normal">Résultat</th>
                    <th className="py-1 font-normal">Origine</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {data.items.map((e) => (
                    <tr key={e.id} className="align-top">
                      <td className="py-2 pr-3 whitespace-nowrap tabular-nums">{formatDateTime(e.occurred_at)}</td>
                      <td className="py-2 pr-3">{e.actor_email || <span className="text-muted">anonyme</span>}</td>
                      <td className="py-2 pr-3">
                        <span className="font-medium">{ACTION_LABELS[e.action] ?? e.action}</span>
                        <span className="block font-mono text-xs break-all text-muted">{target(e)}</span>
                      </td>
                      <td className="py-2 pr-3">
                        <Badge tone={OUTCOME_TONES[e.outcome]}>
                          {OUTCOME_LABELS[e.outcome]} · {e.status_code}
                        </Badge>
                      </td>
                      <td className="py-2 font-mono text-xs text-muted">
                        {e.client_ip}
                        <span className="block" title="Identifiant de corrélation">
                          {e.request_id}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {data && pages > 1 && (
            <nav aria-label="Pagination du journal" className="flex items-center justify-between text-sm">
              <span className="text-muted">
                Page {page} sur {pages} · {data.total} entrées
              </span>
              <div className="flex gap-2">
                <button type="button" className={buttonVariants({ variant: "secondary", size: "sm" })} disabled={page <= 1} onClick={() => { setPage(page - 1); }}>
                  Plus récentes
                </button>
                <button type="button" className={buttonVariants({ variant: "secondary", size: "sm" })} disabled={page >= pages} onClick={() => { setPage(page + 1); }}>
                  Plus anciennes
                </button>
              </div>
            </nav>
          )}
        </div>
      </Panel>
    </>
  );
}
