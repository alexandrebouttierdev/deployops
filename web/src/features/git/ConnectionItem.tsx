import { useState } from "react";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDate, formatDateTime } from "@/lib/format";
import { PROVIDER_LABELS, useDeleteConnection, useReplaceToken, useVerifyConnection, type GitConnection } from "./api";

interface Props {
  connection: GitConnection;
  canManage: boolean;
}

/** One Git connection, with its state and, for administrators, its actions. */
export function ConnectionItem({ connection: c, canManage }: Props) {
  const [mode, setMode] = useState<"idle" | "renew" | "delete">("idle");
  const [token, setToken] = useState("");
  const verify = useVerifyConnection(c.id);
  const renew = useReplaceToken(c.id);
  const remove = useDeleteConnection(c.id);
  const failure = verify.error ?? renew.error ?? remove.error;

  return (
    <li className="space-y-3 py-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-medium">{c.name}</p>
          <p className="text-sm text-muted">
            {PROVIDER_LABELS[c.provider]} · <span className="font-mono">{c.account_login}</span> ·{" "}
            <span className="break-all">{c.api_url}</span>
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          {c.status === "active" ? <Badge tone="ok">Active</Badge> : <Badge tone="fault">Token refusé</Badge>}
          {c.token_expires_at && (
            <Badge tone={c.token_expiring ? "warn" : "neutral"}>Expire le {formatDate(c.token_expires_at)}</Badge>
          )}
        </div>
      </div>

      {c.last_error && <p className="text-sm text-fault">{c.last_error}</p>}
      <p className="text-xs text-muted">Dernière vérification : {formatDateTime(c.last_verified_at)}</p>

      {failure && <Alert>{errorMessage(failure)}</Alert>}

      {canManage && mode === "idle" && (
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" size="sm" disabled={verify.isPending} onClick={() => { verify.mutate(); }}>
            {verify.isPending ? "Vérification…" : "Vérifier"}
          </Button>
          <Button variant="secondary" size="sm" onClick={() => { setMode("renew"); }}>
            Renouveler le token
          </Button>
          <Button variant="ghost" size="sm" className="text-fault" onClick={() => { setMode("delete"); }}>
            Supprimer
          </Button>
        </div>
      )}

      {mode === "renew" && (
        <form
          className="space-y-3 rounded-control bg-paper p-3"
          onSubmit={(e) => {
            e.preventDefault();
            renew.mutate(token, {
              onSuccess: () => {
                setToken("");
                setMode("idle");
              },
            });
          }}
        >
          <Field label="Nouveau token" hint={`Il doit appartenir au compte ${c.account_login}.`}>
            {(ctl) => (
              <Input {...ctl} type="password" autoComplete="off" value={token} onChange={(e) => { setToken(e.target.value); }} />
            )}
          </Field>
          <div className="flex gap-2">
            <Button type="submit" size="sm" disabled={!token.trim() || renew.isPending}>
              {renew.isPending ? "Vérification…" : "Enregistrer"}
            </Button>
            <Button type="button" size="sm" variant="ghost" onClick={() => { setMode("idle"); }}>
              Annuler
            </Button>
          </div>
        </form>
      )}

      {mode === "delete" && (
        <div className="space-y-3 rounded-control border border-fault/30 bg-fault-tint p-3">
          <p className="text-sm">
            Supprimer la connexion <strong>{c.name}</strong> ? Son token sera effacé. Les applications qui l'utilisent
            doivent être supprimées d'abord.
          </p>
          <div className="flex gap-2">
            <Button size="sm" className="bg-fault hover:bg-fault/90" disabled={remove.isPending} onClick={() => { remove.mutate(); }}>
              {remove.isPending ? "Suppression…" : "Supprimer définitivement"}
            </Button>
            <Button size="sm" variant="ghost" onClick={() => { setMode("idle"); }}>
              Annuler
            </Button>
          </div>
        </div>
      )}
    </li>
  );
}
