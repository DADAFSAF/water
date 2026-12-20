// Use the same four UTC facts as the default hierarchy test.
export async function checkAssignments(
  page,
  expect,
  scope,
  project,
  compareTrend,
) {
  const click = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  const returnToProject = async () => {
    await click(project);
    await expect(
      page.getByRole("region", { name: "统计事实明细" }).locator("tbody tr"),
    ).toHaveCount(4);
  };
  await returnToProject();
  const mode = page.getByLabel("归属口径");
  await mode.selectOption("fixed");
  await click("查询统计");
  await expect(page.getByRole("alert")).toContainText("整数微秒");
  const at = 295380000000;
  await page.getByLabel("结构时点（微秒）").fill(String(at));
  const filters = { day: "1970-01-04", time_zone: "UTC", structure_at_us: at };
  const projectIDs = ["r4", "r3", "r2", "r1"];
  const transfer = 295500000000;
  const row = page
    .getByRole("region", { name: "统计事实明细" })
    .getByRole("row")
    .filter({ hasText: "r1" });
  const run = async (cut, missing, conflicts) => {
    await page.getByLabel("可知截止（微秒）").fill(String(cut));
    await scope(
      page,
      () => click("查询统计"),
      { ...filters, as_of_us: cut },
      {
        ids: projectIDs,
        count: 4,
        known: 4,
        failed: 2,
        assignment: { structure_at_us: at, missing, conflicts },
      },
    );
    await expect(page.locator(".stats-page")).toContainText(
      "未归属 " + missing + " 条，冲突 " + conflicts + " 条",
    );
  };
  await run(295440000000, 1, 0);
  await expect(row).toContainText("未归属");
  await run(transfer, 0, 0);
  await expect(row).toContainText("原 1 / 101 → 2 / 102 · handoff");
  const drill = (name, selection, ids) =>
    scope(
      page,
      () => click(name),
      { ...filters, as_of_us: transfer, ...selection },
      {
        ids,
        count: ids.length,
        known: ids.length,
        failed: 1,
        assignment: { structure_at_us: at, missing: 0, conflicts: 0 },
      },
    );
  await drill("Alpha #1", { module_id: "1" }, ["r4"]);
  await returnToProject();
  await drill("Beta #2", { module_id: "2" }, ["r3", "r2", "r1"]);
  await drill("Route 102 #102", { module_id: "2", endpoint_id: "102" }, [
    "r3",
    "r2",
    "r1",
  ]);
  await expect(row).toContainText("handoff");
  await returnToProject();
  await run(295440000000, 1, 0);
  await expect(row).toContainText("未归属");
  await run(295680000000, 0, 1);
  await expect(row).toContainText("归属冲突");
  await click("Beta #2");
  await expect(page.getByRole("alert")).toContainText("归属存在冲突");
  await expect(page.getByLabel("当前范围统计")).toHaveCount(0);
  await mode.selectOption("recorded");
  await scope(
    page,
    () => click("查询统计"),
    { day: filters.day, time_zone: "UTC", module_id: "2" },
    { count: 2, known: 2, failed: 0, ids: ["r3", "r2"] },
  );
  await returnToProject();
  await checkEventAssignments(page, expect, scope, project, compareTrend);
}

async function checkEventAssignments(
  page,
  expect,
  scope,
  project,
  compareTrend,
) {
  const click = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  const day = "1970-01-05";
  await page.getByLabel("业务日", { exact: true }).fill(day);
  await page.getByLabel("归属口径").selectOption("event");
  await expect(page.getByLabel("结构时点（微秒）")).toHaveCount(0);
  const filters = { day, time_zone: "UTC", assignment_at_event: true };
  const ids = ["after", "at-b", "at-a", "before"];
  const latest = 381900000000;
  const run = async (cut, missing) => {
    await page.getByLabel("可知截止（微秒）").fill(String(cut));
    await scope(
      page,
      () => click("查询统计"),
      { ...filters, as_of_us: cut },
      {
        count: 4,
        known: 4,
        failed: 3,
        ids,
        assignment: { assignment_at_event: true, missing, conflicts: 0 },
      },
    );
    await expect(page.locator(".stats-page")).toContainText(
      "按每条事实发生时的关系重分组",
    );
  };
  const facts = page.getByRole("region", { name: "统计事实明细" });
  const before = facts.getByRole("row").filter({ hasText: "before-move" });
  const moved = facts.getByRole("row").filter({ hasText: "after-move" });
  await run(latest - 1, 3);
  await expect(before).toHaveCount(1);
  await expect(moved).toHaveCount(0);
  await run(latest, 0);
  await expect(before).toHaveCount(1);
  await expect(moved).toHaveCount(3);
  const assignment = { assignment_at_event: true, missing: 0, conflicts: 0 };
  await scope(
    page,
    () => click("Alpha #1"),
    { ...filters, as_of_us: latest, module_id: "1" },
    { count: 3, known: 3, failed: 2, ids: ids.slice(0, 3), assignment },
  );
  await compareTrend(page, { ...filters, as_of_us: latest, module_id: "1" });
  await scope(
    page,
    () => click("Route 100 #100"),
    { ...filters, as_of_us: latest, module_id: "1", endpoint_id: "100" },
    { count: 3, known: 3, failed: 2, ids: ids.slice(0, 3), assignment },
  );
  await scope(
    page,
    () => click(project),
    { ...filters, as_of_us: latest },
    { count: 4, known: 4, failed: 3, ids, assignment },
  );
  await run(latest - 1, 3);
  await expect(moved).toHaveCount(0);
}
