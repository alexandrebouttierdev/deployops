import { Download, ExternalLink } from "lucide-react";
import { useState } from "react";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge, type BadgeTone } from "@/components/ui/badge";
import { buttonVariants } from "@/components/ui/button";
import { errorMessage } from "@/lib/api/form-errors";
import { cn } from "@/lib/utils";
import {
  CATEGORY_LABELS,
  FINDINGS_PAGE,
  GATE_LABELS,
  SCANNER_LABELS,
  SEVERITIES,
  SEVERITY_LABELS,
  sbomUrl,
  useFindings,
  useSecurityReport,
  type GateStatus,
  type ScanSummary,
  type SecurityPolicy,
  type Severity,
} from "./api";

const GATE_TONES: Record<GateStatus, BadgeTone> = { passed: "ok", warning: "warn", failed: "fault" };
const SEVERITY_TONES: Record<Severity, BadgeTone> = { critical: "fault", high: "fault", medium: "warn", low: "neutral", info: "neutral" };

function policySummary(p: SecurityPolicy): string {
  const limits = SEVERITIES.filter((s) => p.max_findings[s] !== undefined).map(
    (s) => `${SEVERITY_LABELS[s].toLowerCase()} ≤ ${String(p.max_findings[s])}`,
  );
  return [
    p.mode === "enforce" ? "bloquante" : "informative",
    limits.length > 0 ? `seuils : ${limits.join(", ")}` : "aucun seuil",
    p.block_on_secrets ? "secrets bloquants" : "secrets signalés",
    p.required_scanners.length > 0 ? `requis : ${p.required_scanners.join(", ")}` : null,
  ]
    .filter(Boolean)
    .join(" · ");
}

function duration(s: ScanSummary): string {
  const ms = new Date(s.finished_at).getTime() - new Date(s.started_at).getTime();
  return ms < 1000 ? "< 1 s" : `${String(Math.round(ms / 1000))} s`;
}

