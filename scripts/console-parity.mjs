// Run through scripts/test-catalog.ps1 -ConsoleSmoke with the sibling frontend as cwd.
import { mountConsole } from "./console-https.mjs";
import { checkPeriodAnalysis } from "./console-analysis.mjs";
import { checkSnapshots } from "./console-snapshot.mjs";
import { checkTrackPages } from "./console-track.mjs";
import { checkStatistics, checkStrictCoverage, checkSliceReturn } from "./console-statistics.mjs";
import assert from "node:assert/strict";
import { checkTemplate } from "./console-template.mjs";
import { checkMembers } from "./console-members.mjs";
import { compareAssignmentTrend, observeAnalysis } from "./console-related.mjs";
import { checkAssignments } from "./console-assignment.mjs";
import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { pathToFileURL } from "node:url";

const load = createRequire(resolve("package.json"));
const { chromium, expect } = load("@playwright/test");
const { createServer } = await import(pathToFileURL(load.resolve("vite")).href);
const env = process.env;
const base = "http://127.0.0.1:" + env.WATER_LOCAL_PORT;
const token = env.WATER_LOCAL_TOKEN;
const project = env.WATER_LOCAL_PROJECT;
const def = env.WATER_SMOKE_DEFINITION;
const countsPath = `/v1/projects/${project}/definitions/${def}/counts/requests`;

function invokeCLI(args, input) {
  const proc = spawnSync(env.WATER_SMOKE_CLI, args, {
    input: JSON.stringify(input),
    encoding: "utf8",
    timeout: 12000,
    windowsHide: true,
    env: { ...env, WATER_BASE_URL: base, WATER_TOKEN: token },
  });
  if (proc.error) throw proc.error;
  return proc;
}

function cli(args, input) {
  const proc = invokeCLI(args, input);
  assert.equal(proc.status, 0, proc.stderr);
  return JSON.parse(proc.stdout);
}

async function http(path, input, asyncRun = false) {
  const headers = {
    Authorization: "Bearer " + token,
    "Content-Type": "application/json",
  };
  if (asyncRun) {
    headers.Prefer = "respond-async";
    headers["Idempotency-Key"] = randomUUID();
  }
  const response = await fetch(base + path, {
    method: input ? "POST" : "GET",
    headers,
    body: JSON.stringify(input),
    signal: AbortSignal.timeout(10000),
  });
  assert.equal(response.status, asyncRun ? 202 : 200, path);
  return response.json();
}

async function completed(id, read) {
  assert.ok(id);
  for (let i = 0; i < 40; i++) {
    const run = await read(id);
    assert.equal(run.run_id, id);
    if (run.state === "succeeded") return run.result;
    assert.ok(["queued", "running", "pending"].includes(run.state), run.state);
    await delay(100);
  }
  throw Error("run did not finish: " + id);
}

async function evolution(page, url) {
  await page.goto(url + "evolution");
  const publication = env.WATER_SMOKE_PUBLICATION;
  const start = 28800000000,
    end = 39600000000;
  for (const [name, value] of [
    ["发布 ID", publication],
    ["轨迹数据集", "changes"],
    ["对象键（JSON 数组）", '["device"]'],
    ["开始（微秒）", String(start)],
    ["结束（微秒）", String(end)],
  ]) {
    await page.getByLabel(name, { exact: true }).fill(value);
  }
  for (const cutoff of [36899999999, 36900000000, 36899999999, 36960000000]) {
    await compareTrack(page, {
      publication,
      source: "changes",
      values: ["device"],
      window_start_us: start,
      window_end_us: end,
      as_of_us: cutoff,
    });
  }
  await checkTrackPages(page, expect);
}

async function compareTrack(page, input) {
  const path = "/v1/tasks/evolution";
  await page.getByLabel("可知截止（可选）").fill(String(input.as_of_us));
  const [submission, response] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith("/water" + path)),
    page.waitForResponse(
      async (r) =>
        r.url().includes("/water/v1/runs/") &&
        (await r.json()).state === "succeeded",
    ),
    page.getByRole("button", { name: /查询轨迹|刷新轨迹/ }).click(),
  ]);
  assert.deepEqual(submission.request().postDataJSON(), input);
  const status = await response.json();
  assert.equal(status.run_id, (await submission.json()).run_id);
  const { run_id: cliID } = cli(["run", "start", randomUUID()], input);
  const { run_id: httpID } = await http(path, input, true);
  assert.equal(new Set([status.run_id, cliID, httpID]).size, 3);
  assert.deepEqual(
    await completed(cliID, (id) => cli(["run", "show", id])),
    status.result,
  );
  assert.deepEqual(
    await completed(httpID, (id) => http("/v1/runs/" + id)),
    status.result,
  );
  assert.equal(status.result.as_of_us, input.as_of_us);
  assert.deepEqual(
    status.result.applied.map((c) => c.id),
    input.as_of_us < 36900000000 ? ["start"] : ["start", "stop"],
  );
  const track = page.locator(".track-page");
  await expect(track).toContainText(status.run_id);
  await expect(track).toContainText(
    input.as_of_us === 36960000000 ? "cover-2" : "cover-1",
  );
  await expect(track).toContainText(
    input.as_of_us === 36900000000 ? "3600000000 微秒" : "完整耗时未知。",
  );
}

