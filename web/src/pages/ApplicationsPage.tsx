import { Boxes } from "lucide-react";
import { PageHeader } from "@/components/layout/PageHeader";

export function ApplicationsPage() {
  return (
    <>
      <PageHeader
        title="Applications"
        description="Chaque application est construite depuis un dépôt Git et déployée sur ce serveur avec Docker Compose."
      />
      <section
        aria-labelledby="applications-empty"
        className="flex flex-col items-start gap-3 rounded-panel border border-dashed border-line bg-surface px-6 py-10 sm:px-10"
      >
        <Boxes aria-hidden="true" className="size-6 text-petrol" />
        <h2 id="applications-empty" className="text-lg font-semibold">
          Aucune application pour l'instant
        </h2>
        <p className="max-w-[60ch] text-muted">
          Une application est créée à partir d'un dépôt GitHub ou GitLab. La connexion des dépôts sera disponible
          dans une prochaine version de DeployOps.
        </p>
      </section>
    </>
  );
}
