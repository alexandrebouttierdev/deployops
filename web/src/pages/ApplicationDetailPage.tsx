import { ArrowLeft, ExternalLink } from "lucide-react";
import { Link, useParams } from "react-router";
import { PageHeader } from "@/components/layout/PageHeader";
import { Alert } from "@/components/ui/alert";
import { useApplication } from "@/features/applications/api";
import { EnvironmentsPanel } from "@/features/applications/EnvironmentsPanel";
import { DeleteApplication, SettingsPanel } from "@/features/applications/SettingsPanel";
import { VariablesPanel } from "@/features/applications/VariablesPanel";
import { WebhookPanel } from "@/features/applications/WebhookPanel";
import { DeploymentsPanel } from "@/features/deployments/DeploymentsPanel";
import { DomainsPanel } from "@/features/domains/DomainsPanel";
import { SecurityPolicyPanel } from "@/features/security/SecurityPolicyPanel";
import { can } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { ApiError } from "@/lib/api/client";
import { errorMessage } from "@/lib/api/form-errors";

export function ApplicationDetailPage() {
  const { id = "" } = useParams();
  const { data: user } = useCurrentUser();
  const canWrite = can(user, "applications:write");
  const { data: app, isPending, error } = useApplication(id);

  const back = (
    <Link to="/applications" className="mb-4 inline-flex items-center gap-1.5 text-sm text-muted hover:text-text">
      <ArrowLeft aria-hidden="true" className="size-4" />
      Applications
    </Link>
  );

  if (isPending) {
    return (
      <>
        {back}
        <p role="status" className="text-muted">
          Chargement de l'application…
        </p>
      </>
    );
  }
  if (error) {
    return (
      <>
        {back}
        <PageHeader title={error instanceof ApiError && error.status === 404 ? "Application introuvable" : "Erreur"} />
        <Alert>{errorMessage(error)}</Alert>
      </>
    );
  }

  return (
    <>
      {back}
      <PageHeader
        title={app.name}
        description={
          <>
            <span className="font-mono">{app.slug}</span> ·{" "}
            <a href={app.repository.web_url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 underline">
              {app.repository.full_name}
              <ExternalLink aria-hidden="true" className="size-3.5" />
            </a>
            {app.description && <> · {app.description}</>}
          </>
        }
      />
      <div className="space-y-6">
        <DeploymentsPanel app={app} canTrigger={can(user, "deployments:trigger")} />
        <EnvironmentsPanel app={app} canWrite={canWrite} />
        <DomainsPanel app={app} canWrite={can(user, "domains:write")} />
        <VariablesPanel app={app} canWrite={canWrite} />
        <SecurityPolicyPanel app={app} canWrite={canWrite} />
        <WebhookPanel app={app} canWrite={canWrite} />
        <SettingsPanel app={app} canWrite={canWrite} />
        {canWrite && <DeleteApplication app={app} />}
      </div>
    </>
  );
}
