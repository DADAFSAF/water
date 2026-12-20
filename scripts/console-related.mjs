import assert from "node:assert/strict";

// Check data requests only. Vite loads menu scripts for unrelated domains.
export function observeAnalysis(page, url) {
  const origin = new URL(url).origin;
  const services = ["/water/v1/", "/infra/api/", "/console/experiment-v3/"];
  const seen = new Set();
  const unexpected = [];
  function observe(req) {
    if (!["fetch", "xhr", "eventsource"].includes(req.resourceType())) return;
    const target = new URL(req.url());
    const service = services.find((prefix) => target.pathname.startsWith(prefix));
    if (target.origin !== origin || !service) unexpected.push(target.pathname);
    else seen.add(service);
  }
  page.context().on("request", observe);
  return () => {
    page.context().off("request", observe);
    assert.deepEqual(unexpected, [], "analysis called an unexpected service");
    assert.deepEqual(seen, new Set(services), "missing analysis service request");
  };
}

export async function compareAssignmentTrend(page, filters, context) {
  const { project, def, countsPath, expect, cli, http } = context;
  const path = countsPath + "/trend";
  const panel = page.getByRole("region", { name: "业务日趋势" });
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith("/water" + path)),
    panel.getByRole("button", { name: "对比前一业务日" }).click(),
  ]);
  assert.equal(response.status(), 200);
  assert.deepEqual(response.request().postDataJSON(), filters);
  const result = await response.json();
  assert.equal(result.previous.end_us, 295440000000);
  assert.equal(result.current.end_us, 381840000000);
  assert.equal(result.previous.count, 2);
  assert.equal(result.current.count, 3);
  assert.equal(result.change_percent, "50.00");
  assert.deepEqual(result, cli(["analyze", project, def, "requests"], filters));
  assert.deepEqual(result, await http(path, filters));
  await expect(panel).toContainText("涨跌幅 50.00%");
  await expect(panel).toContainText("两期可知截止 " + filters.as_of_us);
  const chart = panel.getByRole("region", { name: "半小时请求数" });
  for (const point of [result.current, result.previous]) {
    assert.equal(point.half_hour_counts.length, 21);
    assert.equal(point.half_hour_counts.reduce((a, b) => a + b, 0), point.count);
  }
  await chart.getByLabel("查看时段").selectOption("20");
  await expect(chart.locator("output")).toHaveText(
    `所选日 ${result.current.half_hour_counts[20]} 次 · 上期 ${result.previous.half_hour_counts[20]} 次`,
  );
  await relatedEvidence(page, panel, result, context);
  await currentEvidence(page, context);
}

async function currentEvidence(page, { project, def, expect, cli, http }) {
  const path =
    "/v1/projects/" + project + "/definitions/" + def + "/observations/logs";
  await page.getByText("按定义查观测", { exact: true }).click();
  await page.getByLabel("观测数据集").fill("logs");
  await page.getByLabel("观测对象编号").fill("host-8");
  const panel = page.getByRole("region", { name: "来源原始观测" });
  const body = {
    day: "1970-01-05",
    time_zone: "UTC",
    object_id: "host-8",
    page_size: 20,
    cursor: "",
  };
  for (const cutoff of [undefined, 432000000000]) {
    if (cutoff) await page.getByLabel("观测可知截止").fill(String(cutoff));
    const [response] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith("/water" + path)),
      page.getByRole("button", { name: "查询观测" }).click(),
    ]);
    assert.deepEqual(
      response.request().postDataJSON(),
      cutoff ? { ...body, as_of_us: cutoff } : body,
    );
    assert.equal(response.status(), 200);
    const { queried_at_us, ...result } = await response.json();
    assert.equal(result.as_of_us, cutoff ?? queried_at_us);
    assert.equal(result.page.items.length, cutoff ? 0 : 1);
    await expect(panel).toContainText(cutoff ? "本页 0 条" : "late-sample");
    await expect(panel).toContainText("绑定 " + result.binding_id);
    const replay = { ...body, as_of_us: result.as_of_us };
    for (const actual of [
      cli(
        ["query", "--mode", "current-observations", project, def, "logs"],
        replay,
      ),
      await http(path, replay),
    ]) {
      delete actual.queried_at_us;
      assert.deepEqual(actual, result);
    }
  }
}

