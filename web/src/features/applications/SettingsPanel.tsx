import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useNavigate } from "react-router";
import { z } from "zod";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { useDeleteApplication, useUpdateApplication, type Application } from "./api";

const schema = z.object({
  name: z.string().trim().min(1, "Donnez un nom à l'application.").max(100),
  description: z.string().trim().max(500, "500 caractères au plus."),
  build_context: z.string().trim(),
  dockerfile_path: z.string().trim(),
  container_port: z.coerce.number<string>().int().min(1, "Port entre 1 et 65535.").max(65535, "Port entre 1 et 65535."),
  health_check_path: z.string().trim(),
});
type Input = z.input<typeof schema>;
type Output = z.output<typeof schema>;

/** Editable configuration of an application. */
export function SettingsPanel({ app, canWrite }: { app: Application; canWrite: boolean }) {
  const update = useUpdateApplication(app.id);
  const [formError, setFormError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors, isDirty },
    reset,
  } = useForm<Input, unknown, Output>({
    resolver: zodResolver(schema),
    values: {
      name: app.name,
      description: app.description,
      build_context: app.build_context,
      dockerfile_path: app.dockerfile_path,
      container_port: String(app.container_port),
      health_check_path: app.health_check_path,
    },
  });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    setSaved(false);
    try {
      const updated = await update.mutateAsync(values);
      reset({ ...values, container_port: String(updated.container_port) });
      setSaved(true);
    } catch (error) {
      setFormError(
        applyServerErrors(error, setError, {
          name: "name",
          description: "description",
          build_context: "build_context",
          dockerfile_path: "dockerfile_path",
          container_port: "container_port",
          health_check_path: "health_check_path",
        }),
      );
    }
  });

  return (
    <Panel title="Configuration">
      <form noValidate onSubmit={(e) => void submit(e)} className="space-y-4">
        {formError && <Alert>{formError}</Alert>}
        {saved && <Alert tone="ok">Configuration enregistrée.</Alert>}
        <fieldset disabled={!canWrite} className="grid gap-4 sm:grid-cols-2">
          <Field label="Nom" error={errors.name?.message}>
            {(c) => <Input {...c} {...register("name")} />}
          </Field>
          <Field label="Description" error={errors.description?.message}>
            {(c) => <Input {...c} {...register("description")} />}
          </Field>
          <Field label="Contexte de build" error={errors.build_context?.message}>
            {(c) => <Input {...c} className="font-mono" {...register("build_context")} />}
          </Field>
          <Field label="Dockerfile" error={errors.dockerfile_path?.message}>
            {(c) => <Input {...c} className="font-mono" {...register("dockerfile_path")} />}
          </Field>
          <Field label="Port du conteneur" error={errors.container_port?.message}>
            {(c) => <Input {...c} inputMode="numeric" {...register("container_port")} />}
          </Field>
          <Field label="Chemin de vérification de santé" error={errors.health_check_path?.message}>
            {(c) => <Input {...c} className="font-mono" placeholder="/health" {...register("health_check_path")} />}
          </Field>
        </fieldset>
        {canWrite && (
          <Button type="submit" size="sm" disabled={!isDirty || update.isPending}>
            {update.isPending ? "Enregistrement…" : "Enregistrer"}
          </Button>
        )}
      </form>
    </Panel>
  );
}

/** Deletion, confirmed by typing the slug. */
export function DeleteApplication({ app }: { app: Application }) {
  const remove = useDeleteApplication(app.id);
  const navigate = useNavigate();
  const [confirm, setConfirm] = useState("");

  return (
    <Panel title="Supprimer l'application" className="border-fault/30">
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          remove.mutate(undefined, { onSuccess: () => void navigate("/applications", { replace: true }) });
        }}
      >
        <p className="text-sm text-muted">
          Supprime la configuration, les environnements, les variables et l'historique des webhooks. Cette action est
          définitive.
        </p>
        {remove.isError && <Alert>{errorMessage(remove.error)}</Alert>}
        <Field label={`Saisissez ${app.slug} pour confirmer`}>
          {(c) => <Input {...c} className="max-w-xs font-mono" value={confirm} onChange={(e) => { setConfirm(e.target.value); }} />}
        </Field>
        <Button type="submit" size="sm" className="bg-fault hover:bg-fault/90" disabled={confirm !== app.slug || remove.isPending}>
          {remove.isPending ? "Suppression…" : "Supprimer définitivement"}
        </Button>
      </form>
    </Panel>
  );
}
