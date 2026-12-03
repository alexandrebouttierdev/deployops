// Constantes partagées par la configuration Playwright, les faux services et
// les parcours.
export const adminEmail = "admin@example.com";
export const adminPassword = "e2e correct horse battery";
// Session de l'administrateur partagée par les parcours (e2e/auth.setup.ts).
export const adminStorageState = new URL("../../var/e2e/admin-state.json", import.meta.url).pathname;

// Faux GitHub (API REST) et récepteur de webhooks, en HTTPS sur 127.0.0.1.
export const fakeGitHubURL = "https://127.0.0.1:18766";
export const githubToken = "e2e-github-token";
export const webhookURL = "https://127.0.0.1:18767/hook";
export const webhookReceivedURL = "https://127.0.0.1:18767/received";
export const webhookSecret = "e2e-webhook-signing-secret";
