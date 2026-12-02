import { screen, waitFor, within } from "@testing-library/react";
import { callsTo, jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";

const appId = "1d3c8a9e-0000-4000-8000-0000000000bb";
const depId = "7a6b3c2d-0000-4000-8000-0000000000cc";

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

const defaultPolicy = {
  mode: "enforce",
  scanners: ["gitleaks", "hadolint", "semgrep", "trivy", "grype", "syft"],
  required_scanners: [],
  max_findings: { critical: 0 },
  block_on_secrets: true,
};

const appRoutes = {
  [`GET /api/v1/applications/${appId}`]: () => jsonResponse(200, app),
  [`GET /api/v1/applications/${appId}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
  [`GET /api/v1/applications/${appId}/deployments`]: () => jsonResponse(200, { items: [], page: 1, per_page: 10, total: 0 }),
  [`GET /api/v1/applications/${appId}/domains`]: () => jsonResponse(200, { items: [] }),
  "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [] }),
  [`GET /api/v1/applications/${appId}/webhook`]: () =>
    jsonResponse(200, { provider: "github", configured: false, secret_updated_at: null, path: "/x", url: null, deliveries: [] }),
  [`GET /api/v1/applications/${appId}/security-policy`]: () => jsonResponse(200, { policy: defaultPolicy, is_default: true, updated_at: null }),
};

const steps = ["prepare", "clone", "build", "scan", "deploy", "verify"].map((name, i) => ({
  name,
  status: i < 3 ? "succeeded" : i === 3 ? "failed" : "skipped",
  started_at: null,
  ended_at: null,
  error_summary: "",
}));

const blocked = {
  id: depId,
  application_id: appId,
  environment: "production",
  status: "blocked",
  trigger: "manual",
  triggered_by: null,
  source_deployment_id: null,
  branch: "main",
  commit_sha: "6dcb09b5b57875f334f61aebed695e2e4193db5e",
  commit_message: "Add config",
  image_ref: "deployops/mon-api:6dcb09b5b578-7a6b3c2d",
  image_digest: "sha256:" + "a".repeat(64),
  error_summary: "Bloqué par le Security Gate : 1 secret détecté : règle github-pat dans config/prod.env:2",
  steps,
  queued_at: "2026-12-02T10:00:00Z",
  started_at: "2026-12-02T10:00:01Z",
  finished_at: "2026-12-02T10:01:00Z",
  cancel_requested: false,
  security_gate: { status: "failed", summary: "1 secret détecté : règle github-pat dans config/prod.env:2" },
  has_sbom: true,
  config: { slug: "mon-api", build_context: ".", dockerfile_path: "Dockerfile", container_port: 8080, health_check_path: "" },
  compose_file: "",
};

const report = {
  gate: { status: "failed", summary: "1 secret détecté : règle github-pat dans config/prod.env:2", policy: defaultPolicy },
  has_sbom: true,
  scans: [
    { scanner: "gitleaks", version: "8.30.1", status: "succeeded", started_at: "2026-12-02T10:00:10Z", finished_at: "2026-12-02T10:00:10Z", counts: { critical: 1 }, findings_stored: 1, components: 0, error: "" },
    { scanner: "grype", version: "0.121.3", status: "failed", started_at: "2026-12-02T10:00:10Z", finished_at: "2026-12-02T10:00:20Z", counts: {}, findings_stored: 0, components: 0, error: "code de sortie 1 : base inaccessible" },
    { scanner: "syft", version: "1.57.1", status: "succeeded", started_at: "2026-12-02T10:00:20Z", finished_at: "2026-12-02T10:00:22Z", counts: {}, findings_stored: 0, components: 96, error: "" },
  ],
};

const finding = (severity: string, rule: string, extra: Record<string, string> = {}) => ({
  scanner: "trivy",
  category: "vulnerability",
  severity,
  rule_id: rule,
  title: "Prototype pollution",
  component: "lodash",
  version: "4.17.15",
  fixed_version: "4.17.19",
  location: "package-lock.json",
  reference: "https://avd.aquasec.com/nvd/" + rule.toLowerCase(),
  ...extra,
});

describe("Security policy", () => {
  it("shows the default policy and saves a stricter one", async () => {
    const fetchMock = mockApi({
      ...appRoutes,
      [`PUT /api/v1/applications/${appId}/security-policy`]: (init) =>
        jsonResponse(200, { policy: JSON.parse(init.body as string) as unknown, is_default: false, updated_at: "2026-12-02T11:00:00Z" }),
    });
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Politique de sécurité" });
    expect(await within(panel).findByText("Politique par défaut")).toBeInTheDocument();
    expect(within(panel).getByLabelText("Exécuter Grype")).toBeChecked();
    expect(within(panel).getByLabelText("Grype requis")).not.toBeChecked();

    await user.click(within(panel).getByLabelText("Exécuter Grype"));
    expect(within(panel).getByLabelText("Grype requis")).toBeDisabled();
    await user.click(within(panel).getByLabelText("Trivy requis"));
    await user.type(within(panel).getByLabelText("Élevée"), "5");
    await user.click(within(panel).getByRole("button", { name: "Enregistrer la politique" }));

    expect(await within(panel).findByText(/s'applique aux prochains déploiements/)).toBeInTheDocument();
    const [init] = callsTo(fetchMock, "PUT", `/api/v1/applications/${appId}/security-policy`);
    expect(JSON.parse(init?.body as string)).toEqual({
      mode: "enforce",
      scanners: ["gitleaks", "hadolint", "semgrep", "trivy", "syft"],
      required_scanners: ["trivy"],
      block_on_secrets: true,
      max_findings: { critical: 0, high: 5 },
    });
  });

  it("rejects an invalid maximum", async () => {
    const fetchMock = mockApi(appRoutes);
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Politique de sécurité" });
    await user.type(await within(panel).findByLabelText("Moyenne"), "-1");
    await user.click(within(panel).getByRole("button", { name: "Enregistrer la politique" }));
    expect(await within(panel).findByText("Entier positif, ou vide pour illimité.")).toBeInTheDocument();
    expect(callsTo(fetchMock, "PUT", `/api/v1/applications/${appId}/security-policy`)).toHaveLength(0);
  });

  it("is read-only for viewers", async () => {
    mockApi({ ...appRoutes, "GET /api/v1/auth/me": () => jsonResponse(200, userWith("viewer")) });
    renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Politique de sécurité" });
    expect(await within(panel).findByLabelText("Exécuter Trivy")).toBeDisabled();
    expect(within(panel).queryByRole("button", { name: "Enregistrer la politique" })).not.toBeInTheDocument();
  });
});

describe("Deployment security report", () => {
  it("explains a blocked deployment with scanners, findings and the SBOM", async () => {
    const fetchMock = mockApi({
      [`GET /api/v1/deployments/${depId}`]: () => jsonResponse(200, blocked),
      [`GET /api/v1/deployments/${depId}/logs`]: () => jsonResponse(200, { items: [] }),
      [`GET /api/v1/deployments/${depId}/security`]: () => jsonResponse(200, report),
      [`GET /api/v1/deployments/${depId}/security/findings`]: () => {
        return jsonResponse(200, {
          items: [
            finding("critical", "github-pat", { scanner: "gitleaks", category: "secret", title: "GitHub token", component: "", version: "", fixed_version: "", location: "config/prod.env:2", reference: "" }),
            finding("high", "CVE-2020-8203"),
          ],
          total: 60,
        });
      },
    });
    const { user } = renderRoute(`/deployments/${depId}`);
    expect(await screen.findByText("Bloqué")).toBeInTheDocument();
    expect(screen.getAllByRole("alert")[0]).toHaveTextContent("Bloqué par le Security Gate : 1 secret détecté");

    const panel = await screen.findByRole("region", { name: "Sécurité" });
    expect(await within(panel).findByText("Security Gate : bloquant")).toBeInTheDocument();
    expect(within(panel).getByText(/Politique appliquée : bloquante · seuils : critique ≤ 0 · secrets bloquants/)).toBeInTheDocument();
    expect(within(panel).getByText("Échec : code de sortie 1 : base inaccessible")).toBeInTheDocument();
    expect(within(panel).getByText("96 composants")).toBeInTheDocument();
    expect(within(panel).getByRole("link", { name: /SBOM/ })).toHaveAttribute("href", `/api/v1/deployments/${depId}/sbom`);

    const findings = within(panel).getByRole("region", { name: "Constats" });
    expect(await within(findings).findByText("config/prod.env:2")).toBeInTheDocument();
    expect(within(findings).getByRole("link", { name: /CVE-2020-8203/ })).toHaveAttribute("href", "https://avd.aquasec.com/nvd/cve-2020-8203");
    expect(within(findings).getByText("lodash@4.17.15 → 4.17.19 · package-lock.json")).toBeInTheDocument();

    await user.click(within(findings).getByRole("button", { name: "Critique" }));
    await waitFor(() => {
      expect(fetchMock.mock.calls.some(([url]) => url.includes("severity=critical"))).toBe(true);
    });
    await user.click(within(findings).getByRole("button", { name: "Suivants" }));
    await waitFor(() => {
      expect(fetchMock.mock.calls.some(([url]) => url.includes("offset=25"))).toBe(true);
    });
  });

  it("hides the report until the gate ran", async () => {
    const fetchMock = mockApi({
      [`GET /api/v1/deployments/${depId}`]: () => jsonResponse(200, { ...blocked, status: "building", security_gate: null, has_sbom: false, error_summary: "" }),
      [`GET /api/v1/deployments/${depId}/logs`]: () => jsonResponse(200, { items: [] }),
    });
    renderRoute(`/deployments/${depId}`);
    expect(await screen.findByRole("heading", { level: 1, name: "Déploiement Production" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Sécurité" })).not.toBeInTheDocument();
    expect(callsTo(fetchMock, "GET", `/api/v1/deployments/${depId}/security`)).toHaveLength(0);
  });
});
