import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, get } from "node:https";
import { readFile } from "node:fs/promises";
import { randomUUID } from "node:crypto";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

// Exercise the Console deployment handler with a real Water process.
// The local TLS endpoint uses a test-only server-side session registry.
async function verifyGateway(project, input, evidence) {
  const { waterGateway } = await import(
    pathToFileURL(resolve("scripts/water-gateway.ts")).href
  );
  let handle;
  const sessions = new Map();
  const cookie = "water_test=" + randomUUID();
  const server = createServer(
    {
      cert: await readFile(process.env.NODE_EXTRA_CA_CERTS),
      key: await readFile(process.env.WATER_SMOKE_TLS_KEY),
    },
    (req, res) => handle(req, res, sessions.get(req.headers.cookie)),
  );
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  try {
    const host = "127.0.0.1:" + server.address().port;
    const origin = "https://" + host;
    handle = waterGateway(
      origin,
      Number(process.env.WATER_LOCAL_PORT),
      new Map([
        [
          project,
          {
            query: process.env.WATER_LOCAL_TOKEN,
            directory: process.env.WATER_LOCAL_DIRECTORY_TOKEN,
          },
        ],
      ]),
    );
    const base =
      origin +
      "/water/v1/projects/" +
      project +
      "/publications/" +
      evidence.publication_id;
    const send = async (suffix, expected, body, sessionCookie = cookie) => {
      const response = await fetch(base + suffix, {
        method: body ? "POST" : "GET",
        headers: {
          Origin: origin,
          "Content-Type": "application/json",
          ...(sessionCookie ? { Cookie: sessionCookie } : {}),
        },
        body: JSON.stringify(body),
        signal: AbortSignal.timeout(10000),
      });
      assert.equal(response.status, expected);
      if (expected === 200) return response.json();
      await response.body?.cancel();
    };
    await send("/elapsed", 401, input, "");
    const session = {
      principal: "fixture",
      project,
      operations: new Set(["query"]),
    };
    sessions.set(cookie, session);
    await send("/elapsed", 401, input, "water_test=unknown");
    // The deployed reverse proxy must preserve the public Host as well as Origin.
    const listURL =
      origin + "/water/v1/projects/" + project + "/elapsed-publications";
    const forwarded = get(listURL, {
      headers: { Host: "127.0.0.1", Origin: origin, Cookie: cookie },
      signal: AbortSignal.timeout(10000),
    });
    const [rejected] = await once(forwarded, "response");
    rejected.resume();
    assert.equal(rejected.statusCode, 403);
    const listed = await fetch(listURL, {
      headers: { Origin: origin, Cookie: cookie },
      redirect: "error",
      signal: AbortSignal.timeout(10000),
    });
    assert.equal(listed.status, 200);
    assert.ok(
      (await listed.json()).items.some(
        (row) => row.publication_id === evidence.publication_id,
      ),
    );
    assert.deepEqual(await send("/elapsed", 200, input), evidence);
    const path = "/dataset-bindings/";
    await send(path + evidence.start.dataset, 403);
    session.operations.add("directory");
    for (const side of [evidence.start, evidence.end]) {
      const binding = await send(path + side.dataset, 200);
      assert.equal(binding.binding_id, side.binding_id);
      assert.equal(binding.digest, side.binding_digest);
    }
    sessions.delete(cookie);
    await send("/elapsed", 401, input);
  } finally {
    server.close();
    server.closeAllConnections();
  }
}

const binding = {
  dataset: "rows",
  adapter: "postgres",
  source_ref: "pg",
  resource_ref: "fixture",
  version: "v1",
  fields: {
    project_id: "project",
    record_id: "row_id",
    occurred_at_us: "occurred",
    available_at_us: "visible",
  },
};
const input = {
  start_us: 86400000000,
  end_us: 172800000000,
  as_of_us: 172800000000,
  page: 1,
  page_size: 20,
};

async function click(page, name, path) {
  const [result] = await Promise.all([
    page.waitForResponse(
      (r) => r.request().method() === "POST" && r.url().endsWith(path),
    ),
    page.getByRole("button", { name, exact: true }).click(),
  ]);
  assert.ok(result.ok(), name + " HTTP " + result.status());
  return result.json();
}

