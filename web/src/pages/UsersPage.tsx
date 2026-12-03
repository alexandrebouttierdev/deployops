import { Plus, Users } from "lucide-react";
import { useState } from "react";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { can } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { AccountItem } from "@/features/users/AccountItem";
import { useAccounts, type PasswordLink } from "@/features/users/api";
import { InviteUserForm } from "@/features/users/InviteUserForm";
import { LinkNotice } from "@/features/users/LinkNotice";
import { errorMessage } from "@/lib/api/form-errors";

export function UsersPage() {
  const { data: user } = useCurrentUser();
  const allowed = can(user, "users:manage");
  const [inviting, setInviting] = useState(false);
  const [link, setLink] = useState<PasswordLink | null>(null);

  return (
    <>
      <PageHeader
        title="Utilisateurs"
        description="Les comptes qui accèdent à cette console et leur rôle. Chacun choisit son mot de passe avec un lien à usage unique ; personne d'autre ne le connaît."
      />
      {allowed ? (
        <div className="space-y-6">
          {link && (
            <LinkNotice
              link={link}
              onClose={() => {
                setLink(null);
              }}
            />
          )}
          {inviting && (
            <Panel title="Nouvel utilisateur">
              <InviteUserForm
                onCreated={(l) => {
                  setInviting(false);
                  setLink(l);
                }}
                onCancel={() => {
                  setInviting(false);
                }}
              />
            </Panel>
          )}
          <AccountsPanel
            selfId={user?.user.id}
            onInvite={
              inviting
                ? undefined
                : () => {
                    setLink(null);
                    setInviting(true);
                  }
            }
            onLink={setLink}
          />
        </div>
      ) : (
        <Alert>Seuls les administrateurs gèrent les utilisateurs.</Alert>
      )}
    </>
  );
}

function AccountsPanel({
  selfId,
  onInvite,
  onLink,
}: {
  selfId: string | undefined;
  onInvite: (() => void) | undefined;
  onLink: (link: PasswordLink) => void;
}) {
  const { data, isPending, error } = useAccounts();
  return (
    <Panel
      title="Comptes"
      aside={
        onInvite && (
          <Button size="sm" onClick={onInvite}>
            <Plus aria-hidden="true" />
            Inviter un utilisateur
          </Button>
        )
      }
    >
      {isPending ? (
        <p role="status" className="py-2 text-muted">
          Chargement des comptes…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : (
        <>
          <ul className="divide-y divide-line">
            {data.map((a) => (
              <AccountItem key={a.id} account={a} isSelf={a.id === selfId} onLink={onLink} />
            ))}
          </ul>
          {data.length <= 1 && (
            <div className="flex flex-col items-start gap-2 border-t border-line pt-4">
              <Users aria-hidden="true" className="size-6 text-petrol" />
              <p className="max-w-[60ch] text-muted">
                Invitez vos collègues : développeurs pour gérer les applications et déployer, lecteurs pour consulter.
              </p>
            </div>
          )}
        </>
      )}
    </Panel>
  );
}
