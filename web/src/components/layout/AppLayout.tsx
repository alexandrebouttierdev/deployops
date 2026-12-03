import { Boxes, Gauge, GitBranch, ScrollText, Settings2, Users, type LucideIcon } from "lucide-react";
import { NavLink, Outlet } from "react-router";
import { can, type Permission } from "@/features/auth/schemas";
import { useCurrentUser } from "@/features/auth/session";
import { UserMenu } from "@/features/auth/UserMenu";
import { cn } from "@/lib/utils";
import { Wordmark } from "./Wordmark";

interface NavItem {
  to: string;
  label: string;
  icon: LucideIcon;
  /** Shown only with this permission (the backend checks anyway). */
  permission?: Permission;
}

const NAV_ITEMS: readonly NavItem[] = [
  { to: "/", label: "Tableau de bord", icon: Gauge },
  { to: "/applications", label: "Applications", icon: Boxes },
  { to: "/git", label: "Connexions Git", icon: GitBranch, permission: "git_connections:read" },
  { to: "/settings", label: "Paramètres", icon: Settings2 },
  { to: "/users", label: "Utilisateurs", icon: Users, permission: "users:manage" },
  { to: "/audit", label: "Journal d'audit", icon: ScrollText, permission: "audit:read" },
];

/** Main authenticated layout: ink sidebar and paper workspace. */
export function AppLayout() {
  const { data: user } = useCurrentUser();
  const items = NAV_ITEMS.filter((item) => !item.permission || can(user, item.permission));
  return (
    <div className="min-h-dvh md:grid md:grid-cols-[15rem_1fr]">
      <a
        href="#main"
        className="sr-only focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-50 focus:rounded-control focus:bg-surface focus:px-3 focus:py-2"
      >
        Aller au contenu
      </a>

      <aside className="bg-ink text-ink-text md:sticky md:top-0 md:flex md:h-dvh md:flex-col">
        <div className="flex h-16 items-center px-5">
          <Wordmark />
        </div>
        <nav aria-label="Navigation principale" className="px-3 pb-3 md:flex-1 md:pt-4">
          <ul className="flex flex-wrap gap-1 md:flex-col">
            {items.map(({ to, label, icon: Icon }) => (
              <li key={to}>
                <NavLink
                  to={to}
                  end={to === "/"}
                  className={({ isActive }) =>
                    cn(
                      "relative flex items-center gap-3 rounded-control px-2.5 py-2 text-base whitespace-nowrap transition-colors md:px-3",
                      "focus-visible:outline-petrol-soft",
                      isActive
                        ? "bg-ink-raised text-ink-text before:absolute before:inset-y-2 before:left-0 before:w-[3px] before:rounded-full before:bg-petrol-soft"
                        : "text-ink-muted hover:bg-ink-raised/60 hover:text-ink-text",
                    )
                  }
                >
                  <Icon aria-hidden="true" className="hidden size-4 sm:block" />
                  {label}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
        <UserMenu />
        <p className="hidden border-t border-ink-line px-5 py-4 text-xs text-ink-muted md:block">
          Version {__APP_VERSION__}
        </p>
      </aside>

      <main id="main" tabIndex={-1} className="min-w-0 px-5 py-8 md:px-10 md:py-10">
        <div className="mx-auto max-w-5xl">
          <Outlet />
        </div>
      </main>
    </div>
  );
}
