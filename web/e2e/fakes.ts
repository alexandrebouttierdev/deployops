import { createHmac, timingSafeEqual } from "node:crypto";
import { readFileSync } from "node:fs";
import type { IncomingMessage, ServerResponse } from "node:http";
import { createServer, type Server } from "node:https";

import { fakeGitHubURL, githubToken, webhookSecret } from "./env";

// Certificat généré par scripts/test/browser-e2e-server.sh (le serveur web de
// Playwright démarre avant la préparation globale) ; l'API ne fait confiance
// qu'à lui (SSL_CERT_FILE).
const tlsDir = new URL("../../var/e2e/tls/", import.meta.url);

// Faux GitHub : juste ce qu'utilise l'adaptateur de DeployOps
// (internal/infrastructure/gitprovider/github.go).
const repo = {
  id: 1001,
  full_name: "octo/boutique",
  default_branch: "main",
  clone_url: `${fakeGitHubURL}/octo/boutique.git`,
  html_url: `${fakeGitHubURL}/octo/boutique`,
  private: true,
  updated_at: "2026-11-30T10:00:00Z",
};
const sha = "0123456789abcdef0123456789abcdef01234567";

function json(res: ServerResponse, status: number, body: unknown): void {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
}

function github(req: IncomingMessage, res: ServerResponse): void {
  if (req.headers.authorization !== `Bearer ${githubToken}`) {
    json(res, 401, { message: "Bad credentials" });
    return;
  }
  const path = new URL(req.url ?? "/", "http://localhost").pathname;
  switch (path) {
    case "/user":
      json(res, 200, { id: 42, login: "octo" });
      return;
    case "/user/repos":
      json(res, 200, [repo]);
      return;
    case `/repositories/${repo.id}`:
      json(res, 200, repo);
      return;
    case `/repositories/${repo.id}/branches`:
      json(res, 200, [{ name: "main", commit: { sha }, protected: false }]);
      return;
    case `/repositories/${repo.id}/commits/main`:
      json(res, 200, {
        sha,
        html_url: `${repo.html_url}/commit/${sha}`,
        commit: { message: "Initial commit", committer: { date: "2026-11-30T10:00:00Z" }, author: { name: "Octo" } },
      });
      return;
    default:
      json(res, 404, { message: "Not Found" });
  }
}

// Récepteur de webhooks de notification : vérifie la signature HMAC
// (internal/infrastructure/notify) et garde les envois acceptés, consultables
// par les parcours sur GET /received.
const received: { event: string; title: string }[] = [];

function hooks(req: IncomingMessage, res: ServerResponse): void {
  if (req.method === "GET" && req.url === "/received") {
    json(res, 200, received);
    return;
  }
  const chunks: Buffer[] = [];
  req.on("data", (c: Buffer) => chunks.push(c));
  req.on("end", () => {
    const body = Buffer.concat(chunks);
    const ts = String(req.headers["x-deployops-timestamp"] ?? "");
    const expected = "sha256=" + createHmac("sha256", webhookSecret).update(`${ts}.`).update(body).digest("hex");
    const got = Buffer.from(String(req.headers["x-deployops-signature"] ?? ""));
    if (got.length !== expected.length || !timingSafeEqual(got, Buffer.from(expected))) {
      res.writeHead(401);
      res.end();
      return;
    }
    const doc = JSON.parse(body.toString()) as { event: string; title: string };
    received.push({ event: doc.event, title: doc.title });
    res.writeHead(204);
    res.end();
  });
}

function listen(handler: (req: IncomingMessage, res: ServerResponse) => void, port: number): Promise<Server> {
  return new Promise((resolve, reject) => {
    const server = createServer(
      { key: readFileSync(new URL("key.pem", tlsDir)), cert: readFileSync(new URL("cert.pem", tlsDir)) },
      handler,
    );
    server.once("error", reject);
    server.listen(port, "127.0.0.1", () => {
      resolve(server);
    });
  });
}

export async function startFakes(): Promise<() => Promise<void>> {
  const servers = await Promise.all([listen(github, 18766), listen(hooks, 18767)]);
  return async () => {
    await Promise.all(servers.map((s) => new Promise((resolve) => s.close(resolve))));
  };
}
