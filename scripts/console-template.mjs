import assert from "node:assert/strict";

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
  const { definition_id } = await click(
    page,
    "保存草稿",
    "/definitions/template-check/draft",
  );
  const { publication_id } = await click(
    page,
    "发布当前修订",
    "/definitions/" + definition_id + "/publications",
  );
  await page.reload();
  await open();
  await page.getByRole("button", { name: "编辑 rows" }).click();
  await expect(page.getByLabel("生成基线")).toHaveValue(generated_sql);
  await expect(page.getByLabel("SQL 编辑稿")).toHaveValue(edited);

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
}