async function statistics(page, url) {
  await page.goto(url + "statistics");
  await page
    .getByRole("combobox", { name: "Infra 项目" })
    .selectOption(project);
  for (const [name, value] of [
    ["定义 ID", def],
    ["PG 数据集", "requests"],
    ["业务日", "1970-01-02"],
    ["时区", "UTC"],
  ]) {
    await page.getByLabel(name, { exact: true }).fill(value);
  }
  await page.getByRole("button", { name: "查询统计" }).click();
  await expect(page.getByRole("definition").first()).toHaveText("2");
  const path = countsPath + "/trend";
  async function compareTrend(action) {
    const [response] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith("/water" + path)),
      action(),
    ]);
    assert.equal(response.status(), 200);
    const result = await response.json();
    const query = response.request().postDataJSON();
    assert.equal(query.day, "1970-01-02");
    assert.equal(query.time_zone, "UTC");
    assert.equal(result.publication_id, env.WATER_SMOKE_STATS_PUBLICATION);
    assert.equal(result.delta, 1);
    // The initial request lets Water choose the cutoff. Replay it verbatim.
    const input = { ...query, as_of_us: result.as_of_us };
    assert.deepEqual(cli(["analyze", project, def, "requests"], input), result);
    assert.deepEqual(await http(path, input), result);
    return { query, result };
  }

  const panel = page.getByRole("region", { name: "业务日趋势" });
  const total = await compareTrend(() =>
    panel.getByRole("button", { name: "对比前一业务日" }).click(),
  );
  assert.equal(total.result.previous.count, 1);
  assert.equal(total.result.current.count, 2);
  assert.equal(total.result.change_percent, "100.00");
  await expect(panel).toContainText("涨跌幅 100.00%");
  const grouped = await compareTrend(() =>
    panel.getByLabel("分组维度").selectOption("channel"),
  );
  assert.equal(grouped.query.as_of_us, total.result.as_of_us);
  assert.equal(grouped.query.group_by, "channel");
  assert.deepEqual(
    grouped.result.groups.map((g) => [g.value, g.previous, g.current]).sort(),
    [
      ["x", 1, 1],
      ["y", 0, 1],
    ],
  );
  const newChannel = panel.getByRole("row").filter({ hasText: /^y/ });
  await expect(newChannel.getByRole("cell")).toHaveText([
    "y",
    "0",
    "1",
    "1",
    "下钻",
  ]);
  const drill = await compareTrend(() =>
    newChannel.getByRole("button", { name: "下钻" }).click(),
  );
  assert.equal(drill.query.as_of_us, total.result.as_of_us);
  assert.deepEqual(drill.query.slice, { channel: "y" });
  assert.equal(drill.result.previous.count, 0);
  assert.equal(drill.result.current.count, 1);
  assert.equal(drill.result.reason, "zero_baseline");
  assert.equal(drill.result.change_percent, undefined);
  await expect(panel).toContainText("上期为零，涨跌幅无法计算");
  await expect(panel).not.toContainText("100.00%");
}

