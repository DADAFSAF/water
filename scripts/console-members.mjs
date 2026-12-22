import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const fixture = JSON.parse(
  readFileSync(
    new URL("../testdata/lifecycle/member-sum.json", import.meta.url),
    "utf8",
  ),
);
const path = "/v1/queries/member-sum";

export async function checkMembers(page, url, expect, cli, http) {
  await page.goto(url + "snapshots");
  await page.getByText("属性历史试算", { exact: true }).click();
  await page.getByRole("button", { name: "载入冲突示例" }).click();
  const source = page.getByLabel("属性记录（JSON）");
  const example = JSON.parse(await source.inputValue());
  const state = page.getByRole("region", { name: "属性历史结果" });
  for (const cutoff of [30,35]) {
    example.as_of_us = cutoff;
    await source.fill(JSON.stringify(example));
    const endpoint = "/v1/queries/property-history";
    const response = page.waitForResponse(r => r.url().endsWith("/water"+endpoint));
    await page.getByRole("button", { name: "复核属性" }).click();
    const got = await (await response).json();
    assert.deepEqual(got,cli(["query","--mode","property-history"],example));
    assert.deepEqual(got,await http(endpoint,example));
    assert.equal(got.conflict,cutoff===30);
    await expect(state).toContainText(cutoff===30?"当前值未知":"当前值 waiting");
    await expect(state).toContainText(cutoff===30?"a1":"a2");
  }
  await page.getByText("成员汇总试算", { exact: true }).click();
  await page.getByRole("button", { name: "载入示例" }).click();
  const field = page.getByLabel("成员样本（JSON）");
  const anchor = page.getByLabel("成员选择时点（微秒，可选）");
  const panel = page.getByRole("region", { name: "成员汇总结果" });
  assert.deepEqual(JSON.parse(await field.inputValue()), fixture);

  async function check(input, text, ids) {
    const response = page.waitForResponse((r) =>
      r.url().endsWith("/water" + path),
    );
    await page.getByRole("button", { name: "试算汇总" }).click();
    const web = await response;
    assert.deepEqual(web.request().postDataJSON(), input);
    assert.equal(web.status(), 200);
    const got = await web.json();
    assert.deepEqual(got, cli(["query", "--mode", "member-sum"], input));
    assert.deepEqual(got, await http(path, input));
    assert.deepEqual(
      got.links.map((l) => l.member_id),
      ids,
    );
    assert.equal(got.total, text);
    await expect(panel).toContainText(
      text === null ? "无可交付总值" : "合计 " + text + " 件",
    );
    await expect(panel).toContainText("取值时点 20");
    for (const link of got.links)
      await expect(panel).toContainText(link.evidence_ref);
    for (const sample of got.samples)
      await expect(panel).toContainText(sample.evidence_ref);
    return got;
  }

  await check(fixture, "8", ["A", "B"]);
  await anchor.fill("20");
  await expect(panel).toHaveCount(0);
  await check({ ...fixture, membership_at_us: 20 }, "12", ["A", "C"]);
  const missing = {
    ...fixture,
    samples: fixture.samples.filter((v) => v.member_id !== "B"),
  };
  await field.fill(JSON.stringify(missing));
  await anchor.fill("");
  const partial = await check(missing, null, ["A", "B"]);
  assert.deepEqual(partial.gaps, { missing_sample: 1 });
  await expect(panel).toContainText("缺少可见取值");
  await anchor.fill("20");
  await check({ ...missing, membership_at_us: 20 }, "12", ["A", "C"]);
  const unknown = { ...fixture, relations_complete: false };
  await anchor.fill("");
  await field.fill(JSON.stringify(unknown));
  const result = await check(unknown, null, ["A", "B"]);
  assert.equal(result.expected, null);
  await expect(panel).toContainText("关系覆盖未知");
  const unknownMissing = { ...missing, relations_complete: false };
  await field.fill(JSON.stringify(unknownMissing));
  const incomplete = await check(unknownMissing, null, ["A", "B"]);
  assert.equal(incomplete.expected, null);
  assert.deepEqual(incomplete.gaps, { missing_sample: 1 });
  await expect(panel).toContainText("关系覆盖未知");
  await expect(panel).toContainText("缺少取值 1 项");
  const duplicate = {
    ...fixture,
    samples: [...fixture.samples, fixture.samples[0]],
  };
  await field.fill(JSON.stringify(duplicate));
  await page.getByRole("button", { name: "试算汇总" }).click();
  await expect(page.getByRole("alert")).toContainText(
    "同一成员只能有一条可见取值",
  );
  await expect(panel).toHaveCount(0);
  await page.getByText("成员汇总试算", { exact: true }).click();
  await checkPublished(page, expect, cli, http, url);
}

