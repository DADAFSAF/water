import assert from "node:assert/strict";

function percent(numerator, denominator) {
  return Number(((numerator * 100) / denominator).toFixed(2)) + "%";
}

export async function checkStatistics({ page, expect, result, expected }) {
  const { count, known, failed } = expected;
  const stats = result.statistics;
  assert.equal(result.count, count);
  assert.equal(stats.known, known);
  assert.equal(stats.failed, failed);
  assert.equal(stats.unknown, count - known);
  if (known) assert.equal(Number(stats.failure_rate), failed / known);
  else assert.equal(stats.failure_rate, undefined);
  if (count) assert.equal(Number(stats.result_coverage), known / count);
  else assert.equal(stats.result_coverage, undefined);

  const fields = page.getByLabel("当前范围统计").getByRole("definition");
  const values = [
    String(count),
    String(known),
    String(failed),
    known ? percent(failed, known) : "无法计算（无已知结果）",
    String(count - known),
    count ? percent(known, count) : "无法计算（无请求）",
  ];
  for (const [index, value] of values.entries()) {
    await expect(fields.nth(index)).toHaveText(value);
  }
}

// Revisit the path after leaving a minimum of 81 on endpoint 101 (r1 takes 80).
export async function checkSliceReturn(page, go, project, filters) {
  const failed = { ...filters, outcome: "failed" };
  const alpha = { ...failed, module_id: "1" };
  const endpoint = { ...alpha, endpoint_id: "101" };
  const outcome = page.getByLabel("结果状态");
  await outcome.selectOption("failed");
  await go("查询统计", failed, ["r4", "r1"], 2);
  await go("Alpha #1", alpha, ["r4", "r1"], 2);
  await go("Route 101 #101", { ...endpoint, min_duration_us: 81 }, [], 0);
  await go("清除接口筛选", endpoint, ["r1"], 1);
  await go(project, failed, ["r4", "r1"], 2);
  await go("Alpha #1", alpha, ["r4", "r1"], 2);
  await go("Route 101 #101", endpoint, ["r1"], 1);
  await go(project, failed, ["r4", "r1"], 2);
  await outcome.selectOption("");
  await go("查询统计", filters, ["r4", "r3", "r2", "r1"], 2);
}

export function checkStrictCoverage({ cli, project, def, query, result }) {
  const strict = { ...query, require_complete: true };
  const { statistics, publication_id, coverage } = result;
  const expected = { ...statistics };
  if (!coverage.complete || statistics.unknown > 0) delete expected.failure_rate;
  for (const [mode, id] of [["count", def], ["published-count", publication_id]]) {
    const data = cli(["query", "--mode", mode, project, id, "requests"], strict);
    assert.deepEqual(data.statistics, expected);
    assert.equal(data.count, result.count);
  }
}
