// Loopback mount for the deployment adapter. Vite serves UI assets only.
// The browser receives a session cookie, never a Water credential.
import assert from "node:assert/strict";
import { createHash, randomUUID, X509Certificate } from "node:crypto";
import { once } from "node:events";
import { readFile } from "node:fs/promises";
import { createServer } from "node:https";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

export async function mountConsole(vite, env) {
  const { waterGateway } = await import(
    pathToFileURL(resolve("scripts/water-gateway.ts")).href
  );
  const cert = await readFile(env.NODE_EXTRA_CA_CERTS);
  const key = await readFile(env.WATER_SMOKE_TLS_KEY);
  const spki = new X509Certificate(cert).publicKey.export({
    type: "spki",
    format: "der",
  });
  const pin = createHash("sha256").update(spki).digest("base64");
  const session = {
    principal: "parity",
    project: env.WATER_LOCAL_PROJECT,
    operations: new Set(["query", "directory", "evolution"]),
  };
  const cookie = randomUUID();
  const routes = new Set();
  let gateway;
  const server = createServer({ cert, key }, (req, res) => {
    if (!req.url.startsWith("/water/")) return vite.middlewares(req, res);
    const authenticated = req.headers.cookie === "water_test=" + cookie;
    if (authenticated) routes.add(req.method + " " + req.url.split("?")[0]);
    gateway(req, res, authenticated ? session : undefined);
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const close = () => {
    server.close();
    server.closeAllConnections();
  };
  const origin = "https://127.0.0.1:" + server.address().port;
  try {
    gateway = waterGateway(origin, Number(env.WATER_LOCAL_PORT), new Map([
      [session.project, {
        query: env.WATER_SMOKE_QUERY_TOKEN,
        directory: env.WATER_LOCAL_DIRECTORY_TOKEN,
        evolution: env.WATER_LOCAL_EVOLUTION_TOKEN,
      }],
    ]));
    const denied = await fetch(origin + "/water/v1/runs/unknown");
    assert.equal(denied.status, 401);
    await denied.text();
  } catch (error) {
    close();
    throw error;
  }
  return {
    close,
    origin,
    pin,
    async authenticate(page) {
      await page.context().addCookies([{
        url: origin, name: "water_test", value: cookie,
        secure: true, httpOnly: true, sameSite: "Strict",
      }]);
    },
    verify() {
      assert.ok(routes.has("POST /water/v1/tasks/evolution"));
      assert.ok([...routes].some((r) => r.startsWith("GET /water/v1/runs/")));
      assert.ok([...routes].some((r) => r.endsWith("/counts/requests")));
      assert.ok([...routes].some((r) => r.includes("/analysis/")));
    },
  };
}