export async function checkTemplate(page, url, project, expect, cli, http) {
  const choose = () =>
    page.getByRole("combobox", { name: "Infra 项目" }).selectOption(project);
  const open = async () => {
    await expect(page.getByLabel("定义编码")).toBeVisible();
    await choose();
    await page.getByLabel("定义编码").fill("template-check");
    await page.getByRole("button", { name: "读取草稿" }).click();
    await page.getByText("PostgreSQL 查询模板", { exact: true }).click();
  };
  await page.goto(url + "configuration");
  await open();
  await page
    .getByLabel("语义声明（YAML）")
    .fill(
      "namespace: demo\nsubject: request\nidentity: [id]\naxis: request\nstart: open\ntarget: closed",
    );
  await page.getByLabel("PG 绑定（JSON）").fill(JSON.stringify(binding));
  const { generated_sql } = await click(
    page,
    "生成候选 SQL",
    "/sql-templates/generate",
  );
  await page.getByRole("button", { name: "采用候选并替换编辑稿" }).click();
  const edited = generated_sql.replace('"occurred" DESC', '"occurred" ASC');
  assert.notEqual(edited, generated_sql);
  await page.getByLabel("SQL 编辑稿").fill(edited);
  await click(page, "生成候选 SQL", "/sql-templates/generate");
  await page.getByRole("button", { name: "保留编辑稿" }).click();
  await expect(page.getByLabel("SQL 编辑稿")).toHaveValue(edited);
  await page.getByLabel("预览参数（JSON）").fill(JSON.stringify(input));
  const preview = await click(page, "预览 SQL", "/sql-templates/preview");
  assert.deepEqual(preview.rows, [["first"], ["second"]]);
  await expect(page.locator(".water-sql pre")).toContainText("first");
  await page.getByRole("button", { name: "应用到草稿表单" }).click();
  await page.getByLabel("模板名称（留空为默认").fill("newest");
  await page.getByLabel("SQL 编辑稿").fill(generated_sql);
  const named = await click(page, "预览 SQL", "/sql-templates/preview");
  assert.equal(named.template_name, "newest");
  assert.deepEqual(named.rows, [["second"], ["first"]]);
  await page.getByRole("button", { name: "应用到草稿表单" }).click();
  for (const [dataset, clock] of [
    ["began", "occurred"],
    ["ended", "finished"],
  ]) {
    await page
      .getByRole("button", { name: "新增查询模板", exact: true })
      .click();
    await page.getByLabel("PG 绑定（JSON）").fill(
      JSON.stringify({
        ...binding,
        dataset,
        fields: {
          ...binding.fields,
          object_id: "row_id",
          record_id: "channel",
          revision: "rev",
          occurred_at_us: clock,
          retracted: "withdrawn",
          coverage_complete: "covered",
        },
      }),
    );
    await page.getByLabel("模板名称（留空为默认").fill("elapsed");
    await page
      .getByLabel("输出字段（逗号分隔）")
      .fill(
        "object_id,record_id,revision,occurred_at_us,available_at_us,retracted,coverage_complete",
      );
    await page.getByLabel("过滤字段（逗号分隔）").fill("object_id");
    await click(page, "生成候选 SQL", "/sql-templates/generate");
    await page.getByRole("button", { name: "采用候选并替换编辑稿" }).click();
    await page.getByRole("button", { name: "应用到草稿表单" }).click();
  }
  await page.getByLabel("起点数据集").fill("began");
  await page.getByLabel("终点数据集").fill("ended");
  const { definition_id } = await click(
    page,
    "保存草稿",
    "/definitions/template-check/draft",
  );
  const elapsedInput = {
    object_id: "first",
    start_us: input.start_us,
    end_us: input.end_us,
    as_of_us: input.as_of_us,
  };
  await page.getByLabel("试算对象编号").fill(elapsedInput.object_id);
  await page.getByLabel("试算窗口开始（微秒）").fill(String(input.start_us));
  await page.getByLabel("试算窗口结束（微秒）").fill(String(input.end_us));
  await page.getByLabel("试算可知截止（微秒）").fill(String(input.as_of_us));
  const trial = await click(
    page,
    "试算耗时",
    "/definitions/template-check/draft/elapsed",
  );
  assert.equal(trial.elapsed_us, 7);
  const { publication_id } = await click(
    page,
    "发布当前修订",
    "/definitions/" + definition_id + "/publications",
  );
  const elapsed = cli(
    ["query", "--mode", "current-elapsed", project, definition_id],
    elapsedInput,
  );
  assert.equal(elapsed.elapsed_us, 7);
  assert.equal(elapsed.publication_id, publication_id);
  assert.deepEqual(
    elapsed,
    await http(
      "/v1/projects/" + project + "/definitions/" + definition_id + "/elapsed",
      elapsedInput,
    ),
  );
  await page.reload();
  await open();
  await page.getByRole("button", { name: "编辑 rows" }).click();
  await expect(page.getByLabel("生成基线")).toHaveValue(generated_sql);
  await expect(page.getByLabel("SQL 编辑稿")).toHaveValue(edited);

  await page.getByRole("button", { name: "编辑命名模板 newest" }).click();
  await expect(page.getByLabel("SQL 编辑稿")).toHaveValue(generated_sql);
  await page.goto(url + "statistics");
  await expect(
    page.getByRole("heading", { name: "PG 统计", exact: true }),
  ).toBeVisible();
  await choose();
  await expect(page.getByRole("combobox", { name: "Infra 项目" })).toHaveValue(
    project,
  );
  await page.getByLabel("定义 ID").fill(definition_id);
  await page.getByLabel("PG 数据集").fill("rows");
  await page.getByText("查询已发布的 PG 模板", { exact: true }).click();
  await page.getByLabel("模板开始").fill(String(input.start_us));
  await page.getByLabel("模板结束").fill(String(input.end_us));
  await page.getByLabel("模板可知截止").fill(String(input.as_of_us));
  const path =
    "/v1/projects/" +
    project +
    "/definitions/" +
    definition_id +
    "/sql-results/rows";
  await expect(
    page.getByRole("button", { name: "读取模板结果" }),
  ).toBeEnabled();
  const result = await click(page, "读取模板结果", "/water" + path);
  assert.deepEqual(result, { ...preview, publication_id });
  assert.deepEqual(
    result,
    cli(
      ["query", "--mode", "sql-results", project, definition_id, "rows"],
      input,
    ),
  );
  assert.deepEqual(result, await http(path, input));
  await expect(
    page.getByRole("table", { name: "已发布模板结果" }).locator("td"),
  ).toHaveText(["first", "second"]);
  await page.getByLabel("查询模板名称").fill("newest");
  const alternate = await click(page, "读取模板结果", "/water" + path);
  assert.deepEqual(alternate, { ...named, publication_id });
  assert.deepEqual(
    alternate,
    cli(["query", "--mode", "sql-results", project, definition_id, "rows"], {
      ...input,
      template_name: "newest",
    }),
  );

  await page.goto(url + "observations");
  await expect(
    page.getByRole("heading", { name: "对象与度量", exact: true }),
  ).toBeVisible();
  const listed = page.waitForResponse((r) =>
    r.url().endsWith("/elapsed-publications"),
  );
  await choose();
  const response = await listed;
  assert.equal(response.status(), 200, await response.text());
  const list = await response.json();
  assert.ok(
    list.items.some((row) => row.publication_id === publication_id),
    JSON.stringify(list),
  );
  await page
    .getByRole("combobox", { name: "查询方式", exact: true })
    .selectOption("publication");
  await page
    .getByRole("combobox", { name: "发布版本" })
    .selectOption(publication_id);
  for (const [name, value] of [
    ["对象编号", "first"],
    ["窗口开始（微秒）", input.start_us],
    ["窗口结束（微秒）", input.end_us],
    ["可知截止（微秒）", input.as_of_us],
  ])
    await page.getByLabel(name, { exact: true }).fill(String(value));
  const evidence = await click(
    page,
    "查询耗时",
    "/publications/" + publication_id + "/elapsed",
  );
  assert.equal(evidence.elapsed_us, 7);
  const sources = page.locator(".water-evidence");
  await expect(sources).toHaveCount(2);
  for (const [index, side] of [evidence.start, evidence.end].entries()) {
    assert.equal(side.adapter, "postgres");
    const source = sources.nth(index);
    await source.locator("summary").click();
    await expect(source.getByText("PG 数据源", { exact: true })).toBeVisible();
    await expect(source.getByText("映射版本", { exact: true })).toBeVisible();
    await expect(source.locator("dd")).toContainText([side.service, side.contract]);
  }
  await verifyGateway(project, elapsedInput, evidence);
  await page.getByRole("button", { name: "查看发布配置" }).click();
  await expect(
    page.getByText("绑定 ID 和摘要与本次证据一致。", { exact: true }),
  ).toHaveCount(2);
  await expect(page.getByText(/PG 来源 .*模板 elapsed/)).toHaveCount(2);

  const [download] = await Promise.all([
    page.waitForEvent("download"),
    page
      .getByRole("button", { name: "下载本次结果与证据", exact: true })
      .click(),
  ]);
  const saved = await download.path();
  assert.ok(saved);
  await page.goto(url + "configuration");
  await open();
  await page.getByText("复核已发布的来源绑定", { exact: true }).click();
  await page.getByLabel("按已知发布 ID 复核").check();
  await page.getByLabel("导入耗时证据 JSON").setInputFiles(saved);
  await page.getByRole("button", { name: /使用起点证据/ }).click();
  await expect(page.getByLabel("复核来源")).toHaveValue("postgres");
  await page.getByRole("button", { name: "读取指定发布绑定" }).click();
  await expect(
    page.getByText("绑定 ID 和摘要与留存证据一致。", { exact: true }),
  ).toBeVisible();
}
