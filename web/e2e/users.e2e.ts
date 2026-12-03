import { expect, test, type Browser, type Page } from "@playwright/test";

// Gestion des utilisateurs (ADR-015) : l'administrateur invite un lecteur,
// qui choisit son mot de passe avec le lien puis ne voit que ce que son rôle
// permet. Les parcours précédents ont créé l'application « Boutique ».
test.describe.configure({ mode: "serial" });

const viewerEmail = "lecteur@example.com";
const viewerPassword = "lecteur e2e phrase de passe";
let activationLink = "";

// newVisitor ouvre un navigateur sans session, comme la personne invitée.
async function newVisitor(browser: Browser): Promise<Page> {
  const context = await browser.newContext({ storageState: { cookies: [], origins: [] }, locale: "fr-FR" });
  return context.newPage();
}

async function signInAs(page: Page, email: string, password: string): Promise<void> {
  await page.goto("/login");
  await page.getByLabel(/e-mail/i).fill(email);
  await page.getByLabel("Mot de passe").fill(password);
  await page.getByRole("button", { name: /se connecter/i }).click();
}

test("l'administrateur invite un lecteur et obtient un lien d'activation", async ({ page }) => {
  await page.goto("/users");
  await page.getByRole("button", { name: "Inviter un utilisateur" }).click();
  await page.getByLabel("Adresse e-mail").fill(viewerEmail);
  await page.getByLabel("Rôle").selectOption({ label: "Lecteur" });
  await page.getByRole("button", { name: "Créer le compte" }).click();

  const link = page.getByLabel("Lien d'activation");
  await expect(link).toHaveValue(/\/set-password#[A-Za-z0-9_-]{40,}$/);
  activationLink = await link.inputValue();
  const row = page.getByRole("listitem").filter({ hasText: viewerEmail });
  await expect(row.getByText("En attente d'activation")).toBeVisible();
});

test("le compte non activé ne se connecte pas ; le lien sert une seule fois", async ({ browser }) => {
  const page = await newVisitor(browser);
  await signInAs(page, viewerEmail, viewerPassword);
  await expect(page.getByRole("alert")).toBeVisible();

  await page.goto(activationLink);
  await expect(page.getByRole("heading", { name: "Activer votre compte" })).toBeVisible();
  await expect(page.getByText(viewerEmail)).toBeVisible();
  // Le jeton quitte l'adresse affichée dès l'ouverture.
  await expect(page).toHaveURL(/\/set-password$/);
  await page.getByLabel("Nouveau mot de passe").fill(viewerPassword);
  await page.getByLabel("Confirmation").fill(viewerPassword);
  await page.getByRole("button", { name: "Enregistrer le mot de passe" }).click();
  await page.getByRole("link", { name: "Se connecter" }).click();

  const again = await newVisitor(browser);
  await again.goto(activationLink);
  await expect(again.getByRole("alert")).toBeVisible();
  await expect(again.getByLabel("Nouveau mot de passe")).toHaveCount(0);
});

test("le lecteur consulte sans pouvoir modifier", async ({ browser }) => {
  const page = await newVisitor(browser);
  await signInAs(page, viewerEmail, viewerPassword);
  await expect(page.getByRole("heading", { name: "Connexion à DeployOps" })).toBeHidden();

  const nav = page.getByRole("navigation", { name: "Navigation principale" });
  await expect(nav.getByRole("link", { name: "Applications" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Utilisateurs" })).toHaveCount(0);
  await expect(nav.getByRole("link", { name: "Connexions Git" })).toHaveCount(0);

  await page.goto("/applications");
  await page.getByRole("link", { name: "Boutique" }).click();
  await expect(page.getByRole("heading", { name: "Boutique", level: 1 })).toBeVisible();
  await expect(page.getByRole("button", { name: /Déployer/ })).toHaveCount(0);
  await page.goto("/applications");
  await expect(page.getByRole("link", { name: "Nouvelle application" })).toHaveCount(0);

  // L'API applique le rôle, quel que soit l'écran.
  const res = await page.request.get("/api/v1/users");
  expect(res.status()).toBe(403);
});

test("désactiver le compte ferme ses sessions ; l'audit retrace la gestion", async ({ page, browser }) => {
  const viewer = await newVisitor(browser);
  await signInAs(viewer, viewerEmail, viewerPassword);
  await expect(viewer.getByRole("heading", { name: "Connexion à DeployOps" })).toBeHidden();

  await page.goto("/users");
  const row = page.getByRole("listitem").filter({ hasText: viewerEmail });
  await expect(row.getByText("Actif")).toBeVisible();
  await row.getByRole("button", { name: "Désactiver" }).click();
  await expect(row.getByText("Désactivé")).toBeVisible();

  expect((await viewer.request.get("/api/v1/auth/me")).status()).toBe(401);

  await page.goto("/audit");
  const entries = page.getByRole("table", { name: "Entrées du journal d'audit" });
  for (const action of ["Utilisateur invité", "Mot de passe choisi avec un lien", "Accès d'un utilisateur modifié"]) {
    await expect(entries.getByRole("row").filter({ hasText: action }).first()).toBeVisible();
  }
  await expect(page.locator("body")).not.toContainText(activationLink.split("#")[1] ?? "#");
});
