import { zodResolver } from "@hookform/resolvers/zod";
import { ExternalLink, Globe, Lock, Star } from "lucide-react";
import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { z } from "zod";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge, type BadgeTone } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { ENVIRONMENT_LABELS, type Application, type EnvironmentName } from "@/features/applications/api";
import { type Exposure, usePlatform } from "@/features/platform/api";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { formatDate, formatDateTime } from "@/lib/format";
import {
  DNS_STATUS_LABELS,
  TLS_LABELS,
  daysUntil,
  toASCIIHostname,
  useCreateDomain,
  useDNSProviders,
  useDeleteDomain,
  useDomainAction,
  useDomains,
  useUpdateDomain,
  type DNSProvider,
  type DNSStatus,
  type Domain,
  type DomainSettings,
} from "./api";

const DNS_TONES: Record<DNSStatus, BadgeTone> = { unknown: "neutral", ok: "ok", mismatch: "warn", unresolved: "warn", error: "fault" };

/** Custom domains of an application, grouped by environment (§14.3). */
export function DomainsPanel({ app, canWrite }: { app: Application; canWrite: boolean }) {
  const { data, isPending, error } = useDomains(app.id);
  const providers = useDNSProviders(canWrite);
  const platform = usePlatform();
  // Behind Cloudflare Tunnel, Cloudflare terminates HTTPS (ADR-016); on the
  // local network, everything is plain HTTP (ADR-017).
  const exposure: Exposure = platform.data?.exposure ?? "direct";
  const [adding, setAdding] = useState(false);

  return (
    <Panel title="Domaines">
      {isPending || platform.isPending ? (
        <p role="status" className="text-muted">
          Chargement des domaines…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : (
        <div className="space-y-5">
          {data.length === 0 && (
            <p className="text-muted">
              Aucun domaine : l'application n'est joignable que sur le réseau interne de son environnement.
            </p>
          )}
          {app.environments.map(({ environment }) => {
            const domains = data.filter((d) => d.environment === environment);
            if (domains.length === 0) return null;
            return (
              <section key={environment} aria-label={`Domaines ${ENVIRONMENT_LABELS[environment]}`}>
                <h3 className="mb-1 text-sm font-medium text-muted">{ENVIRONMENT_LABELS[environment]}</h3>
                <ul className="divide-y divide-line">
                  {domains.map((d) => (
                    <DomainItem key={d.id} app={app} domain={d} canWrite={canWrite} providers={providers.data ?? []} exposure={exposure} />
                  ))}
                </ul>
              </section>
            );
          })}
          {canWrite &&
            (adding ? (
              <DomainForm app={app} providers={providers.data ?? []} exposure={exposure} onDone={() => { setAdding(false); }} />
            ) : (
              <Button size="sm" variant="secondary" onClick={() => { setAdding(true); }}>
                <Globe aria-hidden="true" />
                Ajouter un domaine
              </Button>
            ))}
        </div>
      )}
    </Panel>
  );
}

function CertificateBadge({ domain, exposure }: { domain: Domain; exposure: Exposure }) {
  if (exposure === "lan") return <Badge tone="neutral">HTTP, réseau local</Badge>;
  if (exposure === "cloudflare-tunnel") {
    return (
      <Badge tone="ok">
        <Lock aria-hidden="true" className="size-3.5" />
        HTTPS par Cloudflare
      </Badge>
    );
  }
  if (domain.tls === "none") return <Badge tone="neutral">HTTP seulement</Badge>;
  const c = domain.certificate;
  if (c?.status === "valid" && c.not_after) {
    const days = daysUntil(c.not_after);
    return (
      <Badge tone={days < 14 ? "warn" : "ok"}>
        <Lock aria-hidden="true" className="size-3.5" />
        Certificat jusqu'au {formatDate(c.not_after)}
      </Badge>
    );
  }
  if (c?.status === "failed") return <Badge tone="fault">Certificat en échec</Badge>;
  return <Badge tone="warn">Certificat en cours</Badge>;
}

function DomainItem({ app, domain: d, canWrite, providers, exposure }: { app: Application; domain: Domain; canWrite: boolean; providers: DNSProvider[]; exposure: Exposure }) {
  const tunnel = exposure === "cloudflare-tunnel";
  const direct = exposure === "direct";
  const [editing, setEditing] = useState(false);
  const check = useDomainAction(app.id, d.id, "dns-check");
  const primary = useDomainAction(app.id, d.id, "primary");
  const certificate = useDomainAction(app.id, d.id, "certificate");
  const remove = useDeleteDomain(app.id, d.id);
  const wildcard = d.hostname.startsWith("*.");
  const scheme = tunnel || (direct && d.tls !== "none" && d.certificate?.status === "valid") ? "https" : "http";
  const provider = providers.find((p) => p.id === d.dns_provider_id);
  const failure = [check, primary, certificate, remove].find((m) => m.isError);

  const details = [
    `port ${String(d.target_port)}`,
    tunnel ? "via Cloudflare Tunnel" : direct ? TLS_LABELS[d.tls] : "réseau local, sans certificat",
    direct && d.redirect_https && d.tls !== "none"
      ? d.certificate?.status === "valid"
        ? "HTTPS forcé"
        : "HTTPS forcé dès que le certificat sera valide"
      : null,
    d.redirect_to_primary ? "redirige vers le domaine principal" : null,
    direct && d.manage_dns ? `DNS géré${provider ? ` (${provider.name})` : ""}` : null,
  ].filter(Boolean);

  return (
    <li className="space-y-2 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="flex flex-wrap items-center gap-2 font-medium">
            {wildcard ? (
              <span className="font-mono">{d.hostname}</span>
            ) : (
              <a href={`${scheme}://${d.hostname}`} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 font-mono underline">
                {d.hostname}
                <ExternalLink aria-hidden="true" className="size-3.5" />
              </a>
            )}
            {d.is_primary && (
              <Badge tone="ok">
                <Star aria-hidden="true" className="size-3.5" />
                Principal
              </Badge>
            )}
          </p>
          <p className="text-sm text-muted">{details.join(" · ")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone={DNS_TONES[d.dns.status]}>{DNS_STATUS_LABELS[d.dns.status]}</Badge>
          <CertificateBadge domain={d} exposure={exposure} />
        </div>
      </div>
      {d.dns.detail && d.dns.status !== "ok" && <p className="text-sm text-muted">{d.dns.detail}</p>}
      {d.certificate?.last_error && (
        <p className="text-sm text-fault">
          Dernière tentative : {d.certificate.last_error}
          {d.certificate.next_attempt_at && <> (nouvel essai le {formatDateTime(d.certificate.next_attempt_at)})</>}
        </p>
      )}
      {failure && <Alert>{errorMessage(failure.error)}</Alert>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="secondary" disabled={check.isPending} onClick={() => { check.mutate(); }}>
          {check.isPending ? "Vérification…" : "Vérifier le DNS"}
        </Button>
        {canWrite && (
          <>
            {!d.is_primary && !wildcard && (
              <Button size="sm" variant="secondary" disabled={primary.isPending} onClick={() => { primary.mutate(); }}>
                Définir comme principal
              </Button>
            )}
            {d.tls !== "none" && direct && (
              <Button size="sm" variant="secondary" disabled={certificate.isPending} onClick={() => { certificate.mutate(); }}>
                {d.certificate?.status === "valid" ? "Renouveler le certificat" : "Demander le certificat"}
              </Button>
            )}
            <Button size="sm" variant="ghost" onClick={() => { setEditing(!editing); }} aria-expanded={editing}>
              Modifier
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="text-fault"
              aria-label={`Supprimer ${d.hostname}`}
              disabled={remove.isPending}
              onClick={() => {
                if (window.confirm(`Supprimer ${d.hostname} ? La route, le certificat et les enregistrements DNS gérés seront retirés.`)) {
                  remove.mutate();
                }
              }}
            >
              Supprimer
            </Button>
          </>
        )}
      </div>
      {editing && <DomainForm app={app} domain={d} providers={providers} exposure={exposure} onDone={() => { setEditing(false); }} />}
    </li>
  );
}

const formSchema = (httpOnly: boolean) =>
  z
    .object({
      environment: z.enum(["development", "staging", "production"]),
      hostname: z.string(),
      target_port: z.coerce.number<string>().int("Nombre entier attendu.").min(1, "Port entre 1 et 65535.").max(65535, "Port entre 1 et 65535."),
      tls: z.enum(["none", "http01", "dns01"]),
      redirect_https: z.boolean(),
      redirect_to_primary: z.boolean(),
      dns_provider_id: z.string(),
      manage_dns: z.boolean(),
    })
    .superRefine((v, ctx) => {
      // Behind Cloudflare Tunnel or on the local network: no certificate nor
      // DNS record (ADR-016, ADR-017).
      if (httpOnly) return;
      const wildcard = v.hostname.trim().startsWith("*.");
      if (wildcard && v.tls !== "dns01") ctx.addIssue({ code: "custom", path: ["tls"], message: "Un wildcard exige le défi DNS-01." });
      if ((v.tls === "dns01" || v.manage_dns) && !v.dns_provider_id)
        ctx.addIssue({ code: "custom", path: ["dns_provider_id"], message: "Choisissez un fournisseur DNS." });
    });
type Input = z.input<ReturnType<typeof formSchema>>;
type Output = z.output<ReturnType<typeof formSchema>>;

function DomainForm({ app, domain, providers, exposure, onDone }: { app: Application; domain?: Domain; providers: DNSProvider[]; exposure: Exposure; onDone: () => void }) {
  const direct = exposure === "direct";
  const [formError, setFormError] = useState<string | null>(null);
  const {
    register,
    handleSubmit,
    control,
    setError,
    formState: { errors, isSubmitting },
  } = useForm<Input, unknown, Output>({
    resolver: zodResolver(formSchema(!direct)),
    defaultValues: {
      environment: domain?.environment ?? (app.environments.find((e) => e.environment === "production")?.environment ?? app.environments[0]?.environment ?? "production"),
      hostname: domain?.hostname ?? "",
      target_port: String(domain?.target_port ?? app.container_port),
      tls: direct ? (domain?.tls ?? "http01") : "none",
      redirect_https: direct ? (domain?.redirect_https ?? true) : false,
      redirect_to_primary: domain?.redirect_to_primary ?? false,
      dns_provider_id: domain?.dns_provider_id ?? "",
      manage_dns: direct ? (domain?.manage_dns ?? false) : false,
    },
  });
  const env: EnvironmentName = useWatch({ control, name: "environment" });
  const create = useCreateDomain(app.id, env);
  const update = useUpdateDomain(app.id, domain?.id ?? "");
  const tls = useWatch({ control, name: "tls" });

  const submit = handleSubmit(async (v) => {
    setFormError(null);
    const settings: DomainSettings = {
      target_port: v.target_port,
      tls: v.tls,
      redirect_https: v.tls !== "none" && v.redirect_https,
      redirect_to_primary: v.redirect_to_primary,
      dns_provider_id: v.dns_provider_id || null,
      manage_dns: v.manage_dns,
    };
    try {
      if (domain) await update.mutateAsync(settings);
      else await create.mutateAsync({ ...settings, hostname: toASCIIHostname(v.hostname) });
      onDone();
    } catch (error) {
      setFormError(
        applyServerErrors(error, setError, {
          hostname: "hostname",
          target_port: "target_port",
          tls: "tls",
          redirect_https: "redirect_https",
          redirect_to_primary: "redirect_to_primary",
          dns_provider_id: "dns_provider_id",
        }),
      );
    }
  });

  return (
    <form noValidate onSubmit={(e) => void submit(e)} className="space-y-3 rounded-control bg-paper p-3">
      <p className="font-medium">{domain ? `Modifier ${domain.hostname}` : "Ajouter un domaine"}</p>
      {formError && <Alert>{formError}</Alert>}
      <div className="grid gap-3 sm:grid-cols-2">
        {!domain && (
          <>
            <Field label="Nom de domaine" error={errors.hostname?.message} hint="Ex. app.example.com, ou *.preview.example.com pour un wildcard.">
              {(c) => <Input {...c} className="font-mono" autoComplete="off" spellCheck={false} placeholder="app.example.com" {...register("hostname")} />}
            </Field>
            <Field label="Environnement">
              {(c) => (
                <Select {...c} {...register("environment")}>
                  {app.environments.map((e) => (
                    <option key={e.environment} value={e.environment}>
                      {ENVIRONMENT_LABELS[e.environment]}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </>
        )}
        <Field label="Port interne" error={errors.target_port?.message} hint="Port écouté par le conteneur, jamais publié sur l'hôte.">
          {(c) => <Input {...c} type="number" inputMode="numeric" {...register("target_port")} />}
        </Field>
        {direct && (
          <>
            <Field label="Certificat" error={errors.tls?.message}>
              {(c) => (
                <Select {...c} {...register("tls")}>
                  {(["http01", "dns01", "none"] as const).map((m) => (
                    <option key={m} value={m}>
                      {TLS_LABELS[m]}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field
              label="Fournisseur DNS"
              error={errors.dns_provider_id?.message}
              hint={providers.length === 0 ? "Aucun compte Cloudflare : un administrateur peut en ajouter dans Paramètres." : undefined}
            >
              {(c) => (
                <Select {...c} {...register("dns_provider_id")}>
                  <option value="">Aucun</option>
                  {providers.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                      {p.status === "invalid" ? " (jeton invalide)" : ""}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </>
        )}
      </div>
      {exposure === "lan" && (
        <p className="text-sm text-muted">
          Réseau local : le domaine est servi en HTTP, sans certificat. Faites résoudre ce nom vers l'adresse du serveur par le DNS du réseau local (box, Pi-hole, fichier hosts).
        </p>
      )}
      {exposure === "cloudflare-tunnel" && (
        <p className="text-sm text-muted">
          HTTPS est assuré par Cloudflare Tunnel : publiez ce nom dans le tunnel, vers le service <code className="font-mono">http://deployops-traefik:80</code>.
        </p>
      )}
      <div className="space-y-2 text-sm">
        {direct && (
          <label className="flex items-center gap-2">
            <Checkbox disabled={tls === "none"} {...register("redirect_https")} />
            Rediriger HTTP vers HTTPS (dès que le certificat est valide)
          </label>
        )}
        <label className="flex items-center gap-2">
          <Checkbox {...register("redirect_to_primary")} />
          Rediriger vers le domaine principal de l'environnement
        </label>
        {direct && (
          <label className="flex items-center gap-2">
            <Checkbox {...register("manage_dns")} />
            Créer et maintenir les enregistrements A/AAAA chez Cloudflare
          </label>
        )}
        {errors.redirect_to_primary?.message && <p className="text-fault">{errors.redirect_to_primary.message}</p>}
        {errors.redirect_https?.message && <p className="text-fault">{errors.redirect_https.message}</p>}
      </div>
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={isSubmitting}>
          {isSubmitting ? "Enregistrement…" : domain ? "Enregistrer" : "Ajouter"}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onDone}>
          Annuler
        </Button>
      </div>
    </form>
  );
}
