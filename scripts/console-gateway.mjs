// The verified session and upstream selection are supplied by this test.
// Water's actual Console adapter handles the request and credentials.
import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer } from "node:http";
import { resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { pathToFileURL } from "node:url";

const entry = resolve(process.argv[2], "scripts/water-gateway.ts");
const { waterGateway } = await import(pathToFileURL(entry).href);
const chunks = [];
for await (const chunk of process.stdin) chunks.push(chunk);
const { upstreams, token, key, id, body } = JSON.parse(Buffer.concat(chunks));
const session = { principal: "offline", project: "demo", operations: new Set(["evolution"]) };
let route = 0;
const front = createServer((req, res) => handlers[route](req, res, session));
front.listen(0, "127.0.0.1");
await once(front, "listening");
const host = "127.0.0.1:" + front.address().port;
const origin = "https://" + host;
const handlers = upstreams.map((base) =>
  waterGateway(origin, Number(new URL(base).port), new Map([["demo", { evolution: token }]])),
);

async function call(path, status, payload, extra = {}) {
  const res = await fetch("http://" + host + "/water/v1/" + path, {
    method: payload === undefined ? "GET" : "POST",
    headers: { origin, "Content-Type": "application/json", ...extra },
    body: JSON.stringify(payload),
    signal: AbortSignal.timeout(5000),
  });
  assert.equal(res.status, status, path);
  assert.equal(res.headers.get("cache-control"), "no-store");
  return res.json();
}

try {
  const submit = "tasks/evolution";
  const run = "runs/" + id;
  const headers = { Prefer: "respond-async", "Idempotency-Key": key };
  await call(submit, 400, body, { "Idempotency-Key": key });
  await call(submit, 400, body, { Prefer: "respond-async" });
  await call(submit, 400, body, { ...headers, "Idempotency-Key": "one,two" });
  const retries = await Promise.all(Array.from({ length: 8 }, () => call(submit, 202, body, headers)));
  for (const receipt of retries) assert.deepEqual(receipt, { run_id: id });
  await call(submit, 409, { ...body, as_of_us: 50 }, headers);
  route = 1;
  await call(run, 404);
  await call(run + "/cancel", 404, {});
  route = 0;
  for (let i = 0; ; i++) {
    const receipt = await call(run, 200);
    assert.equal(receipt.run_id, id);
    if (receipt.state === "succeeded") {
      assert.equal(receipt.result.final_state, "listed");
      assert.equal(receipt.result.as_of_us, 45);
      break;
    }
    assert.ok(i < 100 && ["queued", "running"].includes(receipt.state));
    await delay(50);
  }
} finally {
  front.close();
  front.closeAllConnections();
}
