import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { can } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { DNSProvidersPanel } from "@/features/domains/DNSProvidersPanel";
import { NotificationsPanel } from "@/features/notifications/NotificationsPanel";
import { env } from "@/lib/env";

export function SettingsPage() {
  const { data: user } = useCurrentUser();
  const rows = [
    { label: "Version de l'interface", value: __APP_VERSION__, mono: true },
    { label: "Adresse de l'API", value: env.apiBaseUrl, mono: true },
    { label: "Mode", value: env.mode === "production" ? "Production" : "Développement", mono: false },
  ];

  return (
    <>
      <PageHeader
        title="Paramètres"
        description="Réglages de cette instance, fournisseurs DNS et notifications."
      />
      <Panel title="Cette instance">
        <dl className="divide-y divide-line">
          {rows.map((row) => (
            <div key={row.label} className="grid gap-1 py-3 sm:grid-cols-[14rem_1fr] sm:gap-4">
              <dt className="text-muted">{row.label}</dt>
              <dd className={row.mono ? "font-mono text-sm leading-6" : undefined}>{row.value}</dd>
            </div>
          ))}
        </dl>
      </Panel>
      {can(user, "domains:write") && (
        <div className="mt-6">
          <DNSProvidersPanel canManage={can(user, "settings:manage")} />
        </div>
      )}
      {can(user, "settings:manage") && (
        <div className="mt-6">
          <NotificationsPanel />
        </div>
      )}
    </>
  );
}
