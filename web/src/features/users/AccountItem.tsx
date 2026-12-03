import { useState } from "react";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Select } from "@/components/ui/select";
import { ROLE_LABELS, roleSchema, type Role } from "@/features/auth/schemas";
import { errorMessage } from "@/lib/api/form-errors";
import { formatDate, formatDateTime } from "@/lib/format";
import { useDeleteUser, useIssueLink, useUpdateAccess, type Account, type PasswordLink } from "./api";

interface Props {
  account: Account;
  /** The signed-in administrator: no action on one's own account. */
  isSelf: boolean;
  onLink: (link: PasswordLink) => void;
}

function State({ account: a }: { account: Account }) {
  if (a.disabled) return <Badge tone="fault">Désactivé</Badge>;
  if (a.activated) return <Badge tone="ok">Actif</Badge>;
  const expired = a.link_expires_at === null || a.link_expired;
  return <Badge tone="warn">{expired ? "Lien d'activation expiré" : "En attente d'activation"}</Badge>;
}

/** One account, with its state and the administrator's actions. */
export function AccountItem({ account: a, isSelf, onLink }: Props) {
  const [mode, setMode] = useState<"idle" | "role" | "delete">("idle");
  const [role, setRole] = useState<Role>(a.role);
  const access = useUpdateAccess(a.id);
  const link = useIssueLink(a.id);
  const remove = useDeleteUser(a.id);
  const failure = access.error ?? link.error ?? remove.error;

  return (
    <li className="space-y-3 py-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-medium break-all">
            {a.email}
            {isSelf && <span className="font-normal text-muted"> (vous)</span>}
          </p>
          <p className="text-sm text-muted">
            {ROLE_LABELS[a.role]} · créé le {formatDate(a.created_at)}
            {a.link_expires_at &&
              !a.link_expired &&
              ` · lien ${a.activated ? "de réinitialisation" : "d'activation"} valable jusqu'au ${formatDateTime(a.link_expires_at)}`}
          </p>
        </div>
        <State account={a} />
      </div>

      {failure && <Alert>{errorMessage(failure)}</Alert>}

      {!isSelf && mode === "idle" && (
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" size="sm" onClick={() => { setRole(a.role); setMode("role"); }}>
            Changer le rôle
          </Button>
          {!a.disabled && (
            <Button
              variant="secondary"
              size="sm"
              disabled={link.isPending}
              onClick={() => {
                link.mutate(undefined, { onSuccess: onLink });
              }}
            >
              {a.activated ? "Lien de réinitialisation" : "Nouveau lien d'activation"}
            </Button>
          )}
          <Button
            variant="secondary"
            size="sm"
            disabled={access.isPending}
            onClick={() => {
              access.mutate({ disabled: !a.disabled });
            }}
          >
            {a.disabled ? "Réactiver" : "Désactiver"}
          </Button>
          <Button variant="ghost" size="sm" className="text-fault" onClick={() => { setMode("delete"); }}>
            Supprimer
          </Button>
        </div>
      )}

      {mode === "role" && (
        <form
          className="flex flex-wrap items-end gap-3 rounded-control bg-paper p-3"
          onSubmit={(e) => {
            e.preventDefault();
            access.mutate({ role }, { onSuccess: () => { setMode("idle"); } });
          }}
        >
          <div className="min-w-48">
            <Field label={`Rôle de ${a.email}`}>
              {(c) => (
                <Select {...c} value={role} onChange={(e) => { setRole(roleSchema.parse(e.target.value)); }}>
                  {roleSchema.options.map((r) => (
                    <option key={r} value={r}>
                      {ROLE_LABELS[r]}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </div>
          <div className="flex gap-2">
            <Button type="submit" size="sm" disabled={role === a.role || access.isPending}>
              {access.isPending ? "Enregistrement…" : "Enregistrer"}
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
            Supprimer le compte <strong>{a.email}</strong> ? Ses sessions prennent fin ; ses actions passées restent au
            journal d'audit. Pour suspendre l'accès sans supprimer, désactivez plutôt le compte.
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
