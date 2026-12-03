import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { z } from "zod";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { ROLE_HINTS, ROLE_LABELS, roleSchema } from "@/features/auth/schemas";
import { applyServerErrors } from "@/lib/api/form-errors";
import { useInviteUser, type PasswordLink } from "./api";

const schema = z.object({
  email: z.string().trim().min(1, "Saisissez l'adresse e-mail.").pipe(z.email("Cette adresse e-mail n'est pas valide.")),
  role: roleSchema,
});
type Values = z.infer<typeof schema>;

/** Creates an account; the parent shows the activation link returned. */
export function InviteUserForm({ onCreated, onCancel }: { onCreated: (link: PasswordLink) => void; onCancel: () => void }) {
  const [formError, setFormError] = useState<string | null>(null);
  const mutation = useInviteUser();
  const {
    register,
    handleSubmit,
    setError,
    control,
    formState: { errors },
  } = useForm<Values>({ resolver: zodResolver(schema), defaultValues: { email: "", role: "developer" } });
  const role = useWatch({ control, name: "role" });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    try {
      onCreated(await mutation.mutateAsync(values));
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { email: "email", role: "role" }));
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-4">
      {formError && <Alert>{formError}</Alert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Adresse e-mail" error={errors.email?.message}>
          {(c) => <Input {...c} type="email" autoComplete="off" {...register("email")} />}
        </Field>
        <Field label="Rôle" error={errors.role?.message} hint={ROLE_HINTS[role]}>
          {(c) => (
            <Select {...c} {...register("role")}>
              {roleSchema.options.map((r) => (
                <option key={r} value={r}>
                  {ROLE_LABELS[r]}
                </option>
              ))}
            </Select>
          )}
        </Field>
      </div>
      <p className="text-sm text-muted">
        DeployOps crée le compte sans mot de passe et vous donne un lien d'activation, valable 72 heures, à transmettre à
        la personne : elle choisira elle-même son mot de passe.
      </p>
      <div className="flex gap-2">
        <Button type="submit" disabled={mutation.isPending}>
          {mutation.isPending ? "Création…" : "Créer le compte"}
        </Button>
        <Button type="button" variant="ghost" onClick={onCancel}>
          Annuler
        </Button>
      </div>
    </form>
  );
}
