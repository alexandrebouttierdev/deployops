import { screen, waitFor, within } from "@testing-library/react";
import { jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";

const entries = [
  {
    id: 2, occurred_at: "2026-12-03T10:00:00Z", actor_id: "568b4f88-6536-4707-b479-1e4c3e2a5b8c", actor_email: "admin@example.com",
    action: "variable.set", resource_type: "application", resource_id: "1d3c8a9e-0000-4000-8000-0000000000bb", outcome: "success",
    status_code: 200, client_ip: "203.0.113.7", request_id: "req-42", details: { environment: "production", key: "DB_PASSWORD" },
  },
  {
    id: 1, occurred_at: "2026-12-03T09:00:00Z", actor_id: null, actor_email: "mallory@example.com", action: "auth.login",
    resource_type: "session", resource_id: "", outcome: "denied", status_code: 401, client_ip: "198.51.100.9", request_id: "req-41", details: {},
  },
];

describe("Audit log", () => {
  it("lists actions with their actor, target and outcome", async () => {
    const fetchMock = mockApi({ "GET /api/v1/audit-logs": () => jsonResponse(200, { items: entries, page: 1, per_page: 50, total: 2 }) });
    const { user } = renderRoute("/audit");
    const table = await screen.findByRole("table", { name: "Entrées du journal d'audit" });
    const rows = within(table).getAllByRole("row");
    expect(rows[1]).toHaveTextContent("Variable enregistrée");
    expect(rows[1]).toHaveTextContent("environment production · key DB_PASSWORD");
    expect(rows[1]).toHaveTextContent("Réussie · 200");
    expect(rows[2]).toHaveTextContent("Connexion");
    expect(rows[2]).toHaveTextContent("mallory@example.com");
    expect(rows[2]).toHaveTextContent("Refusée · 401");

    await user.selectOptions(screen.getByLabelText("Type d'action"), "variable");
    await waitFor(() => {
      expect(fetchMock.mock.calls.some(([url]) => url.includes("action=variable"))).toBe(true);
    });
    expect(screen.getByRole("link", { name: /Journal d'audit/ })).toBeInTheDocument();
  });

  it("is hidden from developers", async () => {
    mockApi({ "GET /api/v1/auth/me": () => jsonResponse(200, userWith("developer")) });
    renderRoute("/applications");
    expect(await screen.findByRole("link", { name: /Applications/ })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Journal d'audit/ })).not.toBeInTheDocument();
  });
});
