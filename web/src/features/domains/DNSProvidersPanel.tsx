import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import {
  useCreateDNSProvider,
  useDNSProviders,
  useDeleteDNSProvider,
  useUpdateDNSProvider,
  useVerifyDNSProvider,
  type DNSProvider,
} from "./api";

/**
 * Cloudflare accounts used for managed records and DNS-01 certificates
 * (§14.4). Tokens are write-only: they are verified, encrypted and never
 * shown again.
 */
export function DNSProvidersPanel({ canManage }: { canManage: boolean }) {
  const { data, isPending, error } = useDNSProviders();
  return (
    <Panel title="Fournisseurs DNS">
      <div className="space-y-4">
        <p className="text-sm text-muted">
          Jeton d'API Cloudflare limité aux zones concernées, avec les permissions <span className="font-mono">Zone:Read</span> et{" "}
          <span className="font-mono">DNS:Edit</span>. Il est vérifié puis chiffré ; il n'est plus jamais affiché.
        </p>
        {isPending ? (
          <p role="status" className="text-muted">
            Chargement des fournisseurs…
          </p>
        ) : error ? (
          <Alert>{errorMessage(error)}</Alert>
        ) : data.length === 0 ? (
          <p className="text-muted">Aucun fournisseur DNS.</p>
        ) : (
          <ul className="divide-y divide-line">
            {data.map((p) => (
              <ProviderItem key={p.id} provider={p} canManage={canManage} />
            ))}
          </ul>
        )}
        {canManage && <ProviderForm />}
      </div>
    </Panel>
  );
}

function ProviderItem({ provider: p, canManage }: { provider: DNSProvider; canManage: boolean }) {
  const verify = useVerifyDNSProvider(p.id);
  const remove = useDeleteDNSProvider(p.id);
  const [replacing, setReplacing] = useState(false);
  const failure = verify.isError ? verify.error : remove.isError ? remove.error : null;
  return (
    <li className="space-y-2 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-medium">{p.name}</p>
          <p className="text-sm text-muted">
            Cloudflare
            {p.last_verified_at && <> · vérifié le {formatDateTime(p.last_verified_at)}</>}
          </p>
          {p.last_error && <p className="text-sm text-fault">{p.last_error}</p>}
        </div>
        <Badge tone={p.status === "active" ? "ok" : "fault"}>{p.status === "active" ? "Jeton valide" : "Jeton refusé"}</Badge>
      </div>
      {failure && <Alert>{errorMessage(failure)}</Alert>}
      {canManage && (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="secondary" disabled={verify.isPending} onClick={() => { verify.mutate(); }}>
            {verify.isPending ? "Vérification…" : "Vérifier"}
          </Button>
          <Button size="sm" variant="ghost" aria-expanded={replacing} onClick={() => { setReplacing(!replacing); }}>
            Remplacer le jeton
          </Button>
          <Button
            size="sm"
            variant="ghost"
            className="text-fault"
            aria-label={`Supprimer ${p.name}`}
            disabled={remove.isPending}
            onClick={() => {
              if (window.confirm(`Supprimer le fournisseur ${p.name} ?`)) remove.mutate();
            }}
          >
            Supprimer
          </Button>
        </div>
      )}
      {replacing && <ReplaceTokenForm provider={p} onDone={() => { setReplacing(false); }} />}
    </li>
  );
}

const tokenSchema = z.string().trim().min(20, "Jeton d'API Cloudflare attendu.").max(512);
const createSchema = z.object({ name: z.string().trim().min(1, "Donnez un nom.").max(100), token: tokenSchema });
type CreateValues = z.infer<typeof createSchema>;

function ProviderForm() {
  const create = useCreateDNSProvider();
  const [formError, setFormError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const {
    register,
    handleSubmit,
    reset,
    setError,
    formState: { errors, isSubmitting },
  } = useForm<CreateValues>({ resolver: zodResolver(createSchema), defaultValues: { name: "Cloudflare", token: "" } });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    setSaved(false);
    try {
      await create.mutateAsync(values);
      reset({ name: "", token: "" });
      setSaved(true);
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { name: "name", token: "token" }));
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-3 rounded-control bg-paper p-3">
      <p className="font-medium">Ajouter un compte Cloudflare</p>
      {formError && <Alert>{formError}</Alert>}
      {saved && <Alert tone="ok">Fournisseur enregistré. Le jeton ne sera plus affiché.</Alert>}
      <div className="grid gap-3 sm:grid-cols-[minmax(10rem,16rem)_1fr]">
        <Field label="Nom" error={errors.name?.message}>
          {(c) => <Input {...c} {...register("name")} />}
        </Field>
        <Field label="Jeton d'API" error={errors.token?.message}>
          {(c) => <Input {...c} type="password" autoComplete="off" spellCheck={false} className="font-mono" {...register("token")} />}
        </Field>
      </div>
      <Button type="submit" size="sm" disabled={isSubmitting}>
        {isSubmitting ? "Vérification…" : "Enregistrer"}
      </Button>
    </form>
  );
}

const replaceSchema = z.object({ token: tokenSchema });

function ReplaceTokenForm({ provider, onDone }: { provider: DNSProvider; onDone: () => void }) {
  const update = useUpdateDNSProvider(provider.id);
  const [formError, setFormError] = useState<string | null>(null);
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors, isSubmitting },
  } = useForm<{ token: string }>({ resolver: zodResolver(replaceSchema), defaultValues: { token: "" } });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    try {
      await update.mutateAsync({ token: values.token });
      onDone();
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { token: "token" }));
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-3 rounded-control bg-paper p-3">
      {formError && <Alert>{formError}</Alert>}
      <Field label={`Nouveau jeton pour ${provider.name}`} error={errors.token?.message}>
        {(c) => <Input {...c} type="password" autoComplete="off" spellCheck={false} className="font-mono" {...register("token")} />}
      </Field>
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={isSubmitting}>
          {isSubmitting ? "Vérification…" : "Remplacer"}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onDone}>
          Annuler
        </Button>
      </div>
    </form>
  );
}