async function publishFromConsole(page, expect, url, project) {
  await page.goto(url + "configuration");
  await expect(
    page.getByRole("heading", { name: "语义配置", exact: true }),
  ).toBeVisible();
  await page
    .getByRole("combobox", { name: "Infra 项目" })
    .selectOption(project);
  await page.getByLabel("定义编码").fill("groups");
  await page.getByRole("button", { name: "读取草稿" }).click();
  await expect(page.getByText("此编码暂无草稿，可以新建。")).toBeVisible();
  await page
    .getByLabel("语义声明（YAML）")
    .fill(
      "namespace: demo\nsubject: group\nidentity: [id]\naxis: membership\nstart: open\ntarget: closed",
    );
  const binding = {
    dataset: "population",
    service: "groups",
    contract: "groups-v1",
    path: "/members",
    member_sum: { measure: "quantity", unit: "件" },
  };
  const field = page.getByLabel("HTTP 来源绑定（JSON）");
  const save = page.getByRole("button", { name: "保存草稿" });
  await field.fill(JSON.stringify([binding]));
  await save.click();
  const published = page.waitForResponse(
    (r) => r.url().endsWith("/publications") && r.request().method() === "POST",
  );
  await page.getByRole("button", { name: "发布当前修订" }).click();
  const response = await published;
  assert.equal(response.status(), 201);
  const { publication_id: pub } = await response.json();
  await expect(page.getByText(pub, { exact: true })).toBeVisible();
  await field.fill(
    JSON.stringify([
      { ...binding, member_sum: { measure: "quantity", unit: "kg" } },
    ]),
  );
  await save.click();
  await expect(page.getByText("草稿已保存，生效版本未切换。")).toBeVisible();
  await page.getByRole("button", { name: "查看发布差异与历史" }).click();
  const row = page
    .getByRole("row")
    .filter({ hasText: "population · 成员求和" });
  await expect(row).toContainText("quantity · 件");
  await expect(row).toContainText("已变化 · quantity · kg");
  await page.goto(url + "snapshots");
  await expect(
    page.getByRole("heading", { name: "对象快照", exact: true }),
  ).toBeVisible();
  return pub;
}

async function checkPublished(page, expect, cli, http, url) {
  const project = process.env.WATER_LOCAL_PROJECT;
  const pub = await publishFromConsole(page, expect, url, project);
  const endpoint =
    "/v1/projects/" +
    project +
    "/publications/" +
    pub +
    "/member-sums/population";
  await page
    .getByRole("combobox", { name: "Infra 项目" })
    .selectOption(project);
  await page.getByLabel("发布 ID", { exact: true }).fill(pub);
  await page.getByLabel("快照数据集").fill("population");
  await page.getByLabel("对象编号").fill("G");
  await page.getByText("按已发布来源汇总成员", { exact: true }).click();
  await page.getByLabel("取值时点（微秒）", { exact: true }).fill("20");
  await page.getByLabel("成员可知截止（微秒）").fill("30");
  const panel = page.getByRole("region", {
    name: "来源成员汇总结果",
    exact: true,
  });
  const button = page.getByRole("button", { name: "查询成员汇总" });
  for (const [at, total] of [
    [10, "8"],
    [20, "12"],
    [11, null],
    [12, null],
    [10, "8"],
  ]) {
    const input = {
      group_id: "G",
      membership_at_us: at,
      sample_at_us: 20,
      as_of_us: 30,
    };
    await page.getByLabel("成员时点（微秒）", { exact: true }).fill(String(at));
    await expect(panel).toHaveCount(0);
    const response = page.waitForResponse((r) =>
      r.url().endsWith("/water" + endpoint),
    );
    await button.click();
    const web = await response;
    assert.deepEqual(web.request().postDataJSON(), input);
    assert.equal(web.status(), 200);
    const got = await web.json();
    assert.deepEqual(
      got,
      cli(
        ["query", "--mode", "published-member-sum", project, pub, "population"],
        input,
      ),
    );
    assert.deepEqual(got, await http(endpoint, input));
    assert.equal(got.origin, "published");
    assert.equal(got.total, total);
    assert.equal(got.publication_id, pub);
    assert.equal(got.contract, "groups-v1");
    await expect(panel).toContainText(got.binding_digest);
    await expect(panel).toContainText(
      total === null ? "无可交付总值" : "合计 " + total + " 件",
    );
    if (at === 11) await expect(panel).toContainText("缺少可见取值");
    if (at === 12) await expect(panel).toContainText("关系覆盖未知");
  }
  await page.getByLabel("对象编号").fill("G2");
  await expect(panel).toHaveCount(0);
  await page.getByLabel("对象编号").fill("G");
  await page.getByLabel("成员时点（微秒）", { exact: true }).fill("13");
  await button.click();
  await expect(page.getByRole("alert")).toContainText("成员来源读取失败");
  await expect(panel).toHaveCount(0);
}
