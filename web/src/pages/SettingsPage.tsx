import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { env } from "@/lib/env";

export function SettingsPage() {
  const rows = [
    { label: "Version de l'interface", value: __APP_VERSION__, mono: true },
    { label: "Adresse de l'API", value: env.apiBaseUrl, mono: true },
    { label: "Mode", value: env.mode === "production" ? "Production" : "Développement", mono: false },
  ];

  return (
    <>
      <PageHeader
        title="Paramètres"
        description="Les réglages des utilisateurs, des notifications et des fournisseurs Git seront regroupés ici."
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
    </>
  );
}
