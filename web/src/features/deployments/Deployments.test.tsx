import { act, renderHook, screen, waitFor, within } from "@testing-library/react";
import { callsTo, errorResponse, jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";
import { useDeploymentLogs } from "./api";

const appId = "1d3c8a9e-0000-4000-8000-0000000000bb";
const depId = "7a6b3c2d-0000-4000-8000-0000000000cc";

const steps = (overrides: Record<string, string> = {}) =>
  ["prepare", "clone", "build", "scan", "deploy", "verify"].map((name) => ({
    name,
    status: overrides[name] ?? "pending",
    started_at: null,
    ended_at: null,
    error_summary: "",
  }));

const deployment = (status: string, extra: Record<string, unknown> = {}) => ({
  id: depId,
  application_id: appId,
  environment: "production",
  status,
  trigger: "manual",
  triggered_by: null,
  source_deployment_id: null,
  branch: "main",
  commit_sha: "6dcb09b5b57875f334f61aebed695e2e4193db5e",
  commit_message: "Fix login",
  image_ref: "",
  image_digest: "",
  error_summary: "",
  steps: steps(),
  queued_at: "2026-12-02T10:00:00Z",
  started_at: null,
  finished_at: null,
  cancel_requested: false,
  security_gate: null,
  has_sbom: false,
  config: { slug: "mon-api", build_context: ".", dockerfile_path: "Dockerfile", container_port: 8080, health_check_path: "" },
  compose_file: "",
  ...extra,
});

const app = {
  id: appId,
  slug: "mon-api",
  name: "Mon API",
  description: "",
  repository: { git_connection_id: "6f1c2a52-0000-4000-8000-0000000000aa", external_id: "42", full_name: "acme/api", default_branch: "main", web_url: "https://x" },
  build_context: ".",
  dockerfile_path: "Dockerfile",
  container_port: 8080,
  health_check_path: "",
  environments: [{ environment: "production", branch: "main", auto_deploy: false, compose_project: "dop-mon-api-production", updated_at: "2026-12-02T10:00:00Z" }],
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
};

const appRoutes = {
  [`GET /api/v1/applications/${appId}`]: () => jsonResponse(200, app),
  [`GET /api/v1/applications/${appId}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
  [`GET /api/v1/applications/${appId}/webhook`]: () =>
    jsonResponse(200, { provider: "github", configured: false, secret_updated_at: null, path: "/x", url: null, deliveries: [] }),
};

describe("Deployment page", () => {
  it("shows steps, a failure reason and the logs", async () => {
    const fetchMock = mockApi({
      [`GET /api/v1/deployments/${depId}`]: () =>
        jsonResponse(200, deployment("failed", { error_summary: "Le build de l'image a échoué", steps: steps({ prepare: "succeeded", clone: "succeeded", build: "failed", scan: "skipped", deploy: "skipped", verify: "skipped" }) })),
      [`GET /api/v1/deployments/${depId}/logs`]: () =>
        jsonResponse(200, {
          items: [
            { seq: 1, step: "build", stream: "stdout", line: "#5 RUN npm ci", created_at: "2026-12-02T10:00:01Z" },
            { seq: 2, step: "build", stream: "system", line: "Échec : Le build de l'image a échoué", created_at: "2026-12-02T10:00:02Z" },
          ],
        }),
    });
    renderRoute(`/deployments/${depId}`);

    expect(await screen.findByRole("heading", { level: 1, name: "Déploiement Production" })).toBeInTheDocument();
    expect(screen.getByText("Échoué")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Le build de l'image a échoué");
    const stepsPanel = screen.getByRole("region", { name: "Étapes" });
    expect(within(stepsPanel).getByText("Build de l'image").closest("li")).toHaveTextContent("Échouée");
    expect(within(stepsPanel).getByText("Analyse de sécurité").closest("li")).toHaveTextContent("Non exécutée");
    const logs = await screen.findByRole("list", { name: "Logs du déploiement" });
    expect(within(logs).getByText("#5 RUN npm ci")).toBeInTheDocument();
    expect(callsTo(fetchMock, "GET", `/api/v1/deployments/${depId}/logs`)).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Annuler" })).not.toBeInTheDocument();
  });

  it("follows a running deployment and can cancel it", async () => {
    let cancelled = false;
    const fetchMock = mockApi({
      [`GET /api/v1/deployments/${depId}`]: () =>
        jsonResponse(200, deployment(cancelled ? "cancelled" : "building", { steps: steps({ prepare: "succeeded", clone: "succeeded", build: "running" }) })),
      [`GET /api/v1/deployments/${depId}/logs`]: () => jsonResponse(200, { items: [] }),
      [`POST /api/v1/deployments/${depId}/cancel`]: () => {
        cancelled = true;
        return jsonResponse(200, deployment("cancelled"));
      },
    });
    const { user } = renderRoute(`/deployments/${depId}`);

    expect(await screen.findByText("En attente des premières lignes…")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Annuler" }));
    expect(await screen.findByText("Annulé")).toBeInTheDocument();
    expect(callsTo(fetchMock, "POST", `/api/v1/deployments/${depId}/cancel`)).toHaveLength(1);
  });

  it("starts the redeployment's logs from the beginning after confirmation", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const newId = "7a6b3c2d-0000-4000-8000-0000000000dd";
    const log = { step: "deploy", stream: "stdout", created_at: "2026-12-02T10:00:01Z" };
    const fetchMock = mockApi({
      [`GET /api/v1/deployments/${depId}`]: () =>
        jsonResponse(200, deployment("succeeded", { image_ref: "deployops/mon-api:6dcb09b5b578-7a6b3c2d", image_digest: "sha256:" + "a".repeat(64), compose_file: "name: \"dop-mon-api-production\"\n" })),
      [`GET /api/v1/deployments/${depId}/logs`]: () => jsonResponse(200, { items: [{ ...log, seq: 42, line: "Ancienne version" }] }),
      [`POST /api/v1/deployments/${depId}/redeploy`]: () => jsonResponse(202, deployment("queued", { id: newId, trigger: "redeploy" })),
      [`GET /api/v1/deployments/${newId}`]: () => jsonResponse(200, deployment("queued", { id: newId, trigger: "redeploy" })),
      [`GET /api/v1/deployments/${newId}/logs`]: () => jsonResponse(200, { items: [] }),
      [`GET /api/v1/deployments/${newId}/logs?after=0`]: () => jsonResponse(200, { items: [{ ...log, seq: 1, line: "Nouvelle version" }] }),
    });
    const { user, router } = renderRoute(`/deployments/${depId}`);

    expect(await screen.findByText("sha256:" + "a".repeat(64))).toBeInTheDocument();
    expect(screen.getByText(/dop-mon-api-production/)).toBeInTheDocument();
    expect(await screen.findByText("Ancienne version")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Redéployer cette version" }));
    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/deployments/${newId}`);
    });
    await waitFor(() => {
      const firstLogRequest = fetchMock.mock.calls.find(([url]) => url.includes(`/deployments/${newId}/logs?`));
      expect(firstLogRequest?.[0]).toBe(`/api/v1/deployments/${newId}/logs?after=0`);
    });
    expect(await screen.findByText("Nouvelle version")).toBeInTheDocument();
    expect(screen.queryByText("Ancienne version")).not.toBeInTheDocument();
  });

  it("explains an unknown deployment", async () => {
    mockApi({ [`GET /api/v1/deployments/${depId}`]: () => errorResponse(404, "NOT_FOUND", "Déploiement introuvable.") });
    renderRoute(`/deployments/${depId}`);
    expect(await screen.findByRole("heading", { name: "Déploiement introuvable" })).toBeInTheDocument();
  });
});

