import { useMutation, useQueryClient } from "@tanstack/react-query";
import { LogOut, UserRound } from "lucide-react";
import { Link } from "react-router";
import { logout } from "./api";
import { ROLE_LABELS } from "./schemas";
import { setSignedOut, useCurrentUser } from "./session";

/** Signed-in user and sign-out action, shown in the sidebar. */
export function UserMenu() {
  const { data: user } = useCurrentUser();
  const queryClient = useQueryClient();

  const mutation = useMutation({
    mutationFn: logout,
    // The route guard sends the visitor to the sign-in page.
    onSuccess: () => {
      setSignedOut(queryClient, "logout");
    },
  });

  if (!user) return null;

  return (
    <div className="flex items-center gap-3 border-t border-ink-line px-5 py-3 md:block md:space-y-3 md:py-4">
      <div className="min-w-0 flex-1">
        <p className="truncate text-sm text-ink-text" title={user.user.email}>
          {user.user.email}
        </p>
        <p className="text-xs text-ink-muted">{ROLE_LABELS[user.user.role]}</p>
      </div>
      <Link
        to="/account"
        className="inline-flex items-center gap-2 rounded-control px-2 py-1.5 text-sm text-ink-muted transition-colors hover:bg-ink-raised/60 hover:text-ink-text focus-visible:outline-2 focus-visible:outline-petrol-soft md:-ml-2"
      >
        <UserRound aria-hidden="true" className="size-4" />
        Mon compte
      </Link>
      <button
        type="button"
        onClick={() => {
          mutation.mutate();
        }}
        disabled={mutation.isPending}
        className="inline-flex items-center gap-2 rounded-control px-2 py-1.5 text-sm text-ink-muted transition-colors hover:bg-ink-raised/60 hover:text-ink-text focus-visible:outline-2 focus-visible:outline-petrol-soft disabled:opacity-60 md:-ml-2"
      >
        <LogOut aria-hidden="true" className="size-4" />
        {mutation.isPending ? "Déconnexion…" : "Se déconnecter"}
      </button>
      {mutation.isError && (
        <p role="alert" className="text-xs text-ink-text">
          La déconnexion a échoué. Réessayez.
        </p>
      )}
    </div>
  );
}
