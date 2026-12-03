import type { RouteObject } from "react-router";
import { AppLayout } from "@/components/layout/AppLayout";
import { RequireAuth } from "@/features/auth/RequireAuth";
import { AccountPage } from "@/pages/AccountPage";
import { ApplicationDetailPage } from "@/pages/ApplicationDetailPage";
import { AuditPage } from "@/pages/AuditPage";
import { ApplicationsPage } from "@/pages/ApplicationsPage";
import { DashboardPage } from "@/pages/DashboardPage";
import { DeploymentPage } from "@/pages/DeploymentPage";
import { GitConnectionsPage } from "@/pages/GitConnectionsPage";
import { LoginPage } from "@/pages/LoginPage";
import { NewApplicationPage } from "@/pages/NewApplicationPage";
import { NotFoundPage } from "@/pages/NotFoundPage";
import { SetPasswordPage } from "@/pages/SetPasswordPage";
import { SettingsPage } from "@/pages/SettingsPage";
import { UsersPage } from "@/pages/UsersPage";

/**
 * Application routes. Shared by the browser router and the tests. Every
 * route but /login and /set-password (authenticated by its link) requires a
 * session.
 */
export const routes: RouteObject[] = [
  { path: "/login", element: <LoginPage /> },
  { path: "/set-password", element: <SetPasswordPage /> },
  {
    element: <RequireAuth />,
    children: [
      {
        element: <AppLayout />,
        children: [
          { index: true, element: <DashboardPage /> },
          { path: "applications", element: <ApplicationsPage /> },
          { path: "applications/new", element: <NewApplicationPage /> },
          { path: "applications/:id", element: <ApplicationDetailPage /> },
          { path: "git", element: <GitConnectionsPage /> },
          { path: "deployments/:id", element: <DeploymentPage /> },
          { path: "settings", element: <SettingsPage /> },
          { path: "audit", element: <AuditPage /> },
          { path: "users", element: <UsersPage /> },
          { path: "account", element: <AccountPage /> },
          { path: "*", element: <NotFoundPage /> },
        ],
      },
    ],
  },
];