// The source is immutable during this run. Each UI refresh can resolve a new
// visibility cutoff. Replay that cutoff and discard only the request timestamp.
async function statisticsScope(page, action, filters, expected) {
  const path = countsPath;
  const [summary, details] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith("/water" + path)),
    page.waitForResponse((r) => r.url().endsWith("/water" + path + "/details")),
    action(),
  ]);
  assert.equal(summary.status(), 200);
  assert.deepEqual(summary.request().postDataJSON(), filters);
  const { queried_at_us, ...result } = await summary.json();
  assert.ok(Number.isSafeInteger(queried_at_us));
  assert.equal(result.publication_id, env.WATER_SMOKE_STATS_PUBLICATION);
  if (expected.assignment?.assignment_at_event) {
    assert.equal(result.coverage.complete, false);
    assert.equal(result.coverage.watermark_us, 381840000000);
  } else {
    assert.equal(result.coverage.complete, expected.assignment ? null : true);
  }
  assert.deepEqual(result.assignment, expected.assignment);
  if (expected.assignment) assert.equal(result.as_of_us, filters.as_of_us);
  await checkStatistics({ page, expect, result, expected });
  const query = { ...filters, as_of_us: result.as_of_us };
  const compare = (raw) => {
    const { queried_at_us: clock, ...data } = raw;
    assert.ok(Number.isSafeInteger(clock));
    assert.deepEqual(data, result);
  };
  compare(cli(["query", "--mode", "count", project, def, "requests"], query));
  compare(
    cli(
      [
        "query",
        "--mode",
        "published-count",
        project,
        result.publication_id,
        "requests",
      ],
      query,
    ),
  );
  compare(await http(path, query));
  checkStrictCoverage({ cli, project, def, query, result });
  await compareFacts(page, details, query, 1, 20, expected.ids);
  return query;
}

async function compareFacts(page, response, query, index, size, ids) {
  const { as_of_us, ...filters } = query;
  assert.equal(response.status(), 200);
  const params = {
    ...(filters.structure_at_us === undefined && !filters.assignment_at_event
      ? filters
      : query),
    page: index,
    page_size: size,
  };
  assert.deepEqual(response.request().postDataJSON(), params);
  const { queried_at_us, ...facts } = await response.json();
  assert.ok(Number.isSafeInteger(queried_at_us));
  assert.equal(facts.as_of_us, params.as_of_us ?? queried_at_us);
  assert.ok(facts.start_us < facts.end_us);
  const input = { ...params, as_of_us: facts.as_of_us };
  const path = countsPath + "/details";
  assert.equal(facts.publication_id, env.WATER_SMOKE_STATS_PUBLICATION);
  assert.equal(facts.page, index);
  assert.deepEqual(
    facts.rows.map((row) => row.record_id),
    ids.slice((index - 1) * size, index * size),
  );
  assert.equal(facts.has_more, index * size < ids.length);
  for (const { queried_at_us: at, ...view } of [
    cli(["query", "--mode", "details", project, def, "requests"], input),
    await http(path, input),
  ]) {
    assert.ok(Number.isSafeInteger(at));
    assert.deepEqual(view, facts);
  }
  const region = page.getByRole("region", { name: "统计事实明细" });
  if (facts.rows.length) {
    await expect(region.locator("tbody tr td:first-child")).toHaveText(
      ids.slice((index - 1) * size, index * size),
    );
  } else {
    await expect(region).toContainText("该页暂无事实记录");
  }
}

async function checkPagination(page) {
  const filters = { day: "1970-01-03", time_zone: "UTC" };
  await page.getByLabel("业务日", { exact: true }).fill(filters.day);
  const button = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  const ids = Array.from({ length: 125 }, (_, i) => "page-" + (224 - i));
  const query = await statisticsScope(page, () => button("查询统计"), filters, {
    count: 125,
    known: 124,
    failed: 1,
    ids,
  });
  const size = page.getByLabel("事实每页条数");
  let counts = 0;
  const observe = (req) => {
    if (req.url().endsWith("/counts/requests")) counts++;
  };
  page.on("request", observe);
  try {
    for (const [number, batch] of [
      [2, 20],
      [1, 50],
      [2, 50],
      [3, 50],
      [1, 100],
    ]) {
      const [details] = await Promise.all([
        page.waitForResponse((r) =>
          r.url().endsWith("/counts/requests/details"),
        ),
        number === 1 ? size.selectOption(String(batch)) : button("下一页事实"),
      ]);
      await compareFacts(page, details, query, number, batch, ids);
      await expect(
        page.getByLabel("当前范围统计").getByRole("definition").first(),
      ).toHaveText("125");
    }
    assert.equal(counts, 0, "paging must not refetch the summary");
  } finally {
    page.off("request", observe);
  }
  const alpha = { ...filters, module_id: "1" };
  await statisticsScope(page, () => button("Alpha #1"), alpha, {
    count: 2,
    known: 1,
    failed: 1,
    ids: ["page-101", "page-100"],
  });
  await statisticsScope(
    page,
    () => button("Route 100 #100"),
    { ...alpha, endpoint_id: "100" },
    { count: 1, known: 0, failed: 0, ids: ["page-100"] },
  );

  await statisticsScope(page, () => button(project), filters, {
    count: 125,
    known: 124,
    failed: 1,
    ids,
  });
}

