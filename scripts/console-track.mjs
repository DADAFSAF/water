import assert from "node:assert/strict";

// Exercise a real PG source where step 20 and step 21 span two display pages.
export async function checkTrackPages(page, expect) {
  const fill = (name, value) => page.getByLabel(name, { exact: true }).fill(value);
  await fill("对象键（JSON 数组）", '["paged"]');
  await fill("开始（微秒）", "0");
  await fill("结束（微秒）", "100");
  const calls = [];
  const record = (r) => {
    if (r.url().endsWith("/water/v1/tasks/evolution")) calls.push(r.postDataJSON());
  };
  const refresh = async (cut) => {
    await fill("可知截止（可选）", String(cut));
    await page.getByRole("button", { name: "刷新轨迹" }).click();
  };
  const changes = page.getByRole("list", { name: "变化记录" }).getByRole("listitem");
  const last = page.getByText("20 至 21 · 1 微秒", { exact: true });
  page.on("request", record);
  try {
    await refresh(100);
    await expect(changes).toHaveCount(20);
    await expect(changes.last()).toContainText("step-20 / 1");
    await expect(last).toBeVisible();
    await page.getByRole("button", { name: "下一页变化" }).click();
    await expect(changes).toHaveCount(1);
    await expect(changes.first()).toContainText("step-21 / 1");
    await expect(last).toBeVisible();
    await page.getByLabel("轨迹每页条数").selectOption("50");
    await expect(changes).toHaveCount(21);
    await expect(last).toBeVisible();
    assert.equal(calls.length, 1);
    await refresh(101);
    await expect(page.getByText("覆盖证据 gap")).toBeVisible();
    await expect(page.getByText("完整耗时未知。")).toBeVisible();
    await expect(last).toHaveCount(0);
    await refresh(102);
    await expect(page.getByRole("alert")).toContainText("invalid_track_coverage");
    await expect(changes).toHaveCount(0);
    assert.deepEqual(calls.map((c) => c.as_of_us), [100, 101, 102]);
  } finally {
    page.off("request", record);
  }
}
