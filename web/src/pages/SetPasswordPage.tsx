import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useForm } from "react-hook-form";
import { Link } from "react-router";
import { z } from "zod";
import { Wordmark } from "@/components/layout/Wordmark";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { inspectLink, newPasswordSchema, setPasswordWithLink } from "@/features/users/api";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";

const schema = z
  .object({ password: newPasswordSchema, confirm: z.string() })
  .superRefine((v, ctx) => {
    if (v.password !== v.confirm) ctx.addIssue({ code: "custom", path: ["confirm"], message: "Les deux saisies diffèrent." });
  });
type Values = z.infer<typeof schema>;

/** Reads the token from the URL fragment, which browsers never send to servers. */
function readToken(): string {
  return window.location.hash.replace(/^#/, "");
}

/**
 * Public page opened from an activation or reset link (ADR-015): the person
 * chooses a password, then signs in.
 */
export function SetPasswordPage() {
  const [token] = useState(readToken);
  useEffect(() => {
    // Keep the token out of the history and of shared screens.
    if (window.location.hash) window.history.replaceState(null, "", window.location.pathname);
  }, []);

  const info = useQuery({
    queryKey: ["password-link", token],
    enabled: token !== "",
    retry: false,
    staleTime: Infinity,
    queryFn: ({ signal }) => inspectLink(token, signal),
  });
  const save = useMutation({ mutationFn: (password: string) => setPasswordWithLink(token, password) });
  const [formError, setFormError] = useState<string | null>(null);
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<Values>({ resolver: zodResolver(schema), defaultValues: { password: "", confirm: "" } });

  const submit = handleSubmit(async ({ password }) => {
    setFormError(null);
    try {
      await save.mutateAsync(password);
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { password: "password" }));
    }
  });

  let body;
  if (token === "") {
    body = <Alert>Ce lien est incomplet. Ouvrez le lien exact transmis par votre administrateur.</Alert>;
  } else if (info.isPending) {
    body = (
      <p role="status" className="text-muted">
        Vérification du lien…
      </p>
    );
  } else if (info.error) {
    body = <Alert>{errorMessage(info.error)}</Alert>;
  } else if (save.isSuccess) {
    body = (
      <div role="status" className="space-y-4">
        <p>Mot de passe enregistré pour {info.data.email}.</p>
        <Button asChild>
          <Link to="/login">Se connecter</Link>
        </Button>
      </div>
    );
  } else {
    body = (
      <form noValidate onSubmit={(e) => void submit(e)} className="space-y-4">
        <p className="text-muted">
          Compte <strong className="text-text">{info.data.email}</strong>. Lien valable jusqu'au{" "}
          {formatDateTime(info.data.expires_at)}, une seule fois.
        </p>
        {formError && <Alert>{formError}</Alert>}
        {/* Lets password managers attach the new password to the account. */}
        <input type="email" autoComplete="username" value={info.data.email} readOnly hidden />
        <Field label="Nouveau mot de passe" error={errors.password?.message} hint="12 caractères au moins ; une phrase fait l'affaire.">
          {(c) => <Input {...c} type="password" autoComplete="new-password" {...register("password")} />}
        </Field>
        <Field label="Confirmation" error={errors.confirm?.message}>
          {(c) => <Input {...c} type="password" autoComplete="new-password" {...register("confirm")} />}
        </Field>
        <Button type="submit" className="w-full" disabled={save.isPending}>
          {save.isPending ? "Enregistrement…" : "Enregistrer le mot de passe"}
        </Button>
      </form>
    );
  }

  const title = info.data?.purpose === "reset" ? "Nouveau mot de passe" : "Activer votre compte";
  return (
    <div className="min-h-dvh">
      <header className="flex h-16 items-center bg-ink px-6 text-ink-text">
        <Wordmark />
      </header>
      <main className="flex justify-center px-6 py-12">
        <div className="w-full max-w-sm">
          <h1 className="mb-6 text-2xl font-semibold tracking-tight">{title}</h1>
          {body}
        </div>
      </main>
    </div>
  );
}