/** Security report of a deployment: gate, scanners, findings, SBOM (§15.4). */
export function DeploymentSecurity({ id, evaluated }: { id: string; evaluated: boolean }) {
  const { data, error, isPending } = useSecurityReport(id, evaluated);
  if (!evaluated) return null;
  return (
    <Panel title="Sécurité">
      {isPending ? (
        <p role="status" className="text-muted">
          Chargement du rapport de sécurité…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : (
        <div className="space-y-5">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 space-y-1">
              {data.gate.status !== "" && <Badge tone={GATE_TONES[data.gate.status]}>{GATE_LABELS[data.gate.status]}</Badge>}
              <p className="text-sm">{data.gate.summary}</p>
              {data.gate.policy && <p className="text-sm text-muted">Politique appliquée : {policySummary(data.gate.policy)}</p>}
            </div>
            {data.has_sbom && (
              <a href={sbomUrl(id)} download className={buttonVariants({ variant: "secondary", size: "sm" })}>
                <Download aria-hidden="true" />
                SBOM (CycloneDX)
              </a>
            )}
          </div>

          {data.scans.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <caption className="sr-only">Résultats par scanner</caption>
                <thead className="text-left text-muted">
                  <tr>
                    <th className="py-1 pr-3 font-normal">Scanner</th>
                    <th className="py-1 pr-3 font-normal">Résultat</th>
                    <th className="py-1 font-normal">Durée</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {data.scans.map((s) => (
                    <tr key={s.scanner} className="align-top">
                      <td className="py-2 pr-3">
                        <span className="font-medium">{SCANNER_LABELS[s.scanner].name}</span>{" "}
                        {s.version && <span className="font-mono text-xs text-muted">{s.version}</span>}
                        <span className="block text-muted">{SCANNER_LABELS[s.scanner].role}</span>
                      </td>
                      <td className="py-2 pr-3">
                        {s.status === "failed" ? (
                          <span className="text-fault">Échec : {s.error}</span>
                        ) : s.scanner === "syft" ? (
                          `${String(s.components)} composants`
                        ) : SEVERITIES.every((sev) => !s.counts[sev]) ? (
                          "Aucun constat"
                        ) : (
                          <span className="flex flex-wrap gap-1">
                            {SEVERITIES.filter((sev) => s.counts[sev]).map((sev) => (
                              <Badge key={sev} tone={SEVERITY_TONES[sev]}>
                                {String(s.counts[sev])} {SEVERITY_LABELS[sev].toLowerCase()}
                              </Badge>
                            ))}
                          </span>
                        )}
                      </td>
                      <td className="py-2 tabular-nums text-muted">{duration(s)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          <Findings id={id} />
        </div>
      )}
    </Panel>
  );
}

function Findings({ id }: { id: string }) {
  const [severity, setSeverity] = useState<Severity | "">("");
  const [page, setPage] = useState(1);
  const { data, error, isPending } = useFindings(id, severity, page, true);
  const pages = data ? Math.max(1, Math.ceil(data.total / FINDINGS_PAGE)) : 1;

  return (
    <section aria-label="Constats" className="space-y-3">
      <div role="group" aria-label="Filtrer par sévérité" className="flex flex-wrap gap-1">
        {(["", ...SEVERITIES] as const).map((value) => (
          <button
            key={value || "all"}
            type="button"
            aria-pressed={severity === value}
            onClick={() => {
              setSeverity(value);
              setPage(1);
            }}
            className={cn(
              "rounded-full px-3 py-1 text-sm",
              severity === value ? "bg-petrol-tint font-medium text-petrol-strong" : "text-muted hover:bg-paper",
            )}
          >
            {value ? SEVERITY_LABELS[value] : "Tous les constats"}
          </button>
        ))}
      </div>
      {isPending ? (
        <p role="status" className="text-muted">
          Chargement des constats…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : data.items.length === 0 ? (
        <p className="text-sm text-muted">Aucun constat{severity ? " de cette sévérité" : ""}.</p>
      ) : (
        <ul className="divide-y divide-line">
          {data.items.map((f, i) => (
            <li key={`${f.scanner}-${f.rule_id}-${f.location}-${f.component}-${String(i)}`} className="space-y-1 py-2.5">
              <p className="flex flex-wrap items-center gap-2">
                <Badge tone={SEVERITY_TONES[f.severity]}>{SEVERITY_LABELS[f.severity]}</Badge>
                {f.reference ? (
                  <a href={f.reference} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 font-mono text-sm underline">
                    {f.rule_id}
                    <ExternalLink aria-hidden="true" className="size-3.5" />
                  </a>
                ) : (
                  <span className="font-mono text-sm">{f.rule_id}</span>
                )}
                <span className="text-sm text-muted">
                  {CATEGORY_LABELS[f.category]} · {SCANNER_LABELS[f.scanner].name}
                </span>
              </p>
              {f.title && <p className="text-sm">{f.title}</p>}
              <p className="font-mono text-xs break-all text-muted">
                {[
                  f.component && `${f.component}${f.version ? `@${f.version}` : ""}${f.fixed_version ? ` → ${f.fixed_version}` : ""}`,
                  f.location,
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </p>
            </li>
          ))}
        </ul>
      )}
      {data && pages > 1 && (
        <nav aria-label="Pagination des constats" className="flex items-center justify-between text-sm">
          <span className="text-muted">
            Page {page} sur {pages} · {data.total} constats
          </span>
          <div className="flex gap-2">
            <button type="button" className={buttonVariants({ variant: "secondary", size: "sm" })} disabled={page <= 1} onClick={() => { setPage(page - 1); }}>
              Précédents
            </button>
            <button type="button" className={buttonVariants({ variant: "secondary", size: "sm" })} disabled={page >= pages} onClick={() => { setPage(page + 1); }}>
              Suivants
            </button>
          </div>
        </nav>
      )}
    </section>
  );
}