it("aborts a previous deployment's log request and discards a late response", async () => {
  const newId = "7a6b3c2d-0000-4000-8000-0000000000dd";
  const log = { seq: 1, step: "deploy", stream: "stdout", created_at: "2026-12-02T10:00:01Z" };
  let replyToOldRequest: (response: Response) => void = () => undefined;
  const oldResponse = new Promise<Response>((resolve) => { replyToOldRequest = resolve; });
  const fetchMock = mockApi({
    [`GET /api/v1/deployments/${depId}/logs`]: () => oldResponse,
    [`GET /api/v1/deployments/${newId}/logs?after=0`]: () => jsonResponse(200, { items: [{ ...log, line: "Nouvelle version" }] }),
  });
  const { result, rerender } = renderHook(({ id }) => useDeploymentLogs(id, false), { initialProps: { id: depId } });
  const [oldRequest] = callsTo(fetchMock, "GET", `/api/v1/deployments/${depId}/logs`);

  rerender({ id: newId });
  expect(oldRequest?.signal?.aborted).toBe(true);
  await waitFor(() => {
    expect(result.current.lines.map((line) => line.line)).toEqual(["Nouvelle version"]);
  });
  await act(async () => {
    replyToOldRequest(jsonResponse(200, { items: [{ ...log, line: "Ancienne version" }] }));
    await oldResponse;
  });
  expect(result.current.lines.map((line) => line.line)).toEqual(["Nouvelle version"]);
});

describe("Deployments panel", () => {
  it("lists the history and starts a deployment", async () => {
    const fetchMock = mockApi({
      ...appRoutes,
      [`GET /api/v1/applications/${appId}/deployments`]: () =>
        jsonResponse(200, { items: [deployment("succeeded")], page: 1, per_page: 10, total: 1 }),
      [`POST /api/v1/applications/${appId}/environments/production/deployments`]: () => jsonResponse(202, deployment("queued")),
      [`GET /api/v1/deployments/${depId}`]: () => jsonResponse(200, deployment("queued")),
      [`GET /api/v1/deployments/${depId}/logs`]: () => jsonResponse(200, { items: [] }),
    });
    const { user, router } = renderRoute(`/applications/${appId}`);

    const panel = await screen.findByRole("region", { name: "Déploiements" });
    expect(await within(panel).findByText("Fix login")).toBeInTheDocument();
    expect(within(panel).getByText("Réussi")).toBeInTheDocument();

    await user.click(within(panel).getByRole("button", { name: "Déployer Production" }));
    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/deployments/${depId}`);
    });
    expect(callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/deployments`)).toHaveLength(1);
  });

  it("does not offer deployment to viewers", async () => {
    mockApi({
      ...appRoutes,
      "GET /api/v1/auth/me": () => jsonResponse(200, userWith("viewer")),
      [`GET /api/v1/applications/${appId}/deployments`]: () => jsonResponse(200, { items: [], page: 1, per_page: 10, total: 0 }),
    });
    renderRoute(`/applications/${appId}`);
    expect(await screen.findByText("Aucun déploiement pour l'instant.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Déployer/ })).not.toBeInTheDocument();
  });
});
