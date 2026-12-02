import { GitBranch, Plus } from "lucide-react";
import { useState } from "react";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { can } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { useGitConnections } from "@/features/git/api";
import { ConnectionItem } from "@/features/git/ConnectionItem";
import { CreateConnectionForm } from "@/features/git/CreateConnectionForm";
import { errorMessage } from "@/lib/api/form-errors";

export function GitConnectionsPage() {
  const { data: user } = useCurrentUser();
  const canManage = can(user, "git_connections:manage");
  const { data, isPending, error } = useGitConnections();
  const [creating, setCreating] = useState(false);

  return (
    <>
      <PageHeader
        title="Connexions Git"
        description="Les comptes GitHub et GitLab dont DeployOps peut lire les dépôts. Les tokens sont chiffrés et ne sont jamais réaffichés."
      />
      <div className="space-y-6">
        {creating && (
          <Panel title="Nouvelle connexion">
            <CreateConnectionForm onDone={() => { setCreating(false); }} />
          </Panel>
        )}
        <Panel
          title="Comptes connectés"
          aside={
            canManage && !creating ? (
              <Button size="sm" onClick={() => { setCreating(true); }}>
                <Plus aria-hidden="true" />
                Connecter un compte
              </Button>
            ) : undefined
          }
        >
          {isPending ? (
            <p role="status" className="py-2 text-muted">
              Chargement des connexions…
            </p>
          ) : error ? (
            <Alert>{errorMessage(error)}</Alert>
          ) : data.length === 0 ? (
            <div className="flex flex-col items-start gap-2 py-4">
              <GitBranch aria-hidden="true" className="size-6 text-petrol" />
              <p className="font-medium">Aucun compte connecté</p>
              <p className="max-w-[60ch] text-muted">
                {canManage
                  ? "Connectez un compte GitHub ou GitLab avec un token d'accès en lecture pour créer des applications."
                  : "Un administrateur doit connecter un compte GitHub ou GitLab."}
              </p>
            </div>
          ) : (
            <ul className="divide-y divide-line">
              {data.map((c) => (
                <ConnectionItem key={c.id} connection={c} canManage={canManage} />
              ))}
            </ul>
          )}
        </Panel>
      </div>
    </>
  );
}
