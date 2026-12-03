import { expect, test } from "@playwright/test";

import { adminEmail } from "./env";
import { signIn } from "./helpers";

// Ces parcours partent sans session.
test.use({ storageState: { cookies: [], origins: [] } });

test("un mauvais mot de passe est refusé sans révéler si le compte existe", async ({ page }) => {
  await page.goto("/");
  await page.getByLabel(/e-mail/i).fill(adminEmail);
  await page.getByLabel("Mot de passe").fill("mauvais mot de passe");
  await page.getByRole("button", { name: /se connecter/i }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeVisible();
});

test("connexion, retour à la page demandée, session conservée, déconnexion", async ({ page }) => {
  await signIn(page, "/settings");
  await expect(page).toHaveURL(/\/settings$/);

  await page.reload();
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeHidden();
  await expect(page).toHaveURL(/\/settings$/);

  await page.getByRole("button", { name: /se déconnecter/i }).click();
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeVisible();
  await page.goto("/applications");
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeVisible();
});
