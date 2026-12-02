import { screen, waitFor } from "@testing-library/react";
import { adminUser, callsTo, errorResponse, jsonResponse, mockApi, renderRoute } from "@/test/render";
import { loginSchema } from "./schemas";

const signedOut = { "GET /api/v1/auth/me": () => errorResponse(401, "UNAUTHORIZED", "Authentification requise.") };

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

async function fillAndSubmit(user: ReturnType<typeof renderRoute>["user"], password = "correct horse battery") {
  await user.type(await screen.findByLabelText("Adresse e-mail"), "admin@example.com");
  await user.type(screen.getByLabelText("Mot de passe"), password);
  await user.click(screen.getByRole("button", { name: "Se connecter" }));
}

describe("LoginForm", () => {
  it("shows validation errors without calling the login API", async () => {
    const fetchMock = mockApi(signedOut);
    const { user } = renderRoute("/login");

    await user.click(await screen.findByRole("button", { name: "Se connecter" }));

    expect(await screen.findByText("Saisissez votre adresse e-mail.")).toBeInTheDocument();
    expect(screen.getByText("Saisissez votre mot de passe.")).toBeInTheDocument();
    expect(screen.getByLabelText("Adresse e-mail")).toHaveAttribute("aria-invalid", "true");
    expect(callsTo(fetchMock, "POST", "/api/v1/auth/login")).toHaveLength(0);
  });

  it("explains rejected credentials and stays on the page", async () => {
    mockApi({
      ...signedOut,
      "POST /api/v1/auth/login": () => errorResponse(401, "UNAUTHORIZED", "Adresse e-mail ou mot de passe incorrect."),
    });
    const { user, router } = renderRoute("/login");

    await fillAndSubmit(user, "wrong");

    expect(await screen.findByRole("alert")).toHaveTextContent("Adresse e-mail ou mot de passe incorrect.");
    expect(router.state.location.pathname).toBe("/login");
  });

  it("explains throttling", async () => {
    mockApi({ ...signedOut, "POST /api/v1/auth/login": () => errorResponse(429, "RATE_LIMITED", "Trop de tentatives.") });
    const { user } = renderRoute("/login");

    await fillAndSubmit(user);

    expect(await screen.findByRole("alert")).toHaveTextContent("Patientez quelques instants");
  });

  it("explains an unreachable server", async () => {
    mockApi({ ...signedOut, "POST /api/v1/auth/login": () => Promise.reject(new TypeError("Failed to fetch")) });
    const { user } = renderRoute("/login");

    await fillAndSubmit(user);

    expect(await screen.findByRole("alert")).toHaveTextContent("Le serveur DeployOps ne répond pas.");
  });

  it("posts the credentials as JSON and opens the dashboard with the user", async () => {
    const fetchMock = mockApi({ ...signedOut, "POST /api/v1/auth/login": () => jsonResponse(200, adminUser) });
    const { user, router } = renderRoute("/login");

    await fillAndSubmit(user);

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/");
    });
    expect(await screen.findByText("admin@example.com")).toBeInTheDocument();

    const [init] = callsTo(fetchMock, "POST", "/api/v1/auth/login");
    expect(init?.credentials).toBe("include");
    expect((init?.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    expect(JSON.parse(init?.body as string)).toEqual({ email: "admin@example.com", password: "correct horse battery" });
  });

  it("returns to the requested page after sign-in", async () => {
    mockApi({ ...signedOut, "POST /api/v1/auth/login": () => jsonResponse(200, adminUser) });
    const { user, router } = renderRoute("/login?next=%2Fsettings");

    await fillAndSubmit(user);

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/settings");
    });
  });

  it("leaves the sign-in page when a session already exists", async () => {
    mockApi();
    const { router } = renderRoute("/login?next=%2Fapplications");

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/applications");
    });
  });
});
