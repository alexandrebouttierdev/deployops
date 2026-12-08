import { useState } from "react";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field } from "@/components/ui/field";
import { Select } from "@/components/ui/select";
import { useBranches } from "@/features/git/api";
import { errorMessage } from "@/lib/api/form-errors";
import {
  ENVIRONMENT_LABELS,
  environmentSchema,
  useDeleteEnvironment,
  usePutEnvironment,
  type Application,
  type EnvironmentName,
} from "./api";

interface Props {
  app: Application;
  canWrite: boolean;
}

/** Environments of an application: tracked branch and automatic deployment. */
export function EnvironmentsPanel({ app, canWrite }: Props) {
  const [editing, setEditing] = useState<EnvironmentName | null>(null);
  const missing = environmentSchema.options.filter((e) => !app.environments.some((x) => x.environment === e));
  const remove = useDeleteEnvironment(app.id);

  return (
    <Panel title="Environnements">
      {remove.isError && (
        <div className="mb-3">
          <Alert>{errorMessage(remove.error)}</Alert>
        </div>
      )}
      <ul className="divide-y divide-line">
        {app.environments.map((env) =>
          editing === env.environment ? (
            <li key={env.environment} className="py-3">
              <EnvironmentForm app={app} env={env.environment} initial={env} onDone={() => { setEditing(null); }} />
            </li>
          ) : (
            <li key={env.environment} className="flex flex-wrap items-center justify-between gap-3 py-3">
              <div className="min-w-0">
                <p className="font-medium">{ENVIRONMENT_LABELS[env.environment]}</p>
                <p className="text-sm text-muted">
                  Branche <span className="font-mono">{env.branch}</span> · projet Compose{" "}
                  <span className="font-mono">{env.compose_project}</span>
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone={env.auto_deploy ? "ok" : "neutral"}>{env.auto_deploy ? "Déploiement automatique" : "Déploiement manuel"}</Badge>
                {canWrite && (
                  <>
                    <Button size="sm" variant="secondary" onClick={() => { setEditing(env.environment); }}>
                      Modifier
                    </Button>
                    {app.environments.length > 1 && (
                      <Button
                        size="sm"
                        variant="ghost"
                        className="text-fault"
                        disabled={remove.isPending}
                        aria-label={`Retirer l'environnement ${ENVIRONMENT_LABELS[env.environment]}`}
                        onClick={() => {
                          if (window.confirm(`Retirer ${ENVIRONMENT_LABELS[env.environment]} et ses variables ?`)) {
                            remove.mutate(env.environment);
                          }
                        }}
                      >
                        Retirer
                      </Button>
                    )}
                  </>
                )}
              </div>
            </li>
          ),
        )}
        {canWrite &&
          missing.map((env) =>
            editing === env ? (
              <li key={env} className="py-3">
                <EnvironmentForm app={app} env={env} onDone={() => { setEditing(null); }} />
              </li>
            ) : (
              <li key={env} className="flex items-center justify-between gap-3 py-3">
                <p className="text-muted">{ENVIRONMENT_LABELS[env]} — non configuré</p>
                <Button size="sm" variant="secondary" onClick={() => { setEditing(env); }}>
                  Ajouter
                </Button>
              </li>
            ),
          )}
      </ul>
    </Panel>
  );
}

function EnvironmentForm({
  app,
  env,
  initial,
  onDone,
}: {
  app: Application;
  env: EnvironmentName;
  initial?: { branch: string; auto_deploy: boolean };
  onDone: () => void;
}) {
  const branches = useBranches(app.repository.git_connection_id, app.repository.external_id);
  const branchOptions = branches.data?.pages.flatMap((page) => page.items) ?? [];
  const [branch, setBranch] = useState(initial?.branch ?? app.repository.default_branch);
  const [autoDeploy, setAutoDeploy] = useState(initial?.auto_deploy ?? false);
  const put = usePutEnvironment(app.id);

  return (
    <form
      className="space-y-3 rounded-control bg-paper p-3"
      onSubmit={(e) => {
        e.preventDefault();
        put.mutate({ environment: env, branch, auto_deploy: autoDeploy }, { onSuccess: onDone });
      }}
    >
      <p className="font-medium">{ENVIRONMENT_LABELS[env]}</p>
      {put.isError && <Alert>{errorMessage(put.error)}</Alert>}
      <div className="grid items-end gap-3 sm:grid-cols-[1fr_auto]">
        <Field label="Branche suivie" hint={branches.isPending ? "Chargement des branches…" : undefined}>
          {(c) => (
            <Select {...c} value={branch} onChange={(e) => { setBranch(e.target.value); }}>
              {!branchOptions.some((b) => b.name === branch) && <option value={branch}>{branch}</option>}
              {branchOptions.map((b) => (
                <option key={b.name} value={b.name}>
                  {b.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <label className="flex h-10 items-center gap-2 text-sm">
          <Checkbox checked={autoDeploy} onChange={(e) => { setAutoDeploy(e.target.checked); }} />
          Déployer à chaque push
        </label>
      </div>
      {branches.hasNextPage && (
        <Button type="button" size="sm" variant="ghost" disabled={branches.isFetching} onClick={() => void branches.fetchNextPage()}>
          Charger plus de branches
        </Button>
      )}
      {branches.isError && <p role="alert" className="text-sm text-fault">{branches.error.message}</p>}
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={put.isPending}>
          {put.isPending ? "Vérification de la branche…" : "Enregistrer"}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onDone}>
          Annuler
        </Button>
      </div>
    </form>
  );
}
