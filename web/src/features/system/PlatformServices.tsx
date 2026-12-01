import { RefreshCw } from "lucide-react";
import { Panel } from "@/components/layout/Panel";
import { Button } from "@/components/ui/button";
import { ApiError } from "@/lib/api/client";
import { cn } from "@/lib/utils";
import { useReadiness, type Readiness } from "./api";

type ServiceState = "up" | "down" | "unknown";

interface ServiceRow {
  id: string;
  name: string;
  role: string;
  state: ServiceState;
}

const SERVICES = [
  { id: "api", name: "API DeployOps", role: "Reçoit les actions de l'interface" },
  { id: "postgres", name: "PostgreSQL", role: "Conserve l'état des applications et des déploiements" },
  { id: "redis", name: "Redis", role: "Distribue les tâches au Worker" },
] as const;

const STATE_LABEL: Record<ServiceState, string> = {
  up: "Opérationnel",
  down: "Indisponible",
  unknown: "État inconnu",
};

function toRows(readiness: Readiness | undefined, apiReachable: boolean): ServiceRow[] {
  return SERVICES.map((service) => {
    if (service.id === "api") {
      return { ...service, state: apiReachable ? "up" : "down" };
    }
    const check = readiness?.checks.find((c) => c.name === service.id);
    return { ...service, state: check ? check.status : "unknown" };
  });
}

const timeFormat = new Intl.DateTimeFormat("fr-FR", { timeStyle: "medium" });

/** Live state of the services DeployOps depends on, from GET /ready. */
export function PlatformServices() {
  const { data, error, isPending, isFetching, refetch, dataUpdatedAt, errorUpdatedAt } = useReadiness();

  const apiReachable = !(error instanceof ApiError && error.status === 0);
  const rows = toRows(data, isPending ? true : apiReachable);
  const checkedAt = Math.max(dataUpdatedAt, errorUpdatedAt);

  return (
    <Panel
      title="Services de la plateforme"
      aside={
        <Button variant="secondary" size="sm" onClick={() => void refetch()} disabled={isFetching}>
          <RefreshCw aria-hidden="true" className={cn(isFetching && "motion-safe:animate-spin")} />
          Actualiser
        </Button>
      }
    >
      {isPending ? (
        <p className="py-2 text-muted" role="status">
          Vérification des services…
        </p>
      ) : (
        <>
          {error && (
            <p role="alert" className="mb-3 rounded-control bg-fault-tint px-3 py-2 text-sm text-fault">
              {error.message} Vérifiez que l'API DeployOps est démarrée.
            </p>
          )}
          <ul className="divide-y divide-line">
            {rows.map((row) => (
              <li key={row.id} className="flex items-center justify-between gap-4 py-3">
                <div>
                  <p className="font-medium">{row.name}</p>
                  <p className="text-sm text-muted">{row.role}</p>
                </div>
                <StatusLabel state={row.state} />
              </li>
            ))}
          </ul>
          {checkedAt > 0 && (
            <p className="mt-2 text-xs text-muted">Dernière vérification à {timeFormat.format(checkedAt)}</p>
          )}
        </>
      )}
    </Panel>
  );
}

function StatusLabel({ state }: { state: ServiceState }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-2 rounded-full px-2.5 py-1 text-sm font-medium",
        state === "up" && "bg-petrol-tint text-petrol-strong",
        state === "down" && "bg-fault-tint text-fault",
        state === "unknown" && "bg-paper text-muted",
      )}
    >
      <span
        aria-hidden="true"
        className={cn(
          "size-2 rounded-full",
          state === "up" && "bg-petrol",
          state === "down" && "bg-fault",
          state === "unknown" && "bg-muted",
        )}
      />
      {STATE_LABEL[state]}
    </span>
  );
}
