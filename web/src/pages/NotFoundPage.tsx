import { Link } from "react-router";
import { PageHeader } from "@/components/layout/PageHeader";
import { buttonVariants } from "@/components/ui/button";

export function NotFoundPage() {
  return (
    <>
      <PageHeader title="Page introuvable" description="L'adresse demandée ne correspond à aucune page de DeployOps." />
      <Link to="/" className={buttonVariants({ variant: "secondary" })}>
        Retour au tableau de bord
      </Link>
    </>
  );
}
