import { zodResolver } from "@hookform/resolvers/zod";
import { KeyRound } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { cn } from "@/lib/utils";
import { ENVIRONMENT_LABELS, useDeleteVariable, useSetVariable, useVariables, type Application, type EnvironmentName } from "./api";

const schema = z.object({
  key: z
    .string()
    .trim()
    .regex(/^[A-Za-z_][A-Za-z0-9_]{0,127}$/, "Lettres, chiffres et _, sans commencer par un chiffre.")
    .refine((k) => !k.toUpperCase().startsWith("DEPLOYOPS_"), "Le préfixe DEPLOYOPS_ est réservé."),
  value: z.string().max(32768, "32 Kio au plus."),
  is_secret: z.boolean(),
});
type Values = z.infer<typeof schema>;

/** Environment variables, one tab per environment. Secrets are write-only. */
export function VariablesPanel({ app, canWrite }: { app: Application; canWrite: boolean }) {
  const envs = app.environments.map((e) => e.environment);
  const [selected, setSelected] = useState<EnvironmentName>(envs.includes("production") ? "production" : (envs[0] ?? "production"));
  const env = envs.includes(selected) ? selected : (envs[0] ?? "production");

  return (
    <Panel title="Variables d'environnement">
      <div role="tablist" aria-label="Environnement" className="mb-4 flex flex-wrap gap-1 border-b border-line">
        {envs.map((e) => (
          <button
            key={e}
            role="tab"
            type="button"
            aria-selected={e === env}
            onClick={() => { setSelected(e); }}
            className={cn(
              "-mb-px border-b-2 px-3 py-2 text-sm font-medium",
              e === env ? "border-petrol text-petrol-strong" : "border-transparent text-muted hover:text-text",
            )}
          >
            {ENVIRONMENT_LABELS[e]}
          </button>
        ))}
      </div>
      <div role="tabpanel">
        <VariablesList key={env} app={app} env={env} canWrite={canWrite} />
      </div>
    </Panel>
  );
}

function VariablesList({ app, env, canWrite }: { app: Application; env: EnvironmentName; canWrite: boolean }) {
  const { data, isPending, error } = useVariables(app.id, env);
  const remove = useDeleteVariable(app.id, env);
  const [editing, setEditing] = useState<{ key: string; is_secret: boolean; value: string } | null>(null);

  if (isPending) return <p role="status" className="text-muted">Chargement des variables…</p>;
  if (error) return <Alert>{errorMessage(error)}</Alert>;

  return (
    <div className="space-y-4">
      {data.length === 0 ? (
        <p className="text-muted">Aucune variable pour {ENVIRONMENT_LABELS[env]}.</p>
      ) : (
        <ul className="divide-y divide-line">
          {data.map((v) => (
            <li key={v.key} className="flex flex-wrap items-center justify-between gap-3 py-2.5">
              <div className="min-w-0">
                <p className="font-mono text-sm font-medium">{v.key}</p>
                {v.is_secret ? (
                  <p className="text-sm text-muted">Valeur masquée</p>
                ) : (
                  <p className="font-mono text-sm break-all text-muted">{v.value === "" ? "(vide)" : v.value}</p>
                )}
              </div>
              <div className="flex items-center gap-2">
                {v.is_secret && (
                  <Badge tone="neutral">
                    <KeyRound aria-hidden="true" className="size-3.5" />
                    Secret
                  </Badge>
                )}
                {canWrite && (
                  <>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => { setEditing({ key: v.key, is_secret: v.is_secret, value: v.is_secret ? "" : (v.value ?? "") }); }}
                    >
                      {v.is_secret ? "Remplacer" : "Modifier"}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="text-fault"
                      aria-label={`Supprimer ${v.key}`}
                      disabled={remove.isPending}
                      onClick={() => {
                        if (window.confirm(`Supprimer la variable ${v.key} ?`)) remove.mutate(v.key);
                      }}
                    >
                      Supprimer
                    </Button>
                  </>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
      {remove.isError && <Alert>{errorMessage(remove.error)}</Alert>}
      {canWrite && (
        <VariableForm
          key={editing?.key ?? "new"}
          app={app}
          env={env}
          initial={editing}
          onDone={() => { setEditing(null); }}
        />
      )}
    </div>
  );
}

function VariableForm({
  app,
  env,
  initial,
  onDone,
}: {
  app: Application;
  env: EnvironmentName;
  initial: { key: string; is_secret: boolean; value: string } | null;
  onDone: () => void;
}) {
  const set = useSetVariable(app.id, env);
  const [formError, setFormError] = useState<string | null>(null);
  const [saved, setSaved] = useState<string | null>(null);
  const {
    register,
    handleSubmit,
    reset,
    setError,
    formState: { errors },
  } = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: initial ?? { key: "", value: "", is_secret: false },
  });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    setSaved(null);
    try {
      await set.mutateAsync(values);
      setSaved(values.is_secret ? `${values.key} enregistrée. Sa valeur ne sera plus affichée.` : `${values.key} enregistrée.`);
      reset({ key: "", value: "", is_secret: false });
      onDone();
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { key: "key", value: "value" }));
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-3 rounded-control bg-paper p-3">
      <p className="font-medium">{initial ? `Modifier ${initial.key}` : "Ajouter une variable"}</p>
      {formError && <Alert>{formError}</Alert>}
      {saved && <Alert tone="ok">{saved}</Alert>}
      <div className="grid gap-3 sm:grid-cols-[minmax(10rem,16rem)_1fr]">
        <Field label="Nom" error={errors.key?.message}>
          {(c) => <Input {...c} className="font-mono" readOnly={Boolean(initial)} placeholder="DATABASE_URL" {...register("key")} />}
        </Field>
        <Field
          label="Valeur"
          error={errors.value?.message}
          hint={initial?.is_secret ? "Saisissez la nouvelle valeur : l'ancienne n'est jamais affichée." : undefined}
        >
          {(c) => <Input {...c} className="font-mono" autoComplete="off" spellCheck={false} {...register("value")} />}
        </Field>
      </div>
      <label className="flex items-center gap-2 text-sm">
        <Checkbox {...register("is_secret")} />
        Secret : chiffrée, jamais réaffichée
      </label>
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={set.isPending}>
          {set.isPending ? "Enregistrement…" : "Enregistrer"}
        </Button>
        {initial && (
          <Button type="button" size="sm" variant="ghost" onClick={onDone}>
            Annuler
          </Button>
        )}
      </div>
    </form>
  );
}
