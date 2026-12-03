import { expect, test } from "@playwright/test";

import { fakeGitHubURL, githubToken, webhookReceivedURL, webhookSecret, webhookURL } from "./env";

// Parcours critiques, dans l'ordre d'une première prise en main : chaque étape
// s'appuie sur la précédente (même base, vidée au lancement). Session de
// l'administrateur ouverte par e2e/auth.setup.ts.
test.describe.configure({ mode: "serial" });

const secretValue = "valeur-tres-secrete-e2e";

test("connecter un compte GitHub", async ({ page }) => {
  await page.goto("/git");
  await page.getByRole("button", { name: "Connecter un compte" }).click();
  const form = page.getByRole("region", { name: "Nouvelle connexion" });
  await form.getByLabel("Nom").fill("GitHub e2e");
  const apiURL = form.getByLabel("URL de l'API (instance auto-hébergée)");
  await apiURL.fill("http://127.0.0.1:18766");
  await form.getByLabel("Token d'accès").fill(githubToken);
  await form.getByRole("button", { name: "Connecter", exact: true }).click();
  // Le formulaire exige HTTPS avant tout appel.
  await expect(form.getByText("Saisissez une URL HTTPS")).toBeVisible();

  await apiURL.fill(fakeGitHubURL);
  await form.getByRole("button", { name: "Connecter", exact: true }).click();
  const accounts = page.getByRole("region", { name: "Comptes connectés" });
  const account = accounts.getByRole("listitem").filter({ hasText: "GitHub e2e" });
  await expect(account).toContainText("GitHub · octo");
  await expect(account).toContainText("Active");
  await expect(page.getByRole("region", { name: "Nouvelle connexion" })).toBeHidden();
  // Le token n'est jamais réaffiché.
  await expect(page.locator("body")).not.toContainText(githubToken);
});

test("créer une application, une variable secrète et lancer un déploiement", async ({ page }) => {
  await page.goto("/applications/new");
  await page.getByLabel("Nom", { exact: true }).fill("Boutique");
  await page.getByLabel("Connexion Git").selectOption({ label: "GitHub e2e (GitHub · octo)" });
  await page.getByLabel("Dépôt").selectOption({ label: "octo/boutique (privé)" });
  await expect(page.getByLabel("Branche Production")).toHaveValue("main");
  await page.getByLabel("Port du conteneur").fill("3000");
  await page.getByRole("button", { name: "Créer l'application" }).click();

  await expect(page.getByRole("heading", { name: "Boutique", level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/\/applications\/[0-9a-f-]{36}$/);
  await expect(page.getByRole("link", { name: "octo/boutique" })).toBeVisible();
  const environments = page.getByRole("region", { name: "Environnements" });
  await expect(environments).toContainText("Branche main · projet Compose dop-boutique-production");

  // Variable secrète : enregistrée, masquée, jamais renvoyée par l'API.
  const vars = page.getByRole("region", { name: "Variables d'environnement" });
  await vars.getByLabel("Nom").fill("API_TOKEN");
  await vars.getByLabel("Valeur").fill(secretValue);
  await vars.getByRole("checkbox", { name: /Secret/ }).check();
  await vars.getByRole("button", { name: "Enregistrer" }).click();
  await expect(vars.getByRole("status")).toContainText("API_TOKEN enregistrée");
  const variable = vars.getByRole("listitem").filter({ hasText: "API_TOKEN" });
  await expect(variable).toContainText("Valeur masquée");
  await expect(vars.getByLabel("Valeur")).toHaveValue("");
  await page.reload();
  await expect(variable).toContainText("Valeur masquée");
  await expect(page.locator("body")).not.toContainText(secretValue);

  // Déploiement manuel : mis en file au commit de la branche (aucun Worker ne
  // tourne pendant ces tests), puis annulé.
  await page.getByRole("button", { name: "Déployer Production" }).click();
  await expect(page.getByRole("heading", { name: "Déploiement Production", level: 1 })).toBeVisible();
  const main = page.getByRole("main");
  await expect(main).toContainText("Manuel · branche main · commit 0123456789ab · Initial commit");
  await expect(main).toContainText("En file");
  await main.getByRole("button", { name: "Annuler" }).click();
  await expect(main).toContainText("Annulé");
  await expect(main.getByRole("button", { name: "Annuler" })).toBeHidden();
});

test("ajouter un canal webhook et envoyer une notification de test signée", async ({ page, request }) => {
  await page.goto("/settings");
  const notif = page.getByRole("region", { name: "Notifications" });
  await notif.getByRole("button", { name: "Ajouter un canal" }).click();
  await expect(notif.getByLabel("Type")).toHaveValue("webhook");
  await notif.getByLabel("Nom").fill("Équipe");
  await notif.getByLabel("URL du webhook").fill(webhookURL);
  await notif.getByLabel(/Secret de signature/).fill(webhookSecret);
  await notif.getByRole("button", { name: "Enregistrer" }).click();

  const channel = notif.getByRole("listitem").filter({ hasText: "Équipe" });
  await expect(channel).toContainText(`Webhook HTTP · ${webhookURL}`);
  await channel.getByRole("button", { name: "Envoyer un test" }).click();
  await expect(channel.getByRole("status")).toContainText("Notification de test envoyée.");
  await expect(channel).toContainText("Dernier envoi réussi");
  await expect(page.locator("body")).not.toContainText(webhookSecret);

  // Le récepteur n'accepte que les envois dont la signature HMAC est valide.
  const res = await request.get(webhookReceivedURL, { ignoreHTTPSErrors: true });
  expect(res.ok()).toBe(true);
  expect(await res.json()).toContainEqual(expect.objectContaining({ event: "test" }));
});

test("le journal d'audit retrace les actions, sans les valeurs saisies", async ({ page }) => {
  await page.goto("/audit");
  const entries = page.getByRole("table", { name: "Entrées du journal d'audit" });
  for (const action of [
    "Connexion Git ajoutée",
    "Application créée",
    "Variable enregistrée",
    "Déploiement",
    "Canal de notification ajouté",
    "Notification de test",
  ]) {
    await expect(entries.getByRole("row").filter({ hasText: action }).first()).toBeVisible();
  }
  for (const value of [githubToken, secretValue, webhookSecret]) {
    await expect(page.locator("body")).not.toContainText(value);
  }

  await page.getByLabel("Type d'action").selectOption({ label: "Variables" });
  await expect(entries.getByRole("row").filter({ hasText: "Variable enregistrée" })).toHaveCount(1);
  await expect(entries.getByRole("row").filter({ hasText: "Application créée" })).toHaveCount(0);
});