async function checkHierarchy(page) {
  const filters = { day: "1970-01-04", time_zone: "UTC" };
  const alpha = { ...filters, module_id: "1" };
  const endpoint = { ...alpha, endpoint_id: "101" };
  const go = (name, scope, ids, failed) =>
    statisticsScope(
      page,
      () => page.getByRole("button", { name, exact: true }).click(),
      scope,
      { count: ids.length, known: ids.length, failed, ids },
    );
  await page.getByLabel("业务日", { exact: true }).fill(filters.day);
  await go("查询统计", filters, ["r4", "r3", "r2", "r1"], 2);
  await go("Alpha #1", alpha, ["r4", "r1"], 2);
  await go("Route 101 #101", endpoint, ["r1"], 1);
  await page.getByLabel("接口最小耗时（微秒）").fill("81");
  await go("应用接口筛选", { ...endpoint, min_duration_us: 81 }, [], 0);
  await go("Alpha #1", alpha, ["r4", "r1"], 2);
  await go(project, filters, ["r4", "r3", "r2", "r1"], 2);
  await checkSliceReturn(page, go, project, filters);
  await go("Beta #2", { ...filters, module_id: "2" }, ["r3", "r2"], 0);
  await checkDirectoryPage(page);
  await go(
    "Route 102 #102",
    { ...filters, module_id: "2", endpoint_id: "102" },
    ["r3", "r2"],
    0,
  );
}

async function checkDirectoryPage(page) {
  const next = page.getByRole("button", { name: "下一页", exact: true });
  await expect(
    page.getByRole("button", { name: "Route 102 #102" }),
  ).toBeVisible();
  const reads = [];
  const observe = (r) => {
    if (r.url().includes("/counts/requests")) reads.push(r.url());
  };
  page.on("request", observe);
  try {
    await next.click();
    await expect(
      page.getByRole("button", { name: "Route 122 #122" }),
    ).toBeVisible();
    await expect(
      page.getByLabel("当前范围统计").getByRole("definition").first(),
    ).toHaveText("2");
    await page.getByRole("button", { name: "上一页", exact: true }).click();
    await expect(
      page.getByRole("button", { name: "Route 102 #102" }),
    ).toBeVisible();
    assert.deepEqual(reads, []);
  } finally {
    page.off("request", observe);
  }
}

function rejectInvalidScope() {
  const filters = {
    day: "1970-01-04",
    time_zone: "UTC",
    module_id: "1",
    endpoint_id: "102",
  };
  for (const [mode, id, params, status] of [
    ["count", def, filters, 404],
    ["published-count", env.WATER_SMOKE_STATS_PUBLICATION, filters, 404],
    ["details", def, { ...filters, page: 1, page_size: 20 }, 404],
    [
      "details",
      def,
      { ...filters, module_id: "2", page: 1, page_size: 201 },
      400,
    ],
  ]) {
    const result = invokeCLI(
      ["query", "--mode", mode, project, id, "requests"],
      params,
    );
    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.ok(result.stderr.startsWith("HTTP " + status + " "), result.stderr);
  }
}

const vite = await createServer({
  server: { middlewareMode: true, hmr: false },
});
let mounted;
try {
  mounted = await mountConsole(vite, env);
  const url = mounted.origin + "/console/#/water/";
  const browser = await chromium.launch({
    channel: "msedge",
    headless: true,
    args: ["--ignore-certificate-errors-spki-list=" + mounted.pin],
  });
  try {
    const page = await browser.newPage();
    await mounted.authenticate(page);
    page.setDefaultTimeout(12000);
    await page.route("**/infra/api/project-registrations", (route) =>
      route.fulfill({
        json: { projects: [{ project_id: project, name: "样本" }] },
      }),
    );
    await checkPeriodAnalysis(page,url,{project,expect,cli,http});
    await checkMembers(page, url, expect, cli, http);
    await checkSnapshots(page, url, expect, cli, http);
    await evolution(page, url);
    const checkCalls = observeAnalysis(page, url);
    await statistics(page, url);
    await checkPagination(page);
    await checkHierarchy(page);
    const context = { project, def, countsPath, expect, cli, http };
    const trend = (tab, filters) => compareAssignmentTrend(tab, filters, context);
    await checkAssignments(page, expect, statisticsScope, project, trend);
    checkCalls();
    rejectInvalidScope();
    await checkTemplate(page, url, project, expect, cli, http);
    mounted.verify();
  } finally {
    await browser.close();
  }
} finally {
  mounted?.close();
  await vite.close();
}
