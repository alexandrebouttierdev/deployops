import { screen, waitFor, within } from "@testing-library/react";
import {
  callsTo,
  errorResponse,
  jsonResponse,
  mockApi,
  renderRoute,
  userWith,
} from "@/test/render";

const channel = {
  id: "7c9e6679-7425-40de-944b-e07fc1f90ae7",
  kind: "webhook",
  name: "CI",
  settings: { url: "https://hooks.example.com/deployops" },
  events: ["deployment.failed", "task.failed"],
  enabled: true,
  has_secret: true,
  last_status: "failed",
  last_error: "webhook: HTTP 404",
  last_sent_at: "2026-12-03T10:00:00Z",
  created_at: "2026-12-01T10:00:00Z",
  updated_at: "2026-12-01T10:00:00Z",
};
const events = [
  "deployment.succeeded",
  "deployment.failed",
  "deployment.blocked",
  "certificate.expiring",
  "certificate.failed",
  "task.failed",
];
const list =
  (items: unknown[], email = false) =>
  () =>
    jsonResponse(200, { items, email_enabled: email, events });

function body(init: RequestInit | undefined): Record<string, unknown> {
  return JSON.parse(init?.body as string) as Record<string, unknown>;
}

describe("Notifications", () => {
  it("lists channels without their secret and sends a test", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [] }),
      "GET /api/v1/notification-channels": list([channel]),
      [`POST /api/v1/notification-channels/${channel.id}/test`]: () =>
        jsonResponse(200, { ...channel, last_status: "ok", last_error: "" }),
    });
    const { user } = renderRoute("/settings");
    const panel =
      (await screen.findByRole("heading", { name: "Notifications" })).closest(
        "section",
      ) ?? document.body;
    const item = await within(panel).findByText("CI");
    const li = item.closest("li") as HTMLElement;
    expect(li).toHaveTextContent(
      "Webhook HTTP · https://hooks.example.com/deployops",
    );
    expect(li).toHaveTextContent(
      "Déploiement échoué · Tâche planifiée en échec",
    );
    expect(li).toHaveTextContent("webhook: HTTP 404");

    await user.click(
      within(li).getByRole("button", { name: "Envoyer un test" }),
    );
    expect(
      await within(li).findByText("Notification de test envoyée."),
    ).toBeInTheDocument();
    expect(
      callsTo(
        fetchMock,
        "POST",
        `/api/v1/notification-channels/${channel.id}/test`,
      ),
    ).toHaveLength(1);
  });

  it("creates a Telegram channel with its token", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [] }),
      "GET /api/v1/notification-channels": list([]),
      "POST /api/v1/notification-channels": (init) =>
        jsonResponse(201, {
          ...channel,
          kind: "telegram",
          name: "Équipe",
          settings: { chat_id: "-100123" },
          ...{ events: body(init).events },
        }),
    });
    const { user } = renderRoute("/settings");
    await user.click(
      await screen.findByRole("button", { name: "Ajouter un canal" }),
    );
    const form = within(
      screen.getByText("Nouveau canal").closest("form") as HTMLElement,
    );
    await user.selectOptions(form.getByLabelText("Type"), "telegram");
    expect(
      form.getByRole("option", { name: "E-mail (SMTP non configuré)" }),
    ).toBeDisabled();
    await user.type(form.getByLabelText("Nom"), "Équipe");

    // Missing token and conversation.
    await user.click(form.getByRole("button", { name: "Enregistrer" }));
    expect(await form.findByText("Requis.")).toBeInTheDocument();
    expect(
      callsTo(fetchMock, "POST", "/api/v1/notification-channels"),
    ).toHaveLength(0);

    await user.type(
      form.getByLabelText("Identifiant de la conversation"),
      "-100123",
    );
    await user.type(
      form.getByLabelText("Jeton du bot Telegram"),
      "123456789:AAH-abcdefghijklmnopqrstuvwxyz012345",
    );
    await user.click(form.getByLabelText("Déploiement réussi"));
    await user.click(form.getByRole("button", { name: "Enregistrer" }));
    await waitFor(() => {
      expect(
        callsTo(fetchMock, "POST", "/api/v1/notification-channels"),
      ).toHaveLength(1);
    });
    const sent = body(
      callsTo(fetchMock, "POST", "/api/v1/notification-channels")[0],
    );
    expect(sent).toEqual({
      kind: "telegram",
      name: "Équipe",
      settings: { chat_id: "-100123" },
      events: [
        "deployment.succeeded",
        "deployment.failed",
        "deployment.blocked",
        "certificate.failed",
        "task.failed",
      ],
      enabled: true,
      secret: "123456789:AAH-abcdefghijklmnopqrstuvwxyz012345",
    });
  });

  it("keeps the stored secret when editing and shows server errors", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [] }),
      "GET /api/v1/notification-channels": list([channel], true),
      [`PATCH /api/v1/notification-channels/${channel.id}`]: () =>
        errorResponse(
          409,
          "CONFLICT",
          "Un canal de notification porte déjà ce nom.",
        ),
    });
    const { user } = renderRoute("/settings");
    await user.click(await screen.findByRole("button", { name: "Modifier" }));
    const form = within(
      screen.getByText("Modifier CI").closest("form") as HTMLElement,
    );
    expect(form.getByLabelText("Type")).toBeDisabled();
    expect(
      form.getByLabelText(
        "Secret de signature (16 caractères au moins) (laisser vide pour conserver)",
      ),
    ).toHaveValue("");
    await user.click(form.getByRole("button", { name: "Enregistrer" }));
    expect(
      await form.findByText("Un canal de notification porte déjà ce nom."),
    ).toBeInTheDocument();
    const sent = body(
      callsTo(
        fetchMock,
        "PATCH",
        `/api/v1/notification-channels/${channel.id}`,
      )[0],
    );
    expect(sent).not.toHaveProperty("secret");
    expect(sent).not.toHaveProperty("kind");
  });

  it("is hidden from developers", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/auth/me": () => jsonResponse(200, userWith("developer")),
      "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [] }),
    });
    renderRoute("/settings");
    expect(
      await screen.findByRole("heading", { name: "Fournisseurs DNS" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "Notifications" }),
    ).not.toBeInTheDocument();
    expect(
      callsTo(fetchMock, "GET", "/api/v1/notification-channels"),
    ).toHaveLength(0);
  });
});
