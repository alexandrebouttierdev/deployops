import { expect, type Page } from "@playwright/test";

import { adminEmail, adminPassword } from "./env";

// signIn ouvre path, passe par l'écran de connexion et attend le retour sur path.
export async function signIn(page: Page, path = "/"): Promise<void> {
  await page.goto(path);
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeVisible();
  await page.getByLabel(/e-mail/i).fill(adminEmail);
  await page.getByLabel("Mot de passe").fill(adminPassword);
  await page.getByRole("button", { name: /se connecter/i }).click();
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeHidden();
}
