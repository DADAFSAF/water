import assert from "node:assert/strict";

// Explicit clocks let all three clients read the same revision, even after replay.
export async function checkSnapshots(page, url, expect, cli, http) {
  const project = process.env.WATER_LOCAL_PROJECT;
  const pub = process.env.WATER_SMOKE_STATS_PUBLICATION;
  const path = `/v1/projects/${project}/publications/${pub}/snapshots/`;
  await page.goto(url + "snapshots");
  const fill = (name, value) => page.getByLabel(name, { exact: true }).fill(value);
  const click = (name) => page.getByRole("button", { name, exact: true }).click();
  await page.getByRole("combobox", { name: "Infra 项目" }).selectOption(project);
  await fill("发布 ID", pub);
  await fill("快照数据集", "checks");
  await fill("对象编号", "X");
  const extra = [];
  const observe = (r) => {
    if (r.url().includes("/observations/") || r.url().endsWith("/tasks/evolution")) extra.push(r.url());
  };
  page.on("request", observe);
  try {
    await click("打开对象详情");
    await expect(page.getByText("offline", { exact: true })).toBeVisible();
    await expect(page.getByText("36000000000", { exact: true })).toBeVisible();
    assert.deepEqual(extra, []);
    await fill("现场时点（微秒）", "36000000000");
    for (const [cutoff, state] of [[36300000000, "online"], [36900000000, "offline"]]) {
      await fill("回看可知截止（微秒，可选）", String(cutoff));
      const [response] = await Promise.all([
        page.waitForResponse((r) => r.url().endsWith(path + "checks")),
        click("回看历史"),
      ]);
      const request = { object_id: "X", at_us: 36000000000, as_of_us: cutoff };
      assert.deepEqual(response.request().postDataJSON(), request);
      const data = await response.json();
      assert.equal(data.observation.state, state);
      assert.deepEqual(await http(path + "checks", request), data);
      assert.deepEqual(cli(["query", "--mode", "snapshot", project, pub, "checks"], request), data);
      await expect(page.getByText(state, { exact: true })).toBeVisible();
    }
    assert.deepEqual(extra, []);
    await fill("明细开始（微秒）", "0");
    await fill("明细结束（微秒）", "40000000000");
    await click("使用此窗口");
    await click("查看来源原始观测");
    const table = page.getByRole("region", { name: "来源原始观测" });
    await expect(table.getByRole("row")).toHaveCount(3);
    for (const state of ["online", "offline"]) {
      await expect(table.getByText(state, { exact: true })).toBeVisible();
    }
    assert.equal(extra.length, 1);
    await fill("快照数据集", "current");
    await click("打开对象详情");
    await expect(page.getByText("未知", { exact: true })).toBeVisible();
    await expect(page.getByText("此来源仅提供当前状态，无法回看历史。")).toBeVisible();
    await expect(page.getByRole("button", { name: "回看历史" })).toHaveCount(0);
    await expect(table).toHaveCount(0);
    assert.equal(extra.length, 1);
  } finally {
    page.off("request", observe);
  }
}
