import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { z } from "zod";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { applyServerErrors } from "@/lib/api/form-errors";
import { PROVIDER_LABELS, providerSchema, useCreateConnection } from "./api";

const schema = z.object({
  provider: providerSchema,
  name: z.string().trim().min(1, "Donnez un nom à cette connexion.").max(100, "100 caractères au plus."),
  api_url: z
    .string()
    .trim()
    .refine((v) => v === "" || /^https:\/\/[^\s/]+/.test(v), "Saisissez une URL HTTPS, par exemple https://gitlab.example.com/api/v4."),
  token: z.string().trim().min(1, "Collez le token d'accès."),
});
type Values = z.infer<typeof schema>;

const SCOPES = {
  github: "Fine-grained token : Contents et Metadata en lecture (token classique : repo).",
  gitlab: "Utilisez un jeton d’accès personnel classique (Legacy), et non un jeton affiné (Granular). Cochez read_api et read_repository. Les jetons de groupe ou de projet classiques avec ces deux scopes sont également acceptés.",
} as const;

export function CreateConnectionForm({ onDone }: { onDone: () => void }) {
  const [formError, setFormError] = useState<string | null>(null);
  const mutation = useCreateConnection();
  const {
    register,
    handleSubmit,
    control,
    setError,
    formState: { errors },
  } = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: { provider: "github", name: "", api_url: "", token: "" },
  });
  const provider = useWatch({ control, name: "provider" });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    try {
      await mutation.mutateAsync(values);
      onDone();
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { provider: "provider", name: "name", api_url: "api_url", token: "token" }));
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-4">
      {formError && <Alert>{formError}</Alert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Fournisseur" error={errors.provider?.message}>
          {(c) => (
            <Select {...c} {...register("provider")}>
              {providerSchema.options.map((p) => (
                <option key={p} value={p}>
                  {PROVIDER_LABELS[p]}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Nom" error={errors.name?.message}>
          {(c) => <Input {...c} placeholder={`${PROVIDER_LABELS[provider]} de l'équipe`} {...register("name")} />}
        </Field>
      </div>
      <Field
        label="URL de l'API (instance auto-hébergée)"
        error={errors.api_url?.message}
        hint={`Laissez vide pour ${provider === "github" ? "github.com" : "gitlab.com"}.`}
      >
        {(c) => (
          <Input
            {...c}
            inputMode="url"
            placeholder={provider === "github" ? "https://ghe.example.com/api/v3" : "https://gitlab.example.com/api/v4"}
            {...register("api_url")}
          />
        )}
      </Field>
      <Field label="Token d'accès" error={errors.token?.message} hint={`${SCOPES[provider]} Il est chiffré et ne sera plus affiché.`}>
        {(c) => <Input {...c} type="password" autoComplete="off" spellCheck={false} {...register("token")} />}
      </Field>
      <div className="flex gap-2">
        <Button type="submit" disabled={mutation.isPending}>
          {mutation.isPending ? "Vérification du token…" : "Connecter"}
        </Button>
        <Button type="button" variant="ghost" onClick={onDone}>
          Annuler
        </Button>
      </div>
    </form>
  );
}
