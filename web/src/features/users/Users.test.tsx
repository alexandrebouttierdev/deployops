import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { adminUser, callsTo, errorResponse, jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";
import { LinkNotice } from "./LinkNotice";

const base = {
  disabled: false,
  disabled_at: null,
  link_expires_at: null,
  link_expired: false,
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
};
const self = { ...base, id: adminUser.user.id, email: adminUser.user.email, role: "administrator", activated: true };
const dev = { ...base, id: "6f1c2a52-0000-4000-8000-0000000000d1", email: "dev@example.com", role: "developer", activated: true };
const pending = {
  ...base,
  id: "6f1c2a52-0000-4000-8000-0000000000d2",
  email: "new@example.com",
  role: "viewer",
  activated: false,
  link_expires_at: "2026-12-05T10:00:00Z",
};
const late = {
  ...base,
  id: "6f1c2a52-0000-4000-8000-0000000000d3",
  email: "late@example.com",
  role: "viewer",
  activated: false,
  link_expires_at: "2026-12-01T10:00:00Z",
  link_expired: true,
};
const linkUrl = "https://deploy.example.com/set-password#dop_link_secret";

describe("Password link clipboard", () => {
  const link = { user: { ...pending, role: "viewer" as const }, purpose: "activation" as const, url: linkUrl, expires_at: "2026-12-05T10:00:00Z" };

  it.each([true, false])("handles clipboard writes when permitted is %s", async (permitted) => {
    const writeText = vi.fn<Clipboard["writeText"]>();
    if (permitted) writeText.mockResolvedValue(undefined);
    else writeText.mockRejectedValue(new DOMException("Clipboard denied", "NotAllowedError"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    render(<LinkNotice link={link} onClose={() => undefined} />);

    fireEvent.click(screen.getByRole("button", { name: "Copier le lien" }));
    expect(writeText).toHaveBeenCalledWith(linkUrl);
    if (permitted) {
      expect(await screen.findByRole("button", { name: "Copié" })).toBeInTheDocument();
    } else {
      expect(await screen.findByText(/copiez la sélection/i)).toBeInTheDocument();
      const input = screen.getByDisplayValue<HTMLInputElement>(linkUrl);
      expect(input).toHaveFocus();
      expect(input.selectionEnd).toBe(linkUrl.length);
    }
  });
});

function row(email: string): HTMLElement {
  const li = within(screen.getByRole("main")).getByText(email).closest("li");
  if (!li) throw new Error(`row ${email} not found`);
  return li;
}

describe("Users", () => {
  it("lists accounts with their state; no action on one's own account", async () => {
    mockApi({ "GET /api/v1/users": () => jsonResponse(200, { items: [self, dev, pending, late] }) });
    renderRoute("/users");

    await screen.findByText("dev@example.com");
    expect(within(row("dev@example.com")).getByText("Actif")).toBeInTheDocument();
    expect(within(row("new@example.com")).getByText("En attente d'activation")).toBeInTheDocument();
    expect(within(row("new@example.com")).getByText(/lien d'activation valable jusqu'au/)).toBeInTheDocument();
    expect(within(row("late@example.com")).getByText("Lien d'activation expiré")).toBeInTheDocument();
    expect(within(row("admin@example.com")).getByText("(vous)")).toBeInTheDocument();
    expect(within(row("admin@example.com")).queryByRole("button")).not.toBeInTheDocument();
    expect(within(row("dev@example.com")).getByRole("button", { name: "Lien de réinitialisation" })).toBeInTheDocument();
    expect(within(row("new@example.com")).getByRole("button", { name: "Nouveau lien d'activation" })).toBeInTheDocument();
  });

  it("invites a user and shows the activation link once", async () => {
    let invited = false;
    const fetchMock = mockApi({
      "GET /api/v1/users": () => jsonResponse(200, { items: invited ? [self, pending] : [self] }),
      "POST /api/v1/users": () => {
        invited = true;
        return jsonResponse(201, { user: pending, purpose: "activation", url: linkUrl, expires_at: "2026-12-05T10:00:00Z" });
      },
    });
    const { user } = renderRoute("/users");

    expect(await screen.findByText(/Invitez vos collègues/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Inviter un utilisateur" }));
    await user.type(screen.getByLabelText("Adresse e-mail"), "new@example.com");
    await user.selectOptions(screen.getByLabelText("Rôle"), "viewer");
    expect(screen.getByText("Consultation seule.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Créer le compte" }));

    expect(await screen.findByLabelText("Lien d'activation")).toHaveValue(linkUrl);
    expect(await screen.findByText("new@example.com")).toBeInTheDocument();
    const [init] = callsTo(fetchMock, "POST", "/api/v1/users");
    expect(JSON.parse(init?.body as string)).toEqual({ email: "new@example.com", role: "viewer" });

    await user.click(screen.getByRole("button", { name: "Fermer" }));
    expect(screen.queryByDisplayValue(linkUrl)).not.toBeInTheDocument();
  });

  it("shows a duplicate e-mail under the field", async () => {
    mockApi({
      "GET /api/v1/users": () => jsonResponse(200, { items: [self] }),
      "POST /api/v1/users": () =>
        jsonResponse(409, {
          error: { code: "CONFLICT", message: "Un compte existe déjà.", details: [{ field: "email", message: "Cette adresse est déjà utilisée." }] },
        }),
    });
    const { user } = renderRoute("/users");
    await user.click(await screen.findByRole("button", { name: "Inviter un utilisateur" }));
    await user.type(screen.getByLabelText("Adresse e-mail"), "admin@example.com");
    await user.click(screen.getByRole("button", { name: "Créer le compte" }));
    expect(await screen.findByText("Cette adresse est déjà utilisée.")).toBeInTheDocument();
  });

  it("changes a role, disables an account and issues a reset link", async () => {
    const path = `/api/v1/users/${dev.id}`;
    const fetchMock = mockApi({
      "GET /api/v1/users": () => jsonResponse(200, { items: [self, dev] }),
      [`PATCH ${path}`]: (init) => jsonResponse(200, { ...dev, ...(JSON.parse(init.body as string) as object) }),
      [`POST ${path}/password-link`]: () =>
        jsonResponse(201, { user: dev, purpose: "reset", url: linkUrl, expires_at: "2026-12-05T10:00:00Z" }),
    });
    const { user } = renderRoute("/users");

    await user.click(await within(await waitFor(() => row("dev@example.com"))).findByRole("button", { name: "Changer le rôle" }));
    const select = screen.getByLabelText("Rôle de dev@example.com");
    expect(screen.getByRole("button", { name: "Enregistrer" })).toBeDisabled();
    await user.selectOptions(select, "viewer");
    await user.click(screen.getByRole("button", { name: "Enregistrer" }));
    await waitFor(() => {
      expect(callsTo(fetchMock, "PATCH", path)).toHaveLength(1);
    });
    expect(JSON.parse(callsTo(fetchMock, "PATCH", path)[0]?.body as string)).toEqual({ role: "viewer" });

    await user.click(await screen.findByRole("button", { name: "Désactiver" }));
    await waitFor(() => {
      expect(callsTo(fetchMock, "PATCH", path)).toHaveLength(2);
    });
    expect(JSON.parse(callsTo(fetchMock, "PATCH", path)[1]?.body as string)).toEqual({ disabled: true });

    await user.click(screen.getByRole("button", { name: "Lien de réinitialisation" }));
    expect(await screen.findByLabelText("Lien de réinitialisation")).toHaveValue(linkUrl);
  });

  it("asks for confirmation before deleting and reports the last administrator", async () => {
    const admin2 = { ...dev, role: "administrator", email: "boss@example.com" };
    const fetchMock = mockApi({
      "GET /api/v1/users": () => jsonResponse(200, { items: [self, admin2] }),
      [`DELETE /api/v1/users/${dev.id}`]: () => errorResponse(409, "CONFLICT", "Il doit rester au moins un administrateur actif."),
    });
    const { user } = renderRoute("/users");
    await user.click(await within(await waitFor(() => row("boss@example.com"))).findByRole("button", { name: "Supprimer" }));
    expect(callsTo(fetchMock, "DELETE", `/api/v1/users/${dev.id}`)).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Supprimer définitivement" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("au moins un administrateur");
  });

  it("is reserved to administrators", async () => {
    const fetchMock = mockApi({ "GET /api/v1/auth/me": () => jsonResponse(200, userWith("developer")) });
    renderRoute("/users");
    expect(await screen.findByText("Seuls les administrateurs gèrent les utilisateurs.")).toBeInTheDocument();
    expect(callsTo(fetchMock, "GET", "/api/v1/users")).toHaveLength(0);
    const nav = screen.getByRole("navigation", { name: "Navigation principale" });
    expect(within(nav).queryByRole("link", { name: "Utilisateurs" })).not.toBeInTheDocument();
  });
});

describe("Set password page", () => {
  afterEach(() => {
    window.history.replaceState(null, "", "/");
  });

  it("activates an account from the link and strips the token from the URL", async () => {
    window.history.replaceState(null, "", "/set-password#dop_link_secret");
    const fetchMock = mockApi({
      "POST /api/v1/auth/password-link/inspect": () =>
        jsonResponse(200, { email: "new@example.com", purpose: "activation", expires_at: "2026-12-05T10:00:00Z" }),
      "POST /api/v1/auth/password-link": () => new Response(null, { status: 204 }),
    });
    const { user } = renderRoute("/set-password");

    expect(await screen.findByRole("heading", { name: "Activer votre compte" })).toBeInTheDocument();
    expect(await screen.findByText("new@example.com")).toBeInTheDocument();
    expect(window.location.hash).toBe("");
    expect(JSON.parse(callsTo(fetchMock, "POST", "/api/v1/auth/password-link/inspect")[0]?.body as string)).toEqual({
      token: "dop_link_secret",
    });

    await user.type(screen.getByLabelText("Nouveau mot de passe"), "short");
    await user.type(screen.getByLabelText("Confirmation"), "other");
    await user.click(screen.getByRole("button", { name: "Enregistrer le mot de passe" }));
    expect(await screen.findByText("12 caractères au moins.")).toBeInTheDocument();
    expect(screen.getByText("Les deux saisies diffèrent.")).toBeInTheDocument();

    await user.clear(screen.getByLabelText("Nouveau mot de passe"));
    await user.type(screen.getByLabelText("Nouveau mot de passe"), "une phrase assez longue");
    await user.clear(screen.getByLabelText("Confirmation"));
    await user.type(screen.getByLabelText("Confirmation"), "une phrase assez longue");
    await user.click(screen.getByRole("button", { name: "Enregistrer le mot de passe" }));

    expect(await screen.findByRole("link", { name: "Se connecter" })).toHaveAttribute("href", "/login");
    expect(JSON.parse(callsTo(fetchMock, "POST", "/api/v1/auth/password-link")[0]?.body as string)).toEqual({
      token: "dop_link_secret",
      password: "une phrase assez longue",
    });
  });

  it("explains an invalid or used link", async () => {
    window.history.replaceState(null, "", "/set-password#dop_used");
    mockApi({
      "POST /api/v1/auth/password-link/inspect": () => errorResponse(404, "NOT_FOUND", "Ce lien n'est pas valide, a expiré ou a déjà servi."),
    });
    renderRoute("/set-password");
    expect(await screen.findByRole("alert")).toHaveTextContent("a déjà servi");
    expect(screen.queryByLabelText("Nouveau mot de passe")).not.toBeInTheDocument();
  });

  it("reports an incomplete link without calling the API", async () => {
    const fetchMock = mockApi();
    renderRoute("/set-password");
    expect(await screen.findByRole("alert")).toHaveTextContent("incomplet");
    expect(callsTo(fetchMock, "POST", "/api/v1/auth/password-link/inspect")).toHaveLength(0);
  });
});

describe("Account page", () => {
  it("changes the password and reports a wrong current password", async () => {
    let attempts = 0;
    const fetchMock = mockApi({
      "PUT /api/v1/auth/password": () => {
        attempts += 1;
        return attempts === 1
          ? jsonResponse(400, {
              error: {
                code: "VALIDATION_ERROR",
                message: "Le mot de passe actuel est incorrect.",
                details: [{ field: "current_password", message: "Le mot de passe actuel est incorrect." }],
              },
            })
          : new Response(null, { status: 204 });
      },
    });
    const { user } = renderRoute("/account");

    expect(await screen.findByRole("heading", { name: "Mon compte" })).toBeInTheDocument();
    expect(within(screen.getByRole("main")).getByText("Administrateur")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Mot de passe actuel"), "wrong");
    await user.type(screen.getByLabelText("Nouveau mot de passe"), "une phrase assez longue");
    await user.type(screen.getByLabelText("Confirmation"), "une phrase assez longue");
    await user.click(screen.getByRole("button", { name: "Changer le mot de passe" }));
    expect(await screen.findByText("Le mot de passe actuel est incorrect.")).toBeInTheDocument();
    expect(screen.getByLabelText("Mot de passe actuel")).toHaveAttribute("aria-invalid", "true");

    await user.clear(screen.getByLabelText("Mot de passe actuel"));
    await user.type(screen.getByLabelText("Mot de passe actuel"), "right");
    await user.click(screen.getByRole("button", { name: "Changer le mot de passe" }));
    expect(await screen.findByText(/Vos autres sessions ont été fermées/)).toBeInTheDocument();
    expect(JSON.parse(callsTo(fetchMock, "PUT", "/api/v1/auth/password")[1]?.body as string)).toEqual({
      current_password: "right",
      new_password: "une phrase assez longue",
    });
    expect(screen.getByLabelText("Mot de passe actuel")).toHaveValue("");
  });

  it("is reachable from the user menu", async () => {
    mockApi();
    renderRoute("/");
    expect(await screen.findByRole("link", { name: "Mon compte" })).toHaveAttribute("href", "/account");
  });
});
