import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { ROLE_LABELS } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { changePassword, newPasswordSchema } from "@/features/users/api";
import { applyServerErrors } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";

const schema = z
  .object({
    current_password: z.string().min(1, "Saisissez votre mot de passe actuel."),
    new_password: newPasswordSchema,
    confirm: z.string(),
  })
  .superRefine((v, ctx) => {
    if (v.new_password !== v.confirm) ctx.addIssue({ code: "custom", path: ["confirm"], message: "Les deux saisies diffèrent." });
  });
type Values = z.infer<typeof schema>;

export function AccountPage() {
  const { data: user } = useCurrentUser();
  return (
    <>
      <PageHeader title="Mon compte" description="Votre identité dans DeployOps et votre mot de passe." />
      <div className="space-y-6">
        {user && (
          <Panel title="Identité">
            <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-[max-content_1fr]">
              <dt className="text-muted">Adresse e-mail</dt>
              <dd className="break-all">{user.user.email}</dd>
              <dt className="text-muted">Rôle</dt>
              <dd>{ROLE_LABELS[user.user.role]}</dd>
              <dt className="text-muted">Session valable jusqu'au</dt>
              <dd>{formatDateTime(user.session.expires_at)}</dd>
            </dl>
          </Panel>
        )}
        <Panel title="Mot de passe">
          <ChangePasswordForm email={user?.user.email ?? ""} />
        </Panel>
      </div>
    </>
  );
}

function ChangePasswordForm({ email }: { email: string }) {
  const [formError, setFormError] = useState<string | null>(null);
  const mutation = useMutation({ mutationFn: changePassword });
  const {
    register,
    handleSubmit,
    setError,
    reset,
    formState: { errors },
  } = useForm<Values>({ resolver: zodResolver(schema), defaultValues: { current_password: "", new_password: "", confirm: "" } });

  const submit = handleSubmit(async ({ current_password, new_password }) => {
    setFormError(null);
    try {
      await mutation.mutateAsync({ current_password, new_password });
      reset();
    } catch (error) {
      setFormError(
        applyServerErrors(error, setError, { current_password: "current_password", new_password: "new_password", password: "new_password" }),
      );
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="max-w-sm space-y-4">
      {mutation.isSuccess && (
        <p role="status" className="rounded-control bg-petrol-tint px-3 py-2 text-petrol-strong">
          Mot de passe changé. Vos autres sessions ont été fermées.
        </p>
      )}
      {formError && <Alert>{formError}</Alert>}
      <input type="email" autoComplete="username" value={email} readOnly hidden />
      <Field label="Mot de passe actuel" error={errors.current_password?.message}>
        {(c) => <Input {...c} type="password" autoComplete="current-password" {...register("current_password")} />}
      </Field>
      <Field label="Nouveau mot de passe" error={errors.new_password?.message} hint="12 caractères au moins.">
        {(c) => <Input {...c} type="password" autoComplete="new-password" {...register("new_password")} />}
      </Field>
      <Field label="Confirmation" error={errors.confirm?.message}>
        {(c) => <Input {...c} type="password" autoComplete="new-password" {...register("confirm")} />}
      </Field>
      <Button type="submit" disabled={mutation.isPending}>
        {mutation.isPending ? "Enregistrement…" : "Changer le mot de passe"}
      </Button>
    </form>
  );
}
