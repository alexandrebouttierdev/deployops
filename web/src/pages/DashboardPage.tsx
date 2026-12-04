import { PageHeader } from "@/components/layout/PageHeader";
import { RecentDeploymentsPanel } from "@/features/deployments/RecentDeploymentsPanel";
import { PlatformServices } from "@/features/system/PlatformServices";

export function DashboardPage() {
  return (
    <>
      <PageHeader title="Tableau de bord" description="État de cette instance DeployOps et de ses déploiements." />
      <div className="space-y-6">
        <RecentDeploymentsPanel />
        <PlatformServices />
      </div>
    </>
  );
}
