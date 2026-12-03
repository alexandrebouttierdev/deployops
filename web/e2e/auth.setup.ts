import { test as setup } from "@playwright/test";

import { adminStorageState } from "./env";
import { signIn } from "./helpers";

// Une seule connexion pour tous les parcours : l'API limite les tentatives
// par compte (5 rafales, cmd/api/main.go), comme en production.
setup("connexion administrateur", async ({ page }) => {
  await signIn(page);
  await page.context().storageState({ path: adminStorageState });
});
