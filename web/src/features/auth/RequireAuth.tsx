import { useQueryClient } from "@tanstack/react-query";
import { Navigate, Outlet, useLocation } from "react-router";
import { Button } from "@/components/ui/button";
import { Wordmark } from "@/components/layout/Wordmark";
import { ApiError, NETWORK_ERROR } from "@/lib/api/client";
import { sessionEnd, useCurrentUser } from "./session";

/** Renders child routes only for a signed-in user; otherwise redirects to /login. */
export function RequireAuth() {
  const location = useLocation();
  const queryClient = useQueryClient();
  const { data: user, isPending, isError, error, refetch, isFetching } = useCurrentUser();

  if (isPending) {
    return (
      <FullScreen>
        <p role="status" className="text-muted">
          Vérification de la session…
        </p>
      </FullScreen>
    );
  }

  if (isError) {
    const unreachable = error instanceof ApiError && error.code === NETWORK_ERROR;
    return (
      <FullScreen>
        <div role="alert" className="max-w-sm space-y-4 text-center">
          <p className="font-medium">
            {unreachable ? "Le serveur DeployOps ne répond pas." : "Impossible de vérifier votre session."}
          </p>
          <p className="text-muted">
            {unreachable ? "Vérifiez que l'API est démarrée, puis réessayez." : "Réessayez dans quelques instants."}
          </p>
          <Button variant="secondary" onClick={() => void refetch()} disabled={isFetching}>
            {isFetching ? "Nouvelle tentative…" : "Réessayer"}
          </Button>
        </div>
      </FullScreen>
    );
  }

  if (!user) {
    // After an explicit sign-out, the next user starts from the dashboard.
    const next = sessionEnd(queryClient) === "logout" ? "/" : location.pathname + location.search;
    const target = next === "/" ? "/login" : `/login?next=${encodeURIComponent(next)}`;
    return <Navigate to={target} replace />;
  }

  return <Outlet />;
}

function FullScreen({ children }: { children: React.ReactNode }) {
  return (
    <div className="grid min-h-dvh place-items-center bg-paper px-6">
      <div className="flex flex-col items-center gap-6">
        <div className="rounded-control bg-ink px-4 py-3 text-ink-text">
          <Wordmark />
        </div>
        {children}
      </div>
    </div>
  );
}