async function relatedEvidence(
  page,
  panel,
  trend,
  { project, expect, cli, http },
) {
  const publication = trend.publication_id;
  const path =
    "/v1/projects/" +
    project +
    "/publications/" +
    publication +
    "/observations/logs";
  const route = "**/infra/api/deployments?*";
  const runs = "**/experiment-v3/runs?*";
  await page.route(route, (r) =>
    r.fulfill({
      json: {
        items: [
          {
            id: "release-demo",
            finished_at: "1970-01-05 10:03:59.999999+00:00",
            status: "succeeded",
            plan: { request: { target_bindings: { [project]: ["target"] } } },
          },
        ],
        next_cursor: null,
      },
    }),
  );
  await page.route(runs, (r) =>
    r.fulfill({
      json: {
        items: [
          {
            run_id: "exp-demo",
            project_id: project,
            accepted_at: "1970-01-05T10:03:59Z",
            status: "done",
          },
        ],
        has_more: false,
      },
    }),
  );
  try {
    await panel.getByText("查看关联记录").click();
    await panel.getByLabel("日志数据集").fill("logs");
    await panel.getByLabel("日志对象 ID").fill("host-7");
    const [response] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith("/water" + path)),
      panel.getByRole("button", { name: "查询关联记录" }).click(),
    ]);
    const body = response.request().postDataJSON();
    assert.deepEqual(body, {
      object_id: "host-7",
      start_us: trend.current.start_us,
      end_us: trend.current.end_us,
      as_of_us: trend.as_of_us,
      page_size: 20,
      cursor: "",
    });
    assert.equal(response.status(), 200);
    const data = await response.json();
    assert.deepEqual(
      data,
      cli(
        ["query", "--mode", "observations", project, publication, "logs"],
        body,
      ),
    );
    assert.deepEqual(data, await http(path, body));
    await expect(panel).toContainText("log-7 · 修订 2");
    await expect(panel).toContainText("已撤回");
    await expect(panel).toContainText("partial_source");
    await expect(panel).toContainText("release-demo");
    await expect(panel).toContainText("exp-demo");
    await verifyLogDirectory(page, panel, project, path, data, expect);
  } finally {
    await page.unroute(route);
    await page.unroute(runs);
  }
}

async function verifyLogDirectory(
  page,
  panel,
  project,
  path,
  original,
  expect,
) {
  const endpoint = "/water/v1/projects/" + project + "/modules/1/endpoints/101";
  const links = panel.getByRole("link", { name: "#101", exact: true });
  const old = panel.getByText("Route 101", { exact: true });
  const check = async () => {
    await expect(links).toHaveCount(3);
    await expect(old).toHaveCount(2);
    await expect(
      panel.locator("li").filter({ hasText: "log-8" }),
    ).not.toContainText("Route 101");
  };
  await check();
  const rows = original.page.items;
  assert.deepEqual(
    rows.map((row) => row.record_id),
    ["log-7", "log-7", "log-8"],
  );
  assert.deepEqual(rows[0], rows[1]);
  assert.equal(Object.hasOwn(rows[2], "endpoint_name"), false);
  // This server and database belong to TestConsoleParitySmoke.
  const rename = async (name) => {
    const status = await page.evaluate(
      async ({ endpoint, name }) => {
        const result = await fetch(endpoint, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ name }),
        });
        return result.status;
      },
      { endpoint, name },
    );
    assert.equal(status, 204);
  };
  await rename("Current 101");
  try {
    const [response] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith("/water" + path)),
      panel.getByRole("button", { name: "单独查询日志" }).click(),
    ]);
    assert.deepEqual(await response.json(), original);
    await check();
    const [detail] = await Promise.all([
      page.waitForEvent("popup"),
      links.last().click(),
    ]);
    try {
      await expect(
        detail.getByRole("heading", { name: "Current 101" }),
      ).toBeVisible();
      await expect(panel).not.toContainText("Current 101");
      await check();
    } finally {
      await detail.close();
    }
  } finally {
    await rename("Route 101");
  }
}
