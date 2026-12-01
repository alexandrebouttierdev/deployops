import { screen, waitFor } from "@testing-library/react";
import { jsonResponse, renderRoute } from "@/test/render";
import { loginSchema } from "./schemas";

describe("loginSchema", () => {
  it("trims the email and accepts valid credentials", () => {
    expect(loginSchema.parse({ email: "  admin@example.com ", password: "x" })).toEqual({
      email: "admin@example.com",
      password: "x",
    });
  });

  it.each([
    [{ email: "", password: "x" }, "Saisissez votre adresse e-mail."],
    [{ email: "nope", password: "x" }, "Cette adresse e-mail n'est pas valide."],
    [{ email: "a@example.com", password: "" }, "Saisissez votre mot de passe."],
  ])("rejects %o", (input, message) => {
    const result = loginSchema.safeParse(input);
    expect(result.success).toBe(false);
    expect(result.error?.issues[0]?.message).toBe(message);
  });
});

describe("LoginForm", () => {
  it("shows validation errors without calling the API", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { user } = renderRoute("/login");

    await user.click(screen.getByRole("button", { name: "Se connecter" }));

    expect(await screen.findByText("Saisissez votre adresse e-mail.")).toBeInTheDocument();
    expect(screen.getByText("Saisissez votre mot de passe.")).toBeInTheDocument();
    expect(screen.getByLabelText("Adresse e-mail")).toHaveAttribute("aria-invalid", "true");
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("explains rejected credentials", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() =>
        Promise.resolve(jsonResponse(401, { error: { code: "UNAUTHORIZED", message: "Non authentifié.", details: [] } })),
      ),
    );
    const { user } = renderRoute("/login");

    await user.type(screen.getByLabelText("Adresse e-mail"), "admin@example.com");
    await user.type(screen.getByLabelText("Mot de passe"), "wrong");
    await user.click(screen.getByRole("button", { name: "Se connecter" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Adresse e-mail ou mot de passe incorrect.");
  });

  it("explains an unreachable server", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
    const { user } = renderRoute("/login");

    await user.type(screen.getByLabelText("Adresse e-mail"), "admin@example.com");
    await user.type(screen.getByLabelText("Mot de passe"), "secret");
    await user.click(screen.getByRole("button", { name: "Se connecter" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Le serveur DeployOps ne répond pas.");
  });

  it("posts the credentials and opens the dashboard on success", async () => {
    const fetchMock = vi.fn((url: string) =>
      Promise.resolve(url.endsWith("/auth/login") ? new Response(null, { status: 204 }) : jsonResponse(200, { status: "ready", checks: [] })),
    );
    vi.stubGlobal("fetch", fetchMock);
    const { user, router } = renderRoute("/login");

    await user.type(screen.getByLabelText("Adresse e-mail"), "admin@example.com");
    await user.type(screen.getByLabelText("Mot de passe"), "secret");
    await user.click(screen.getByRole("button", { name: "Se connecter" }));

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/");
    });
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/v1/auth/login");
    expect(JSON.parse(init.body as string)).toEqual({ email: "admin@example.com", password: "secret" });
  });
});
