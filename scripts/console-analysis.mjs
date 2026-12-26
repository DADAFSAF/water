import assert from "node:assert/strict";

// Same immutable publication, source fixture and clocks on all three paths.
export async function checkPeriodAnalysis(page, url, { project, expect, cli, http }) {
  const publication = process.env.WATER_SMOKE_PERIOD_PUBLICATION;
  assert.ok(publication);
  const path = "/v1/projects/" + project + "/publications/" + publication + "/analysis/population";
  const params = new URLSearchParams({ project, publication, dataset: "population" });
  await page.goto(url + "analysis?" + params);
  await expect(page.getByLabel("Infra 项目")).toHaveValue(project);
  for (const [name, value] of [
    ["对象编号", "G"], ["开始（含）", "0"], ["结束（不含）", "10"],
    ["现场时点", "9"], ["可知截止", "20"],
  ]) await page.getByLabel(name, { exact: true }).fill(value);

  const panel = page.getByRole("region", { name: "发布分析结果" });
  const input = { object_id: "G", start_us: 0, end_us: 10, at_us: 9, as_of_us: 20 };
  const argument = ["query", "--mode", "analysis", project, publication, "population"];
  let requests = 0;
  const capture = (req) => {
    if (req.url().endsWith("/water" + path)) requests++;
  };
  page.on("request", capture);
  try {
    for (const strict of [false, true, false]) {
      const query = strict ? { ...input, require_complete: true } : input;
      const expected = await http(path, query);
      assert.deepEqual(cli(argument, query), expected);
      await page.getByLabel("要求完整覆盖").setChecked(strict);
      await expect(panel).toHaveCount(0);
      const [response] = await Promise.all([
        page.waitForResponse(r => r.url().endsWith("/water" + path)),
        page.getByRole("button", { name: "运行分析" }).click(),
      ]);
      assert.equal(response.status(), 200);
      assert.deepEqual(response.request().postDataJSON(), query);
      assert.deepEqual(await response.json(), expected);
      await expect(panel).toContainText("分析步骤 · 覆盖不完整");
      if (strict) {
        await expect(panel).toContainText("change · 两期比较 · 已跳过");
        await expect(panel).toContainText("前置步骤不可用");
        await expect(panel).not.toContainText("差额 2");
        await expect(panel.locator("table")).toHaveCount(0);
        continue;
      }
      await expect(panel).toContainText("实际窗口 2 [5, 8)");
      await expect(panel).toContainText("上期 500 · 本期 7 · 换算后 5 · 差额 2 · 涨跌幅 40%");
      await expect(panel).toContainText("换算规则 v3");
      await expect(panel).toContainText("比例 1/100");
      await expect(panel.locator("table")).toContainText("west");
      const previous = panel.locator("details").filter({has:page.locator("summary").filter({hasText:/^a · 求和/})});
      await previous.locator("summary").first().click();
      await previous.getByText(/本步证据/).click();
      const records = JSON.parse(await previous.locator("details pre").innerText());
      assert.deepEqual(records.map(r => r.record_id), ["1"]);
      assert.equal(expected.report.records.length, 4);
    }
    assert.equal(requests, 3);
  } finally {
    page.off("request", capture);
  }
}
