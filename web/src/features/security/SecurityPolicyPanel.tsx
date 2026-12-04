import { zodResolver } from "@hookform/resolvers/zod";
import { ShieldCheck } from "lucide-react";
import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { z } from "zod";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import type { Application } from "@/features/applications/api";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import {
  SCANNERS,
  SCANNER_LABELS,
  SEVERITIES,
  SEVERITY_LABELS,
  useSecurityPolicy,
  useUpdateSecurityPolicy,
  type ScannerName,
  type SecurityPolicy,
  type Severity,
} from "./api";

const maxField = z
  .string()
  .trim()
  .refine((v) => v === "" || /^\d{1,7}$/.test(v), "Entier positif, ou vide pour illimité.");

const schema = z.object({
  mode: z.enum(["enforce", "inform"]),
  scanners: z.array(z.enum(SCANNERS)),
  required_scanners: z.array(z.enum(SCANNERS)),
  block_on_secrets: z.boolean(),
  max: z.object(Object.fromEntries(SEVERITIES.map((s) => [s, maxField])) as Record<Severity, typeof maxField>),
});
type Values = z.infer<typeof schema>;

function toValues(p: SecurityPolicy): Values {
  return {
    mode: p.mode,
    scanners: p.scanners,
    required_scanners: p.required_scanners,
    block_on_secrets: p.block_on_secrets,
    max: Object.fromEntries(SEVERITIES.map((s) => [s, p.max_findings[s] === undefined ? "" : String(p.max_findings[s])])) as Record<Severity, string>,
  };
}

function toPolicy(v: Values): SecurityPolicy {
  const max: Partial<Record<Severity, number>> = {};
  for (const s of SEVERITIES) if (v.max[s] !== "") max[s] = Number(v.max[s]);
  return {
    mode: v.mode,
    scanners: v.scanners,
    required_scanners: v.required_scanners.filter((s) => v.scanners.includes(s)),
    block_on_secrets: v.block_on_secrets,
    max_findings: max,
  };
}

/** Security Gate policy of an application (§15.3). */
export function SecurityPolicyPanel({ app, canWrite }: { app: Application; canWrite: boolean }) {
  const { data, isPending, error } = useSecurityPolicy(app.id);
  return (
    <Panel title="Politique de sécurité">
      {isPending ? (
        <p role="status" className="text-muted">
          Chargement de la politique…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : (
        <PolicyForm
          appId={app.id}
          policy={data.policy}
          isDefault={data.is_default}
          updatedAt={data.updated_at}
          canWrite={canWrite}
        />
      )}
    </Panel>
  );
}

function PolicyForm({
  appId,
  policy,
  isDefault,
  updatedAt,
  canWrite,
}: {
  appId: string;
  policy: SecurityPolicy;
  isDefault: boolean;
  updatedAt: string | null;
  canWrite: boolean;
}) {
  const update = useUpdateSecurityPolicy(appId);
  const [formError, setFormError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const {
    register,
    handleSubmit,
    control,
    reset,
    setError,
    formState: { errors, isDirty, isSubmitting },
  } = useForm<Values>({ resolver: zodResolver(schema), defaultValues: toValues(policy) });
  const enabled = useWatch({ control, name: "scanners" });

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    setSaved(false);
    try {
      const saved = await update.mutateAsync(toPolicy(values));
      reset(toValues(saved.policy));
      setSaved(true);
    } catch (error) {
      setFormError(applyServerErrors(error, setError, { mode: "mode", scanners: "scanners", required_scanners: "required_scanners" }));
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-5">
      <p className="flex flex-wrap items-center gap-2 text-sm text-muted">
        <ShieldCheck aria-hidden="true" className="size-4" />
        Appliquée à chaque build, avant le déploiement ; chaque déploiement garde la politique utilisée.{" "}
        {isDefault ? <Badge tone="neutral">Politique par défaut</Badge> : updatedAt && <>Modifiée le {formatDateTime(updatedAt)}.</>}
      </p>
      {formError && <Alert>{formError}</Alert>}
      {saved && <Alert tone="ok">Politique enregistrée : elle s'applique aux prochains déploiements.</Alert>}

      <fieldset disabled={!canWrite} className="space-y-5">
        <fieldset className="space-y-2">
          <legend className="font-medium">Mode</legend>
          <label className="flex items-center gap-2 text-sm">
            <input type="radio" value="enforce" className="accent-petrol" {...register("mode")} />
            Bloquant : un déploiement qui viole la politique est bloqué
          </label>
          <label className="flex items-center gap-2 text-sm">
            <input type="radio" value="inform" className="accent-petrol" {...register("mode")} />
            Informatif : les violations sont signalées, le déploiement continue
          </label>
        </fieldset>

        <fieldset>
          <legend className="mb-2 font-medium">Scanners</legend>
          <table className="w-full text-sm">
            <thead className="text-left text-muted">
              <tr>
                <th className="py-1 font-normal">Exécuté</th>
                <th className="py-1 font-normal">Outil</th>
                <th className="py-1 font-normal">Requis (échec bloquant)</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {SCANNERS.map((s: ScannerName) => (
                <tr key={s}>
                  <td className="py-2">
                    <Checkbox value={s} aria-label={`Exécuter ${SCANNER_LABELS[s].name}`} {...register("scanners")} />
                  </td>
                  <td className="py-2">
                    <span className="font-medium">{SCANNER_LABELS[s].name}</span>{" "}
                    <span className="text-muted">· {SCANNER_LABELS[s].role}</span>
                  </td>
                  <td className="py-2">
                    <Checkbox
                      value={s}
                      aria-label={`${SCANNER_LABELS[s].name} requis`}
                      disabled={!enabled.includes(s)}
                      {...register("required_scanners")}
                    />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {errors.required_scanners?.message && <p className="mt-1 text-sm text-fault">{errors.required_scanners.message}</p>}
        </fieldset>

        <fieldset>
          <legend className="mb-1 font-medium">Nombre maximal de constats par sévérité</legend>
          <p className="mb-2 text-sm text-muted">Vide : illimité. 0 : un seul constat suffit à violer la politique. Les secrets sont traités à part.</p>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
            {SEVERITIES.map((s) => (
              <label key={s} className="space-y-1 text-sm">
                <span className="block">{SEVERITY_LABELS[s]}</span>
                <Input inputMode="numeric" placeholder="illimité" aria-invalid={errors.max?.[s] ? true : undefined} {...register(`max.${s}`)} />
                {errors.max?.[s]?.message && <span className="block text-fault">{errors.max[s].message}</span>}
              </label>
            ))}
          </div>
        </fieldset>

        <label className="flex items-center gap-2 text-sm">
          <Checkbox {...register("block_on_secrets")} />
          Un secret détecté dans le dépôt est une violation
        </label>
      </fieldset>

      {canWrite && (
        <Button type="submit" size="sm" disabled={!isDirty || isSubmitting}>
          {isSubmitting ? "Enregistrement…" : "Enregistrer la politique"}
        </Button>
      )}
    </form>
  );
}
