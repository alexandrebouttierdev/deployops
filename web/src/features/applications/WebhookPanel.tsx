import { Copy } from "lucide-react";
import { useState } from "react";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import { ENVIRONMENT_LABELS, useRotateWebhookSecret, useWebhook, type Application, type WebhookSecret } from "./api";

const HELP = {
  github: "Dans le dépôt GitHub : Settings → Webhooks → Add webhook. Content type : application/json, événement « Just the push event ».",
  gitlab: "Dans le projet GitLab : Settings → Webhooks. Cochez « Push events » et collez le secret dans « Secret token ».",
} as const;

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <Button
      type="button"
      size="sm"
      variant="secondary"
      aria-label={label}
      onClick={() => {
        void navigator.clipboard.writeText(value).then(() => { setCopied(true); });
      }}
    >
      <Copy aria-hidden="true" />
      {copied ? "Copié" : "Copier"}
    </Button>
  );
}

/** Webhook URL, one-time secret and latest deliveries. */
export function WebhookPanel({ app, canWrite }: { app: Application; canWrite: boolean }) {
  const { data, isPending, error } = useWebhook(app.id);
  const rotate = useRotateWebhookSecret(app.id);
  const [secret, setSecret] = useState<WebhookSecret | null>(null);

  if (isPending) return <Panel title="Webhook"><p role="status" className="text-muted">Chargement du webhook…</p></Panel>;
  if (error) return <Panel title="Webhook"><Alert>{errorMessage(error)}</Alert></Panel>;

  const url = data.url ?? `${window.location.origin}${data.path}`;
  const autoDeploy = app.environments.filter((e) => e.auto_deploy);

  return (
    <Panel title="Webhook" aside={<Badge tone={data.configured ? "ok" : "neutral"}>{data.configured ? "Configuré" : "Non configuré"}</Badge>}>
      <div className="space-y-4">
        <p className="text-sm text-muted">
          {autoDeploy.length > 0
            ? `Un push déclenche le déploiement de : ${autoDeploy.map((e) => `${ENVIRONMENT_LABELS[e.environment]} (${e.branch})`).join(", ")}.`
            : "Aucun environnement n'est en déploiement automatique : les push seront reçus puis ignorés."}
        </p>
        <div className="space-y-1.5">
          <p className="text-sm font-medium">URL du webhook</p>
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 rounded-control border border-line bg-paper px-3 py-2 text-sm break-all">{url}</code>
            <CopyButton value={url} label="Copier l'URL du webhook" />
          </div>
          <p className="text-sm text-muted">{HELP[data.provider]}</p>
        </div>

        {secret && (
          <Alert tone="warn">
            <p className="mb-2 font-medium">Copiez ce secret maintenant : il ne sera plus affiché.</p>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 rounded-control bg-surface px-3 py-2 break-all text-text">{secret.secret}</code>
              <CopyButton value={secret.secret} label="Copier le secret du webhook" />
            </div>
          </Alert>
        )}
        {rotate.isError && <Alert>{errorMessage(rotate.error)}</Alert>}
        {canWrite && (
          <Button
            variant="secondary"
            size="sm"
            disabled={rotate.isPending}
            onClick={() => {
              if (data.configured && !window.confirm("Le secret actuel cessera de fonctionner immédiatement. Continuer ?")) return;
              rotate.mutate(undefined, { onSuccess: setSecret });
            }}
          >
            {data.configured ? "Générer un nouveau secret" : "Générer le secret"}
          </Button>
        )}

        <div>
          <p className="mb-2 text-sm font-medium">Dernières livraisons</p>
          {data.deliveries.length === 0 ? (
            <p className="text-sm text-muted">Aucune livraison reçue.</p>
          ) : (
            <ul className="divide-y divide-line text-sm">
              {data.deliveries.map((d) => (
                <li key={d.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
                  <div className="min-w-0">
                    <p>
                      {formatDateTime(d.received_at)} · {d.event}
                      {d.branch && (
                        <>
                          {" "}
                          sur <span className="font-mono">{d.branch}</span>
                        </>
                      )}
                      {d.commit_sha && <span className="font-mono text-muted"> {d.commit_sha.slice(0, 7)}</span>}
                    </p>
                    {d.reason && <p className="text-muted">{d.reason}</p>}
                  </div>
                  <Badge tone={d.status === "accepted" ? "ok" : "neutral"}>
                    {d.status === "accepted"
                      ? `Déploiement : ${d.environments.map((e) => ENVIRONMENT_LABELS[e]).join(", ")}`
                      : "Ignorée"}
                  </Badge>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </Panel>
  );
}
