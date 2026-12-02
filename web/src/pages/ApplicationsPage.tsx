import { Boxes, Plus, Search } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { PageHeader } from "@/components/layout/PageHeader";
import { Alert } from "@/components/ui/alert";
import { buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ENVIRONMENT_LABELS, PER_PAGE, useApplications } from "@/features/applications/api";
import { can } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { errorMessage } from "@/lib/api/form-errors";

export function ApplicationsPage() {
  const { data: user } = useCurrentUser();
  const canWrite = can(user, "applications:write");
  const [params, setParams] = useSearchParams();
  const search = params.get("search") ?? "";
  const page = Math.max(1, Number(params.get("page")) || 1);
  const [draft, setDraft] = useState(search);
  const { data, isPending, error, isFetching } = useApplications(search, page);

  // Search as the user types, after a short pause.
  useEffect(() => {
    if (draft.trim() === search) return;
    const timer = setTimeout(() => {
      setParams(draft.trim() ? { search: draft.trim() } : {}, { replace: true });
    }, 300);
    return () => { clearTimeout(timer); };
  }, [draft, search, setParams]);

  const pages = data ? Math.max(1, Math.ceil(data.total / PER_PAGE)) : 1;
  const goTo = (p: number) => {
    const next = new URLSearchParams(params);
    next.set("page", String(p));
    setParams(next);
  };

  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <PageHeader
          title="Applications"
          description="Chaque application est construite depuis un dépôt Git et déployée sur ce serveur avec Docker Compose."
        />
        {canWrite && (
          <Link to="/applications/new" className={buttonVariants()}>
            <Plus aria-hidden="true" />
            Nouvelle application
          </Link>
        )}
      </div>

      <div className="relative mb-4 max-w-sm">
        <Search aria-hidden="true" className="pointer-events-none absolute top-3 left-3 size-4 text-muted" />
        <Input
          type="search"
          aria-label="Rechercher une application"
          placeholder="Rechercher par nom ou identifiant"
          className="pl-9"
          value={draft}
          onChange={(e) => { setDraft(e.target.value); }}
        />
      </div>

      {isPending ? (
        <p role="status" className="text-muted">
          Chargement des applications…
        </p>
      ) : error ? (
        <Alert>{errorMessage(error)}</Alert>
      ) : data.total === 0 ? (
        <section className="flex flex-col items-start gap-3 rounded-panel border border-dashed border-line bg-surface px-6 py-10 sm:px-10">
          <Boxes aria-hidden="true" className="size-6 text-petrol" />
          <h2 className="text-lg font-semibold">{search ? "Aucune application ne correspond" : "Aucune application pour l'instant"}</h2>
          <p className="max-w-[60ch] text-muted">
            {search
              ? "Essayez un autre nom ou effacez la recherche."
              : canWrite
                ? "Créez une application à partir d'un dépôt GitHub ou GitLab connecté."
                : "Les applications créées par l'équipe apparaîtront ici."}
          </p>
        </section>
      ) : (
        <>
          <ul className="divide-y divide-line rounded-panel border border-line bg-surface" aria-busy={isFetching}>
            {data.items.map((app) => (
              <li key={app.id}>
                <Link
                  to={`/applications/${app.id}`}
                  className="flex flex-wrap items-center justify-between gap-3 px-5 py-4 hover:bg-paper focus-visible:outline-offset-[-2px]"
                >
                  <div className="min-w-0">
                    <p className="font-medium">{app.name}</p>
                    <p className="text-sm text-muted">
                      <span className="font-mono">{app.slug}</span> · {app.repository.full_name}
                    </p>
                  </div>
                  <ul className="flex flex-wrap gap-1.5" aria-label="Environnements">
                    {app.environments.map((e) => (
                      <li key={e.environment} className="rounded-full bg-paper px-2.5 py-0.5 text-sm text-muted">
                        {ENVIRONMENT_LABELS[e.environment]} · <span className="font-mono">{e.branch}</span>
                      </li>
                    ))}
                  </ul>
                </Link>
              </li>
            ))}
          </ul>
          {pages > 1 && (
            <nav aria-label="Pagination" className="mt-4 flex items-center justify-between gap-4 text-sm">
              <p className="text-muted">
                Page {page} sur {pages} · {data.total} applications
              </p>
              <div className="flex gap-2">
                <button
                  type="button"
                  className={buttonVariants({ variant: "secondary", size: "sm" })}
                  disabled={page <= 1}
                  onClick={() => { goTo(page - 1); }}
                >
                  Précédente
                </button>
                <button
                  type="button"
                  className={buttonVariants({ variant: "secondary", size: "sm" })}
                  disabled={page >= pages}
                  onClick={() => { goTo(page + 1); }}
                >
                  Suivante
                </button>
              </div>
            </nav>
          )}
        </>
      )}
    </>
  );
}
