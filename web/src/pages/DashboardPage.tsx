import { Link } from "react-router";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { PipelineTrack } from "@/components/pipeline/PipelineTrack";
import { buttonVariants } from "@/components/ui/button";
import { PlatformServices } from "@/features/system/PlatformServices";

export function DashboardPage() {
  return (
    <>
      <PageHeader title="Tableau de bord" description="État de cette instance DeployOps et de ses déploiements." />
      <div className="space-y-6">
        <PlatformServices />
        <Panel title="Déploiements">
          <PipelineTrack orientation="horizontal" className="pt-2 pb-5" />
          <div className="border-t border-line pt-4">
            <p className="font-medium">Aucun déploiement pour l'instant</p>
            <p className="mt-1 max-w-[65ch] text-muted">
              Chaque déploiement suivra ces étapes. Son avancement et ses journaux apparaîtront ici dès
              qu'une application sera configurée.
            </p>
            <Link to="/applications" className={buttonVariants({ variant: "secondary", size: "sm", className: "mt-4" })}>
              Voir les applications
            </Link>
          </div>
        </Panel>
      </div>
    </>
  );
}
