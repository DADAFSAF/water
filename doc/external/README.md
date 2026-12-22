# Water 对外接入指南

[调用方配置、在线文档与多语言生成](clients.md)

**OpenAPI 1.20.0** 支持同一 PG 数据集的多套查询模板和按对象计算耗时。

1. 保留可选的 `query_template` 作为默认模板。在 `query_templates` 中另存最多 16 个同绑定内名称唯一的模板。每项包含 `name`、`fields`、可选 `filters`、`generated_sql` 和 `sql`。名称用 1 至 128 个英文字母、数字、点、下划线或短横线，排除单独的 `.` 和 `..`。模板随绑定一起发布。
2. 在预览和已发布的 `sql-results` 请求体里加 `"template_name":"newest"` 选择命名模板。省略时只查默认模板。显式空字符串或 null 返回 400，找不到指定模板或缺少默认模板返回 422。普通查询允许确认后的手改 SQL，仍须通过模板校验。
3. 用 PG 提供耗时观测时，建立名为 `elapsed` 的模板。按顺序投影 `object_id, record_id, revision, occurred_at_us, available_at_us, retracted, coverage_complete`，过滤字段仅选 `object_id`。各字段映射到独立列，保留项目隔离映射，确认 SQL 必须等于生成稿。起点、终点分别指定数据集，可混用 HTTP 和 PG。两侧各自读取，不保证跨来源事务快照。
4. 耗时查询按项目和对象读取截止时刻已可知的历史，每侧最多 200 行，重复投递也占额度。先选记录修订，再处理撤回与发生时间窗口。超过上限、修订冲突或覆盖不足时不输出猜测值。PG 无行无法证明对象不存在。来源须如实声明覆盖情况，不能仅凭存在一条记录就填 true。
5. 发布结果中 PG 一侧包含 `adapter: "postgres"`。用结果中的发布 ID 和数据集读取 `GET /v1/projects/{project}/publications/{publication}/dataset-bindings/{dataset}`，核对 `binding_id` 和 `digest`。HTTP 仍读同路径下的 `bindings/{dataset}`。历史绑定可查不代表原始输入已留存。

**OpenAPI 1.19.0** 的业务日请求数趋势增加可选的 `previous.half_hour_counts` 和 `current.half_hour_counts`。两期按共同覆盖起点起算，每段 1,800,000,000 微秒，最后一段截到各自的 `end_us`，含开始不含结束。每期 1 至 48 个非负整数，合计为该期请求数。不可比时省略，旧服务未返回时不能用总量推算。上期为零仍能核对数量，涨跌幅不可算。

**OpenAPI 1.18.0** 在所有操作的成功与错误响应中声明 `X-Request-ID`。Water 为每次 HTTP 调用单独生成标识，重试同一业务请求也会变化。发布与回退的请求体字段 `request_id` 用于关联审计记录。服务端按草稿修订号和预期发布 ID 检查并发冲突，不按 `request_id` 重放成功响应。若响应丢失，先查询当前发布和历史记录，再决定是否重试。代理本身拒绝请求时可能没有 Water 响应头。

读取草稿遇到非法定义编码返回 400。查询耗时发布列表时，已配置的 Infra 确认项目不存在会返回 404。调用方需要结构化错误时发送 `Accept: application/json`。排查时可记录操作名、HTTP 状态、错误码和响应头里的追踪标识，不记录令牌或业务正文。

供服务端、工作台后端、MCP 和测试工具使用。先选择问题，再选择请求类型。

| 想知道什么 | HTTP | 请求 → 响应 |
|---|---|---|
| 服务能否读取发布目录 | GET /readyz | 无请求体，成功返回 200 空正文 |
| 在某一刻，哪些属性和关系记录已经可知 | POST /v1/queries | [ObservationRequest](../../testdata/lifecycle/facts-request.json) → [ObservationResponse](queries-response.json) |
| 一项属性在当时有哪些依据 | POST /v1/queries/property-history | [属性历史](#property-history) |
| 固定取值后，哪些成员计入合计 | POST /v1/queries/member-sum | [MemberSumRequest](../../testdata/lifecycle/member-sum.json) → [MemberSumResponse](member-sum-response.json) |
| 一个对象经历了几轮开始和结束 | POST /v1/timeline | [TimelineRequest](../../testdata/lifecycle/request.json) → [History](timeline-response.json) |

上表中的三个 POST 操作都由调用方提交观测，不会自动读取 Infra、实验平台或业务表。timeline 和演化任务使用 publication 时才从目录读取已发布定义。查询不会保存数据。响应样例由本地 HTTP 处理器使用表中请求生成。部署旧版本时请先确认已包含对应路由，readyz 不验证接口版本。

## 第一次调用

服务管理员按[服务启动说明](../../README.md)配置 Water。调用方只需要地址和令牌。在仓库根目录用 PowerShell 运行，事先通过受信任渠道注入 WATER_TOKEN。

```powershell
$base = 'http://127.0.0.1:8096'
$headers = @{Authorization="Bearer $env:WATER_TOKEN"}
Invoke-WebRequest "$base/readyz"
$result = Invoke-RestMethod "$base/v1/queries" -Method Post -Headers $headers -ContentType application/json -InFile testdata/lifecycle/facts-request.json
$result.facts | Select-Object source,name,evidence_ref
$history = Invoke-RestMethod "$base/v1/timeline" -Method Post -Headers $headers -ContentType application/json -InFile testdata/lifecycle/request.json
$history.Rounds
```

第一个样例在 10:00 UTC 返回来源 a 的 phase 属性和来源 b 的 member_of 关系。只把 as_of 改成 11:00 UTC，a 的撤回已可见，仅剩 b。第二个样例返回 10:00 到 10:30 UTC 的一轮轨迹。

## 模块与接口目录

通过 `WATER_INFRA_URL` 配置 Infra 服务的基地址，例如 `http://127.0.0.1:8080`。在 `WATER_CLIENTS` 中为调用方开启 `directory: true`，并将 `scope` 设为 Infra 的原项目 ID。目录写入需要 PostgreSQL 角色能读取及插入 `modules` 和 `endpoints`，以及更新两表的 `name`、`updated_at` 两列。

| 操作 | 路径 |
| --- | --- |
| GET 模块列表、POST 创建模块 | `/v1/projects/{project}/modules` |
| GET、PATCH 模块 | `/v1/projects/{project}/modules/{module}` |
| GET 接口列表、POST 创建接口 | `/v1/projects/{project}/modules/{module}/endpoints` |
| GET、PATCH 接口 | `/v1/projects/{project}/modules/{module}/endpoints/{endpoint}` |

列表按数字 ID 升序。默认每页 50 条，可传 `limit=1` 至 `100`。有后续记录时，响应在 `items` 之外返回字符串 `next_after_id`，下一次用 `after_id` 传回。最后一页省略游标，空页返回 `{"items":[]}`。列表保留生效区间，包含历史登记。接口列表要求模块确实属于当前项目，模块不存在或归属不匹配时返回 404。分页期间按实时目录读取，各页可以观察到不同时间的登记状态。

模块创建传 `name`、`active_from_us`，可选 `active_to_us`。接口创建另传 `method` 和 `path`，可选 `description`。时间使用 Unix 微秒，结束须晚于开始。接口的有效期须完全落在所属模块的有效期内，可与模块同时开始或结束。越界或在有结束时间的模块下登记无结束时间的接口时返回 400。允许在有效期内补录历史接口。创建成功返回 201 和十进制字符串 ID。路径中的模块、接口编号和分页游标 `after_id` 均须为无前导零的正十进制整数，不能含正号，最大值为 `9223372036854775807`。改名仅传 `name`，成功返回 204。

创建前，Water 调用配置地址上的 Infra 项目登记详情，核对返回的项目 ID。登记存在即可创建，部署启用状态不影响目录。Infra 详情返回 404 时，Water 返回 404，其他上游异常返回 503。GET 和 PATCH 直接检查 Water 中的归属。当前 Infra 请求只使用服务器配置的地址，目录客户端的凭据只用于 Water 鉴权。

### 来源草稿与发布

使用同一项目的目录凭据。下表的路径均以 `/v1/projects/{project}` 开头。写入前校验 Infra 项目仍已登记。数据库角色还需要原目录发布操作使用的草稿、版本、绑定、发布历史及审计权限。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /definitions/{code}/draft` | 按项目与定义编码返回声明、绑定、草稿修订和当前生效发布。已有发布时同时返回发布 ID 与对应的草稿修订号。未找到项目草稿返回 404。 |
| `POST /definitions/{code}/draft` | 传 `revision`、`yaml` 和 `http`。首次传 `revision: 0`，编辑时带上一次返回的修订号。YAML 的 `namespace` 须等于项目 ID。响应含 `definition_id` 和新 `revision`。 |
| `POST /definitions/{definition}/publications` | 传 `revision` 和 `request_id`。首次发布可省略 `expected_publication`，更新时必须传当前发布 ID。响应含 `publication_id`。 |
| `GET /publications/{publication}/bindings/{dataset}` | 读取发布的 HTTP 绑定及其 `binding_id` 和 `digest`。 |
| `GET /publications/{publication}/dataset-bindings/{dataset}` | 读取发布的 PostgreSQL 或 Elasticsearch 绑定及标识和摘要。旧发布仍可按 ID 查询。 |

草稿可提交 `http` 和 `datasets`，同一数据集只能登记一次。后者使用 `dataset`、`adapter`（`postgres` 或 `elasticsearch`）、`source_ref`、`resource_ref`、`version` 和 `fields`。来源与资源填写预登记引用。字段映射必须包含 `project_id`，可同时声明 `module_id` 和 `endpoint_id`。PG 支持统计与模板查询，ES 支持观测分页。项目映射见[项目隔离配置](#project-isolation)。

HTTP 绑定每条包含 `dataset`、`service`、`path`、`contract`。一个数据集对应一条绑定，保存时提交完整数组。服务填写已约定的服务引用，路径从站点根目录开始，不带主机或查询串。草稿和当前发布冲突返回 409，声明或绑定不合法返回 422。

此入口管理由项目绑定的草稿。已有无项目绑定的定义保留原调用方式。GET 读取已发布的配置。

### 按发布主动读取观测

`POST /v1/projects/{project}/publications/{publication}/observations/{dataset}` 需要 `queries: true`，项目必须等于凭据范围。请求体指定 `object_id`、`start_us`、`end_us` 和 `as_of_us`。窗口左闭右开，可见截止包含等于截止的记录。可传 `limit` 取 1 至 200 条，默认 50。需要续页时将 `page.next_cursor` 传为下一次请求的 `cursor`。可返回 `snapshot_ref`，指明该页所属的数据快照。

通过服务端配置 `WATER_HTTP_SOURCES` 启用主动取数。配置为 JSON 数组，每项包含项目范围、服务引用、契约和完整的只读地址。发布绑定必须与预登记的项目、服务、路径、契约全部匹配。例如：

```json
[{"scope":"mall-project","service":"mall","contract":"observations-v1","url":"http://127.0.0.1:8091/observations/payment"}]
```

HTTP 观测页的 `coverage.complete` 为真时，`missing_partitions` 必须省略或为空数组。若两者矛盾，直接读观测返回 502，时间差查询保留另一侧证据，耗时为空。只有配置 `authoritative: true` 的来源才可声明对象不存在。成功返回 `page` 和发布 ID、绑定 ID、绑定摘要、数据集、服务引用及契约版本。未找到项目内发布或绑定返回 404，当前绑定不支持 HTTP 观测时返回 422，已发布绑定没有对应的服务端登记返回 503，上游失败或契约无效返回 502，超过 50 秒查询预算返回 504。选版、读取绑定与业务取数共用这 50 秒。截止后不会从 HTTP 绑定继续查找 ES 绑定。保留旧地址登记才能重读旧发布的来源，来源数据是否仍可按原截止复现由来源契约决定。此接口读取单页规范观测。

### 查询耗时发布版本

`GET /v1/projects/{project}/elapsed-publications` 需要查询权限，返回项目内声明了耗时度量的发布。列表按发布时间和发布 ID 倒序，默认 30 条，可用 `limit` 请求 1 至 100 条。返回 `next_before` 时，将它原样作为下一页的 `before` 参数。游标不存在于当前项目时返回空页。记录包含定义编号、版本号、发布 ID 和生效区间，未结束的发布省略 `effective_to`。

工作台和 CLI 均可按定义查询或指定发布复查。见[按定义查询耗时与指定发布复查](clients.md#按定义查询耗时与指定发布复查)中的分页及查询样例。

### 普通查询与版本复查

日常请求通过 `/v1/projects/{project}/definitions/{definition}` 发起。读取明细使用 `POST .../observations/{dataset}`，读取 PG 计数使用 `POST .../counts/{dataset}`，读取耗时使用 `POST .../elapsed`。服务端每次固定一个已发布版本并返回 `publication_id`。只有草稿时返回 404。

当前定义下的观测、时间差和计数查询在微秒区间（`start_us` 与 `end_us`）和业务日（`day` 与 `time_zone`）中二选一。选用微秒区间时省略 `day` 和 `time_zone`，显式传空串或 `null` 返回 400。草稿时间差试算和指定发布的时间差查询必须明确提交微秒区间与 `as_of_us`，不接受业务日或时区。观测、时间差、PG 统计和 SQL 模板查询的微秒时间字段接受整数（含 `0`），显式 `null` 返回 400。仅在接口允许省略 `as_of_us` 时，缺省值为请求开始时刻。PG 计数可按发布绑定映射填写字符串 `module_id` 和 `endpoint_id`。显式复查继续使用 `/publications/{publication}/...`。

可选分页字段不用时请省略，显式传入 `null` 返回 400。时间差试算和查询不接受分页字段。ES 自动截止模式续页会更新可知截止，显式截止模式需沿用原值。游标绑定项目、对象、窗口、批次大小、字段映射、索引地址和注册来源的 `source_ref`、`resource_ref`、`version`。切换资源或升级到此版后，旧游标返回 400 时请清空游标，从第一页重查。仅切换发布且上述条件不变时可继续翻页。绑定或原始数据变化可能影响跨页结果。

### 对象快照

`POST /v1/projects/{project}/publications/{publication}/snapshots/{dataset}` 使用查询凭据和已发布来源绑定。请求最少提交 `{"object_id":"X"}`，读取最新可见状态。回看时填写 `at_us`，可追加 `as_of_us`。两者分别是现场时点和包含边界的可知截止，单位为 Unix 微秒。省略 `as_of_us` 时使用服务端本次请求开始时刻。

请求中 `at_us` 和 `as_of_us` 一旦提供就必须为整数，`0` 有效。使用服务端默认时刻时请省略相应字段。显式 `null`、字符串时间和单独传 `as_of_us` 均返回 400，不向来源发起请求。最新快照响应中的 `at_us: null` 只表示此次没有指定现场时点。

在既有 `WATER_HTTP_SOURCES` 登记项增加可选 `"snapshots":"current"` 或 `"snapshots":"history"`。Water 向同一个已登记的只读 URL 发出 GET，使用下面的查询参数。

- `view=snapshot` 与 `object_id` 标识要读取的对象快照。
- `as_of_us` 限制已可见证据。历史读取额外携带 `at_us`。来源以可知截止选修订，再以现场时间选最近可用的观测。撤回修订可以使某个观测失效。
- 现有分页明细继续使用原协议。状态型原始观测可追加字符串 `state`。

来源响应示例。

```json
{
  "object_id": "X",
  "observation": {
    "record_id": "check-10",
    "revision": 1,
    "state": "offline",
    "observed_at_us": 36000000000,
    "available_at_us": 36900000000
  }
}
```

当前读可以用 `observed_at_us: null` 表示观测时间未知。历史结果须有可核对的观测时间。`observation: null` 表示没有可用状态观测。Water 响应附带项目范围内的发布、绑定、来源、契约与查询时间，按配置填入 `history_supported`。能力未开启或对 `current` 发起历史查询时返回 422。越过时间或对象范围、来源返回格式不合约、来源失败时返回 502。任何快照值均表示当时的观测状态，变化事件与耗时分别走演化任务及其覆盖规则。

### PostgreSQL 明细模板

在项目路径下调用 `POST /sql-templates/generate`，提交 PG `binding`、逻辑输出 `fields` 和可选 `filters`，取得 `generated_sql`。从 OpenAPI 1.8.1 起，模板试算和正式模板取数在执行超时时返回 HTTP 504，不将超时解释为空行集。模板使用已登记资源，绑定须映射 `project_id`、`occurred_at_us`、`available_at_us` 和稳定的 `record_id`。

绑定的 `query_template` 包含 `fields`、可选 `filters`、`generated_sql` 和确认的 `sql`。可编辑两个生成排序键的升降序。调用 `POST /sql-templates/preview` 时提交绑定与时间、过滤及分页参数，仅允许第 1 页、1 至 20 条。生成和预览使用项目目录凭据，预览与正式查询的同步预算均为 50 秒。保存到定义草稿后按正常发布流程生效。正式查询使用 `POST /definitions/{definition}/sql-results/{dataset}`，请求参数包括 `start_us`、`end_us`、可选 `as_of_us`、`page`、`page_size` 及声明的 `filters`。结果附该次实际采用的发布 ID。正式读取使用项目查询凭据，页码为 1 至 1,000,000，每页 1 至 200 条。过滤键须与模板声明一致，值均为字符串。没有过滤条件时省略 `filters`。试算和正式查询均拒绝显式 `null` 的过滤对象或过滤值，返回 400。若输出别名遮蔽了底层排序键，生成的 SQL 会为该键加表名限定。存在此类冲突的旧模板需重新生成并确认后发布。省略截止时每次读取使用新的请求时间。见 [CLI 示例](clients.md#pg-模板结果)。

### 原始观测分页

- 按定义取最新观测使用 `POST /v1/projects/{project}/definitions/{definition}/observations/{dataset}`。传对象编号和发生窗口，支持业务日与时区。每次请求解析当前生效的发布。省略 `as_of_us` 时本次截止等于 `queried_at_us`，历史业务日也能看到后来可见的补录。显式截止约束可见记录，发布仍按请求时刻解析。见 [CLI 样例](clients.md#按定义查观测)。
- 按指定发布复查使用 `POST /v1/projects/{project}/publications/{publication}/observations/{dataset}`。沿用原发布、绝对窗口和可知截止。来源未保存历史输入时，不能保证复现。
- OpenAPI 1.14.1 校正了按定义查询的默认页长。ES 自动截止续页只延续排序位置，显式截止必须原值传回。切换方式或更换截止需清空游标。收到 400 且 `message` 为 `invalid observation cursor` 时可回到首页重查。HTTP 来源使用其自身的游标契约。

原始观测可传 `page_size` 和响应里的 `next_cursor`。请求中的游标字段名为 `cursor`。每页允许 1 至 200 条，`page_size` 和旧字段 `limit` 只能选其一。按定义查询默认 20 条，按发布 ID 查询默认 50 条。改变对象、窗口、页大小或来源时从第一页重新读取。计数查询仍独立使用全范围筛选。

### PostgreSQL 统计与 Elasticsearch 明细

- PostgreSQL 配置 `WATER_ANALYTICS_DSN` 和 `WATER_PG_SOURCES`。前者使用独立的业务只读连接，后者是资源数组，每项填写 `scope`、`source_ref`、`resource_ref`、`version`、`schema`、`relation`。资源应指向按业务口径组织好的视图。发布绑定映射 `project_id`、`occurred_at_us`、`available_at_us`。
- 调用 `POST /v1/projects/{project}/publications/{publication}/counts/{dataset}`，传入 `start_us`、`end_us`、`as_of_us`。也可用 `day`（`today`、`yesterday` 或 YYYY-MM-DD）和 `time_zone`（如 Asia/Shanghai）选择自然日。自然日请求可省略 `as_of_us`，此时使用请求开始时间。响应返回 `queried_at_us`、实际窗口和可知截止。
- PG 资源可选配同一 schema 下的 `progress_relation`。关系列为 `project_id`、`window_start_us`、`window_end_us`、`available_at_us`、`watermark_us`、`required_partitions` 和 `ready_partitions`。时间用 Unix 微秒，分区列用 `text[]`。同一项目与窗口的进度版本以可见时刻唯一排序。计数和进度在同一语句内读取。无证据时覆盖未知。水位到达窗口结束且所有必需分区齐备后才标记齐全。
- Elasticsearch 配置 `WATER_ES_SOURCES` 数组，每项填写 `scope`、`source_ref`、`resource_ref`、`version`、`url` 和 `index`。可选 `api_key_env` 指向保存只读 API Key 的环境变量名称。发布绑定映射 `project_id`、`object_id`、`record_id`、`occurred_at_us`、`available_at_us`、`revision`，可选 `message`。项目和对象用精确匹配字段，记录键须唯一并支持排序，时间字段为 Unix 微秒整数。
- Elasticsearch 使用同一个发布观测路由。查询保留每条命中记录，使用响应的续页游标读取下一页。当前分页未固定索引快照，读取期间索引变化可能影响跨页一致性。统计失败不影响独立发出的明细查询。

在工作台从趋势打开[关联记录](../knowledge/业务语义与分析平台设计.md#related-evidence-check)时，使用趋势的发布编号和可知截止，传入该期实际比较窗口。每行 `object_id` 必须匹配，`occurred_at_us` 在左闭右开窗口内，`available_at_us` 不晚于 `as_of_us`。保留重复记录、修订和撤回标记。分页位置与窗口覆盖相互独立，`coverage.complete=false` 时应提供缺口原因。

### 按业务日对比请求数

在当前定义的统计路径追加 `/trend`，使用 `POST /v1/projects/{project}/definitions/{definition}/counts/{dataset}/trend`。输入示例为 `{"day":"today","time_zone":"Asia/Shanghai","outcome":"failed"}`。可选筛选与统计切片相同，可传 `as_of_us`。两期固定同一发布、同一可知截止及一个 PG 只读快照。上期取当地日历前一天。任一必要的午夜不存在时返回 400，午夜重复时取较早一次。

- `previous` 和 `current` 分别报告前一业务日和所选业务日。各自的 `start_us`、`end_us` 是实际计数窗口，左闭右开。`coverage` 描述原业务日的来源覆盖。`version` 为重算采用的发布 ID 或来源汇总的口径标识。`count: null` 表示缺数。
- 两期使用相同字段映射和筛选，已登记视图需要按当前规则提供历史明细。沿用 `progress_relation` 的水位及分区证据。普通业务日按较短的已确认时段比较。无法确认覆盖或遇到非 24 小时业务日时保留两侧值，报告原因。可比时 `delta` 为本期减上期，`change_percent` 为百分数字符串，保留两位小数，正负中点均向远离零的方向舍入。例如从 32 降至 31，返回 `"-3.13"`。零基线只显示差额。
- 分别取两日窗口内可见的最新进度。对同一项目和窗口，若截至 `as_of_us` 的最大 `available_at_us` 有多条声明，返回 502，停止比较。较早的并列声明已被一条更新的可见声明取代时，可按更新后的声明读取。确认整日覆盖且没有匹配记录时计 0，缺少必要分区且没有匹配记录时返回 `null`。
- 如有整日历史汇总，可在同一 PG 资源配置 `summary_relation`。表位于同一 schema，列为 `project_id`、`window_start_us`、`window_end_us`、`available_at_us`、`filters jsonb`、`rule_version text`、`request_count bigint`。时间列使用 Unix 微秒。筛选精确匹配，值均使用字符串，空筛选为 `{}`。同一范围及可知时刻只允许一条记录。没有当日进度声明且没有匹配明细时，才回读截止前最新的整日汇总。上游应随明细归档同步撤下对应进度声明。仅有汇总时保留来源值，版本断点返回 `rule_changed`。

<a id="assignment-trend"></a>

### 业务日趋势的归属口径

从 OpenAPI 1.14.0 起，`/trend` 可使用[逐条发生时](#event-assignment)或[固定结构时点](#fixed-assignment)。两种方式必须显式给出 `as_of_us`，不可同时启用。默认仍按事实原归属。两期先对齐可比时段，重分组时不使用缺少关系依据的整日汇总。

- `previous.assignment` 和 `current.assignment` 各自返回归属参数、目标目录筛选前的 `missing` 与 `conflicts`。项目总数保留这些事实。分组与切片读取原事实声明的维度，模块与接口筛选读取目标编号。
- 指定模块或接口时，任一侧有未归属记录，只返回已确认数量。覆盖可比时返回 `reason=assignment_incomplete`，省略差额、百分比与各组差额。覆盖不足等其他不可比原因优先，仍可查看缺口。冲突时子级返回 422，去掉目标筛选后可查项目及事实明细。
- [命令行示例](clients.md#范围统计与事实下钻)选择模块 1。联调样本只有本日 10:04 前的覆盖证据，两天都截到 10:04，数量 2 和 3，`change_percent` 为 `"50.00"`。

### 请求数分组与下钻

在已发布 PG 数据集的 `fields` 中按需声明 `{"dimension_channel":"channel_code","dimension_kind":"kind_code"}`。列来自已登记视图，维度需能转换为稳定的文本值。趋势返回 `dimensions`，示例为 `["channel","kind"]`。客户端只传逻辑名，未知维度返回 422。

1. 在原趋势请求增加 `"group_by":"channel"`。两期对齐后，`groups` 按标签给出 `value`、`previous`、`current`、`delta`。单期没有出现的组按零补齐。未归属值为 JSON null，空字符串单列。两期都没有记录时省略 `groups`。
2. 保留原日期、时区、筛选和返回的 `as_of_us`，增加 `"slice":{"channel":"A"}`，将 `group_by` 改成 `kind` 即可继续分组。多个条件取交集，传 `{"channel":null}` 可查未归属。带维度筛选时禁用整日汇总回退。每次请求独立读取快照，跨请求不能保证数据库快照不变。
3. 两期无法比较时保留来源值，分组停止原因见 `group_reason`。两期合并超过 200 组时返回 `group_limit`，保留总量，不展示截断分组。零基线仍可分组。此能力仅适用于请求计数。
4. 客户端逐期核对 `groups` 的合计与该期 `count`，同时检查组名唯一、计数为非负整数和每组差额。两期总差相同也要分别核对两侧的合计。只要有一期非零，成功分组就必须给出组明细。超限或不可比时只给出停止原因及可用的总计。分组来自同一响应，不能拿上次请求的总计作本次分组的校验值。
5. 工作台切回“不分组”直接移除本次分组展示，保留切片和截止。重置下钻会清空维度切片并使用原截止重新请求，保留项目、接口等基础筛选。需要重新解析默认截止时点击「对比前一业务日」。

### 统计切片与事实分页

现有 PG `counts/{dataset}` 请求支持可选 `outcome`。取值为 `failed`、`succeeded` 或 `unknown`，省略时读取全部结果。汇总、趋势和明细请求中，不使用的选项应省略。显式传入空字符串作为 outcome 或 group_by，或将筛选、分组、分页或布尔选项设为 null，返回 400。趋势允许用 `{"slice":{"channel":null}}` 选择未归属记录。来源须映射 `outcome_known` 与 `outcome_failed`。所有聚合统计均按筛选后的集合计算，页面显示当前筛选。可选 `min_duration_us` 是包含边界的非负整数，要求同时传入 `module_id`、`endpoint_id` 且绑定映射 `duration_us`。缺少对应来源映射时返回 422。

需要按同一条件读取事实时，为该 PG 资源在 `WATER_PG_SOURCES` 配置 `"details":true`，并在发布绑定中将 `record_id` 映射到来源在项目内唯一的非空记录键。Water 在统计响应中返回 `details_supported:true`。随后可调用 `POST /v1/projects/{project}/definitions/{definition}/counts/{dataset}/details`。请求使用相同的窗口与筛选字段，再加 `page`（从 1 开始）和 `page_size`（1 至 200）。结果包含本次发布、数据集、事实记录，以及 `has_more`。OpenAPI 1.16.0 起每页都返回 `start_us`、`end_us`、`as_of_us` 和 `queried_at_us`。前两项为左闭右开的发生窗口，后两项分别为可知截止和本次请求开始时间，单位均为 Unix 微秒。排序依次按发生时间和来源记录键倒序，查询每次按当时生效的发布和可见数据重新执行。相对业务日也在每次请求重新解析。连续翻页可能看到新补入的记录。

Console 在同一次页面会话中按目录路径保留接口最小耗时。上卷时省略离开层级的定位和专用筛选。统计与事实分别查询，事实翻页保持当前筛选和全量聚合。若业务日变化使后续页的实际窗口与上一页不同，Console 按新窗口重查第一页一次。汇总和事实窗口不同会显示提示。按「刷新当前范围」重新读取两者。调试本地转发时，统计和事实查询使用 `WATER_LOCAL_TOKEN`，目录分页复用已配置的 `WATER_LOCAL_DIRECTORY_TOKEN`。

<a id="published-member-sum"></a>
### 按发布读取成员与单时点取值

OpenAPI 1.12.0 的 `POST /v1/projects/{project}/publications/{publication}/member-sums/{dataset}` 要求项目范围相符且有 `queries` 权限。调用方指定整体和时间。度量、单位和契约从发布绑定读取。响应标记 `origin=published`。

1. 在服务端 `WATER_HTTP_SOURCES` 的登记数组中，给实际支持此视图的只读来源增加 `member_sums: true`。以下回环地址仅作接入示例。

```json
[{"scope":"demo","service":"groups","contract":"groups-v1","url":"http://127.0.0.1:8091/members","member_sums":true}]
```

2. 在「语义配置」的 HTTP 来源绑定中声明一项可加度量并发布。度量编码使用字母、数字、点、下划线或连字符，单位为非空文本。单独做成员求和可留空耗时起终点。修改度量或单位后重新发布，旧版仍使用旧声明。

```json
[{"dataset":"population","service":"groups","path":"/members","contract":"groups-v1","member_sum":{"measure":"quantity","unit":"件"}}]
```

3. 在「对象快照」填入项目、发布 ID、快照数据集 population 和对象编号 G。展开「按已发布来源汇总成员」，填写成员时点 10、取值时点 20、可知截止 30，点击「查询成员汇总」。可直接使用 CLI 复验。先按[客户端说明](clients.md#water-cli)设置 URL、令牌，将实际发布 ID 赋给 `$publication`。

```powershell
'{"group_id":"G","membership_at_us":10,"sample_at_us":20,"as_of_us":30}' | go run ./cmd/water query --mode published-member-sum demo $publication population
```

4. Water 向登记路径发送一次 GET。参数为 `view=members`、`project_id`、`dataset`、`contract`、`measure`、`unit` 和上述四个请求字段。上游按项目隔离，按取值时点解析每人一项的观测，返回同一批次的关系与取值，正文最多 1 MiB。响应为[成员样本](../../testdata/lifecycle/member-sum.json)顶层增加 `project_id`、`dataset`、`contract` 三个字段。样本与查询的范围、度量、单位及三个时点必须一致。覆盖不足时如实填写 `relations_complete`，不得用截断页冒充完整集合。
5. Water 按[成员选择规则](#member-sum)确认可见修订、取值证据和缺口。结果见[字段字典](models.md#published-member-fields)。保留来源登记及历史数据才能按旧截止复算。Water 不自动保存这批原输入。使用单个来源、单个组、单个度量，每次查询独立取数。
6. 请求夹带地址、单位、关系、取值或覆盖声明返回 400。项目越权返回 403，找不到发布或绑定返回 404，未声明求和返回 422。上游失败、回显不一致或取值歧义返回 502，登记缺失返回 503，超时返回 504。成功取数但覆盖不足仍返回 200 和缺口，合计为 null。

<a id="member-sum"></a>
### 按成员选择时点求和

OpenAPI 1.11.0 的 `POST /v1/queries/member-sum` 接收[单组试算请求](../../testdata/lifecycle/member-sum.json)，返回[选中的关系、取值和合计](member-sum-response.json)。凭据需要 `queries`。请求体最多 1 MiB。所有时间均为 Unix 整数微秒，绝对值最大 9007199254740991。样本与覆盖声明来自调用方，响应标注 `origin=caller`。Water 不读取项目、发布或业务表，不保存输入与结果。

1. 用 `snapshot_id` 标记本批输入，`group_id` 指定目标整体。`measure` 是调用方确认可加的度量，`unit` 是目标单位。一个请求只使用一套成员编号、一个关系来源和一个度量。编号、名称、单位及证据引用均为非空字符串，首尾不含空白，最多 256 个 UTF-8 字节。
2. `sample_at_us` 声明整批取值所代表的时点。调用方先按该时点解析取值，再将每个成员的一项取值写入 `samples`。每项给出 `member_id`、十进制字符串 `value`（最多 64 字节）、`unit`、可知时刻 `available_at_us` 和 `evidence_ref`。修改取值时点需要重新提供样本。Water 不从多条取值中猜测应使用哪一版。
3. `links` 用 `member_id` 与 `record_id` 标识一条关系。提供正整数 `revision`、`group_id`、生效起点 `from_us`、可选的失效时刻 `until_us`、`available_at_us` 和 `evidence_ref`。未指定失效时刻时省略 `until_us`。撤回用更高修订、原记录键及 `retracted=true`，省略目标组和失效时刻。`until_us`、`group_id`、`retracted` 均不接受显式 `null`。手填试算传入上述空值返回 400，业务来源返回上述空值时已发布查询返回 502。先在 `as_of_us` 以内选最高可见修订，再按 `membership_at_us` 判断是否落在左闭右开的有效期。相同成员的多条有效关系保留各自证据，成员只计一次。
4. 仅使用截止时已可见的入选成员取值。同版关系冲突或入选成员有多条可见取值返回 422。缺必要范围或时间参数返回 400。`relations_complete` 须按此次成员时点及截止声明，未知时传 false，`expected` 与 `total` 均为 null。由调用方保证声明有依据。
5. `valid` 是有效取值数。`gaps` 区分缺样本、错误单位与无效格式。即使关系覆盖未知，`missing_sample` 仍统计已知入选成员中没有可见取值的人数。每人仅计一次，单位错误或格式无效的取值单独统计。覆盖不足或成员为空时 `total` 为 null。有效合计用十进制字符串返回，零值保留。返回的 `links` 和 `samples` 只包含选中且可见的依据。普通查询不归档，复查时请保留原始请求与响应。

工作台进入「对象快照 → 成员汇总试算」，载入示例或粘贴完整 JSON。留空沿用样本的成员时点，填入 20 只覆盖本次请求的 `membership_at_us`。样本中 B 在 20 退出，C 在 20 加入。取值时点 20、可知截止 30 不变，成员时点 10 得 8，时点 20 得 12。两次合计对应不同成员集合，不能据此推断同一批成员的增长。

<a id="fixed-assignment"></a>

### 按指定结构时点重分组

OpenAPI 1.10.0 给当前统计、按发布复查统计及统计事实分页增加可选参数 `structure_at_us`。两种重分组均未启用时按事实的原模块和接口统计，不读关系视图。指定时必须同时传 `as_of_us`，两者为 Unix 整数微秒。前者指定要套用哪一刻的结构，后者决定允许使用哪些事实与关系修订。事件范围仍由业务日和时区或绝对窗口决定。[业务日趋势](#assignment-trend)也可指定同一结构时点。

1. 在业务 PG 的同一 schema 中提供单一关系角色的只读视图。将视图名作为 `assignment_relation` 加到对应的 `WATER_PG_SOURCES` 资源。更改关系口径时使用新的资源版本并发布对应绑定。保留旧版本映射以便回查。事实绑定需映射不同的 `module_id` 和 `endpoint_id`。要查逐条证据，还需启用上节的统计事实分页。
2. 视图约定如下。每次查询只访问已登记项目，独占事实表也要在关系视图中提供项目标识。每个仍归原处的接口也应提供明确的自指关系。目标编号与项目目录保持一致。来源负责保证标识有效、数据类型及同一关系的修订顺序，不能原地覆写历史。
3. 调用方按目标目录下钻。汇总的 `assignment` 返回结构时点，以及在相同事实窗口、结果和耗时条件下、目标目录筛选前的 `missing` 和 `conflicts` 事实数。项目总数保留两类记录。没有可见关系的记录不进入子组。若有冲突，当前实现保守地拒绝这一事实范围内的模块与接口汇总，可从项目明细定位冲突。直接读取带目标筛选的明细仅返回已确认匹配项。
4. 明细的 `assignment.status` 取 `matched`、`missing` 或 `conflict`。原始模块与接口随记录返回。仅唯一命中时返回目标编号、证据引用、修订与可见时间。事实窗口覆盖和关系缺口各自独立，项目总量不能靠相加已展示的分组推断。

| 关系视图字段 | PG 类型与含义 |
| --- | --- |
| `project_id`、`link_id` | text，项目和稳定关系标识，不能为空 |
| `original_module_id`、`original_endpoint_id` | bigint，事实原归属。与项目、关系标识共同确定修订序列 |
| `revision`、`available_at_us` | bigint，正整数修订号与首次可见时间。先限定可见，再选最高修订 |
| `valid_from_us`、`valid_to_us` | bigint，左闭右开，结束可为 NULL 表示无上界 |
| `retracted` | boolean，最高可见修订已撤回时不回退到旧修订 |
| `module_id`、`endpoint_id` | bigint，重分组目标。有效关系要求两者均为正数，撤回记录可以为空 |
| `evidence_ref` | text，定位此次修订的非空证据引用 |

完全相同的关系重放只参与一次匹配，事实行不去重。同版内容冲突或同一原始身份同时命中多条关系时不任意挑选。来源缺少登记或必要映射返回 422，缺少显式截止或同时启用两种重分组返回 400。已登记视图读取故障返回来源错误。见 [PG 样本](../../tests/integration/assignment_test.go) 和 [CLI 示例](clients.md#范围统计与事实下钻)。

<a id="event-assignment"></a>

### 按每条事实发生时的关系重分组

OpenAPI 1.13.0 支持当前统计、按发布复查统计和当前统计事实分页。复用[同一关系视图](#fixed-assignment)。用下面的条件查询整天的事实，按每条记录的 `occurred_at_us` 判断归属，只允许使用截至 UTC 1970-01-05 10:05 可见的事实和关系修订。

```json
{"day":"1970-01-05","time_zone":"UTC","assignment_at_event":true,"as_of_us":381900000000}
```

[联调样本](../../scripts/console-assignment.mjs)中，10:00 前的一条仍归原接口，恰在 10:00 的两条及稍后的一条归新接口。把截止退回一微秒，承接尚不可见，项目总量仍为四条，汇总中相应字段如下。

```json
{"count":4,"as_of_us":381899999999,"assignment":{"assignment_at_event":true,"missing":3,"conflicts":0}}
```

分页请求另传 `page`、`page_size`。明细顶层回显 `assignment_at_event` 和 `as_of_us`，每行保留发生时刻和归属依据。两类响应均不返回固定结构时点。目标筛选、缺口与冲突处理沿用上节规则。若启用按发生时归属，缺少截止或同时传 `structure_at_us`（含 0）均返回 400。缺少关系映射返回 422。

### PG 范围统计的可选度量

<a id="field-drift"></a>

**OpenAPI 1.9.0 字段变化与未知结果**

使用 `Accept: application/json` 时，已识别的字段变化返回 `code=field_drift`。PG 返回 422，直接读取 HTTP 或 ES 观测、HTTP 快照时上游字段异常返回 502。读取 `drift.dataset`、`metric`、`field`、`column`、`expected`、`actual` 定位数据集、受影响的计算、逻辑字段、来源字段、期望及实际情况。例子为 `requests / failure_rate / outcome_raw / status / text / int4`。诊断不含 SQL 和记录内容。其他错误可能没有 drift，调用方仍需处理通用失败。

PG 的 `drift.metric` 还可指向辅助来源。遇到 `coverage` 时核对窗口进度和分区数组，原始明细仍可单独查询。遇到 `assignment` 时核对归属关系视图及撤回标志，按原归属查询不依赖该视图。遇到 `daily_summary` 时核对历史日汇总的版本、筛选和计数列。修复来源列后可重试原请求，修改已发布的映射则需重新发布。覆盖未确认时不要把缺失的涨跌幅填成零。

HTTP 观测页必须声明对象、存在性、记录数组和覆盖情况。覆盖不完整时提供原因。快照无记录时显式返回 `"observation": null`，省略此字段会返回字段诊断。指定 `at_us` 后，非空快照还必须包含 `observed_at_us`。ES 的消息、模块编号、接口编号和名称可以缺省，返回时须符合已登记的单值映射，不能为 `null` 或空数组。ES 搜索提前终止时，明细查询返回 502，不返回记录或续页游标。

PG 可在结果标志之外增加 `fields.outcome_raw`，指向文本列。数值状态码可由来源视图转为文本。业务方负责在视图里定义未映射状态并将其标为未知。只有 known 为真、failed 非空且已配置的原始码非空值（非 NULL）时才计入已知。明细按可用性返回原始 `outcome_raw`，例如 `"599"`。总量包含未知，失败率分母只包括已知，分母为零时省略失败率。

计数数据集可映射布尔字段 `outcome_known`、`outcome_failed`，两者须成对配置。另可映射整数微秒字段 `duration_us`。PG 在该次完整筛选范围内计算结果。响应的 `statistics` 可含 `known`、`failed`、`failure_rate`（失败数除以已知数）和 `average_duration_us`（样本平均耗时）。OpenAPI 1.15.0 为已映射结果的汇总增加 `unknown`（总数减已知数）和 `result_coverage`（已知数除以总数）。比率为 0 至 1 的小数字符串，耗时为微秒小数字符串。分母为零或没有耗时样本时，相应度量省略。目录游标只作用于目录列表。

当前定义与指定发布的汇总都可选传 `"require_complete": true`。默认只按已知结果计算失败率。开启后还须确认时间窗口完整（`coverage.complete` 为真）且没有未知结果，否则省略失败率，保留计数、结果覆盖率及样本平均耗时。明细和趋势请求不接受该参数。

例如时间窗口完整，100 次请求中有 10 次失败、20 次未知。默认返回的 `statistics` 中 `known` 为 80，`unknown` 为 20，`result_coverage` 相当于 `"0.8"`，`failure_rate` 相当于 `"0.125"`。要求完整覆盖时省略 `failure_rate`。

### 原始观测的接口标识

来源可提供 `module_id`、`endpoint_id` 和 `endpoint_name`。编号使用十进制字符串。ES 通过同名逻辑字段映射来源，`endpoint_name` 保留记录中的名称，缺省时保持缺省。需要知道当前名称时，以项目、模块和接口编号查询目录详情。

用查询所属项目和该条记录的两个编号请求 `GET /v1/projects/{project}/modules/{module}/endpoints/{endpoint}`。按字符串保留编号，避免大整数精度损失。目录名称描述当前登记，不能回填缺失的 `endpoint_name`。只有名称或缺少模块时不按同名匹配。目录读取失败也应保留来源返回的每条观测。见 [M05.4 验收](../knowledge/业务语义与分析平台设计.md#m05-4)。

### 查询耗时度量

日常查询使用 `POST /v1/projects/{project}/definitions/{definition}/elapsed`。Water 按项目和定义在请求开始时选定生效发布，响应中的 `publication_id` 指明采用的版本。调用方传入的 `as_of_us` 控制来源观测可见性。只有草稿或本项目无发布时返回 404。请求体和查询权限与按发布 ID 查询一致。

按定义定位生效发布超过查询预算时返回 504，后续绑定和业务来源不会继续读取。没有生效版本返回 404，目录故障返回 503。使用发布 ID 可以显式复查该版本的定义与绑定。按定义或按发布 ID 查询时，已选定发布的耗时声明读取超过预算返回 504，声明缺失返回 404，目录故障返回 503。

保存来源草稿时可附上 `"elapsed":{"start_dataset":"payment","end_dataset":"receipt"}`。两者必须引用本次草稿中不同的数据集。发布后，这两个角色和相应绑定随版本固定。调用 `POST /v1/projects/{project}/publications/{publication}/elapsed` 时只传 `object_id`、`start_us`、`end_us`、`as_of_us`，使用查询权限。

Water 按同一对象、窗口与可见截止并行读取两边。每侧最多读取三页、每页最多 200 条，且各页与两侧共用一次请求的 50 秒预算。单侧超时时保留另一侧已完成的证据，超时侧标记 `source_timeout`。已完成的读取按该次读取结果判定，共享截止随后到达时不会把该侧改标为超时。这也适用于单侧读取发布绑定时用完查询预算的情况。此时不会继续调用该侧业务接口。若在业务取数前到达截止、绑定已经成功返回，本侧仍携带绑定 ID、摘要、服务引用和契约，观测页为空。第一页提供非空 `snapshot_ref` 才会读取后续页。后续页须保持对象、存在性、覆盖与快照引用一致。结果的 `pages_read` 表示已接受的页数，`page.items` 是这些页的合并证据。如果超过预算、游标循环、快照不一致或后续读取失败，只保留已接受的证据，耗时为 `null`。

来源须按可见截止选定修订，再按发生时间过滤，并报告覆盖。更正后的记录移出窗口时，来源不得返回旧修订。Water 在完整证据内按记录 ID 去重并选版。缺记录、覆盖不足、多条候选、同版本冲突、来源失败、终点早于起点或耗时溢出时返回 `elapsed_us: null`。合法同刻返回 0。

成功读到的两侧证据随响应保留，包括绑定 ID、摘要、来源契约和原始观测页。来源只失败一侧时仍返回另一侧的证据。已发布记录缺失或未声明耗时度量时返回 404。


### 草稿耗时试算

`POST /v1/projects/{project}/definitions/{code}/draft/elapsed` 需要同一个项目凭据同时拥有 `directory` 和 `queries` 权限。请求与正式耗时查询的对象及时间字段相同，另传已保存的 `revision`。当前草稿已变化时返回 409，缺耗时声明时返回 422。读取草稿超过查询预算时返回 504，目录不可用时返回 503。

响应标注 `definition_id` 与 `draft_revision`，并保留两侧来源与观测证据。草稿没有正式发布 ID、绑定 ID 或发布绑定摘要。草稿成功返回后若共享预算已到期，试算仍返回草稿修订，两侧标记 `source_timeout`，保留已声明的服务与契约，耗时为空。试算使用服务端已登记的只读 HTTP 来源，沿用正式查询的候选处理和耗时规则。它不写入发布、运行及绑定记录。查询当前发布或历史发布的输入与结果独立于草稿试算。

## 已发布耗时的只读验收命令

准备独立核对过的验收文件，填写同一对象、窗口、可知截止、预期耗时和两侧证据。证据写明数据集、记录 ID、修订号、发生与可见时间。每例可选填 `elapsed_unit` 来固定预期输出单位，取 `us`、`ms`、`s`、`min` 或 `h`。省略时仍按响应单位独立换算。预期无耗时的场景填写 `elapsed_us: null`，并写明整体与相应来源的原因。文件可包含多组查询，按顺序执行。

```powershell
go run ./cmd/water-verify-elapsed -base "$waterBase" -project "$project" -publication "$publication" -manifest "$caseFile"
```

查询令牌从当前进程的 `WATER_TOKEN` 读取。命令只访问已发布耗时查询接口，正常输出样本名称和通过状态，失败时返回非零并报告字段类别。它核对响应中的发布 ID、对象、窗口、可知截止、耗时值和两侧证据，也接受经证据支持的预期缺失结果。来源记录和凭据不写入命令输出。远程服务使用 HTTPS，本机回环可用 HTTP。

[商城导出验收样例](../../testdata/httpobs/order-export-acceptance.json) 与商城 tools/water/sample.json 的合成记录配套，覆盖首次可见前后、更正落在窗口右界、扩大窗口和超出导出覆盖。运行 `./scripts/test-catalog.ps1 -OrderExport` 时，测试将该清单交给命令共用的只读验收器。真实验收要替换为独立核对的清单，不能从待验收响应生成预期。不要将真实清单、订单明细或凭据提交到仓库。

同一份清单需要连续复核时，在上述命令末尾追加 `-rounds 30 -pause 2s`。默认只跑一轮，轮数范围 1 到 1000。多轮模式每次请求完成后再等待，默认 1 秒，允许 100 毫秒到 1 分钟。始终串行执行，清单只读取一次，发布 ID 和可知截止保持不变。每轮打印累计通过数、总耗时和最慢单次耗时。发现不一致立即退出，报告样例名称和轮次。样例名称不要包含订单号等敏感值。该命令使用 Water 查询令牌，不能直接替代 Console 浏览器会话。

验收工具对每侧的合并证据检查页数和容量。`pages_read` 若提供必须是 1 至 3 的整数，省略时按单页核对，后续页读取失败且保留了证据时必须提供。每页最多 200 条，多页需要有效的 `snapshot_ref` 和完整覆盖。合并结果只能证明总量是否超限，无法还原每一页的实际条数。

验收工具会先独立核对清单。记录发生时间必须在左闭右开窗口内，发生和可见时间均不得晚于可知截止。两侧都有记录时，耗时必须等于终点减起点的微秒差。逆序或溢出分别使用 `end_before_start` 或 `duration_overflow`，耗时为空。任一侧缺记录时整体原因为 `incomplete_evidence`。

工具分别检查精确微秒 `elapsed_us` 与显示值 `elapsed_value`。已知值使用响应单位的十进制字符串，最多 12 位小数。未知时两者都必须显式为 `null`，不能省略或填零。验收清单中的未知原因须使用以下来源侧代码。

- `object_absent`、`object_unknown`、`missing_observation` 分别核对来源的存在性声明、空页及有效成员。来源明确否认对象存在时，不能同时返回记录或后续游标。
- `additional_pages` 必须有下一页游标。`incomplete_coverage` 必须给出覆盖不全标志和说明。收到的页均须有绑定标识、摘要、对象和可核对的时间范围。
- `conflicting_revision` 与 `ambiguous_observation` 按最高可见修订分别核对同一记录内容冲突、多个有效记录。重复投递同一修订不会增加有效候选数，旧修订不能覆盖更正或撤回。
- `source_timeout`、`source_failed`、`source_unconfigured`、`binding_unavailable` 和 `page_snapshot_changed` 只能核对错误声明与已返回的证据。返回 `page_snapshot_changed` 或带观测页的 `source_failed` 时，还须保留 1 至 2 个已接受页的计数、原快照引用、待查游标及完整覆盖声明。首个来源页读取失败时可省略观测页，已读页数须为零。工具不访问上游，无法证明故障原因或来源没有漏报记录。

**按来源与发布版本复核**

在清单的 `start` 和 `end` 内分别填写需要比对的字段。以下字段是可选的非空预期。旧清单省略这些字段时仍按原规则比对，不代表已经验证了来源身份。

1. 从变更前留存的配置或指定发布的 `GET /v1/projects/{project}/publications/{publication}/bindings/{dataset}` 独立核对路径，取出 `service`、`contract` 和 `binding_id`，将该接口的 `digest` 填到清单的 `binding_digest`。绑定 ID 为小写 UUID，摘要为 64 位小写十六进制文本。目录读取由具备目录访问能力的调用方完成。仅查询的验收命令不额外读取绑定，不需要扩大查询凭据的权限。
2. 若业务记录提供了[原始接口标识](#原始观测的接口标识)，在对应的 `record` 内填 `module_id` 和 `endpoint_id`。使用十进制字符串，取值 1 至 9223372036854775807，无前导零。原始接口编号与读取绑定 ID 分别核对。记录未提供编号时不能用目录当前值补写。
3. 验收命令每例仅调用一次已发布耗时接口，只发送查询参数。明确指定的非空字段须逐项相符，缺失也算失败。同一记录同一修订的每次投递都须符合预期。不同修订可以来自不同接口。未取得绑定的超时场景若填写了绑定预期，验收会报告无法匹配。
4. 要验证切换后的历史结果，保留原发布 ID、原清单和来源证据。回查原发布时仍使用原清单。缺失历史证据时，当前发布的正确结果不能证明历史计算正确。

仓库提供[完整证据样本](../../testdata/httpobs/elapsed-acceptance-complete.json)与[缺收货样本](../../testdata/httpobs/elapsed-acceptance-missing.json)。这两份固定样本分别对应本地测试的两个发布。用于真实商城验收时，应先从经确认的来源独立写入期望值，避免把被验接口的第一次返回当作预期。

## 公共类型与客户端

[字段字典](models.md)解释字段、约束和计算顺序。[OpenAPI 3.1](openapi.json) 中的 components.schemas 是跨语言类型定义。可以将文件导入支持 OpenAPI 3.1 的工具，按 operationId 生成客户端。生成后用上表的请求和响应做序列化往返测试，尤其核对复合键顺序、字段大小写和可空数组。

- Go、Java、TypeScript 调用方可根据契约生成自己的 DTO。当前没有单独发布的 SDK。请勿依赖 Water 的 internal 包。
- 工作台前端经受信任的后端调用，服务令牌留在服务端。远程连接使用 HTTPS。调用方负责任务授权和来源隔离，发送前移除凭据与无关敏感字段。
- 所有 POST 使用 Authorization 请求头，值为 `Bearer <token>`。提交单个 JSON 对象，正文最多 1 MiB，不接受未知字段、SQL 或额外 JSON。两种查询使用带时区的 RFC 3339 字符串，演化任务使用 Unix 微秒整数。请求按样例拼写，响应按原始键名解析。
- 文档描述推荐发送的完整结构。Go 解码器可能接受省略值或大小写变体，跨语言调用不要依赖这些宽松行为。

## 失败处理

先读 HTTP 状态码。成功查询返回 JSON，默认错误为纯文本。明确发送 `Accept: application/json` 时，已匹配接口的应用错误返回 ErrorResponse，例如 `{"status":403,"code":"forbidden","message":"forbidden"}`。status 是 HTTP 状态，code 是状态对应的英文标识，message 仅供排查。未匹配路由、405 和网关错误可能仍为纯文本。

| 状态 | 排查与处理 |
|---|---|
| 400 | 检查大小、字段名、时间格式、mode、定义二选一和 UUID 格式。超过 1 MiB 也可能返回 400 |
| 401 | 检查 Bearer 令牌，避免将令牌输出到日志 |
| 403 | 令牌有效但没有该操作权限，请核对调用方配置 |
| 404 | 核对路由及部署版本。timeline 和演化任务还需核对发布 UUID 与服务端配置的范围 |
| 405 | 核对 GET 和 POST |
| 422 | 排查身份、观测版本冲突、缺失证据、状态与定义不匹配或同一时间顺序不明 |
| 503 | 检查目录连接、权限与迁移。可有限重试，不能解释成没有观测 |

## 维护约定

新增公共类型或接口时，同步更新 OpenAPI、字段字典、最小请求和实际响应。变更字段名、含义或必填性前，先核对已有调用方。规划中的能力不列作已发布接口。

<a id="category-example"></a>

### 商品出现在分类 B，是否已经离开 A

先看来源记录表达的含义。下面两个独立样例使用同一商品 `SKU-17`，日期为 2026 年 1 月 1 日，时间为 UTC。商品的身份始终由 demo、product 和 sku 确定，分类不参与商品主键。

**场景一，来源分别报告商品与 A、B 的关系。** [关系观测请求](../../testdata/lifecycle/category-observations.json)走 `POST /v1/queries`。两条 `member_of` 记录分别用 link-A 和 link-B 标识，target 指向分类对象。10:50 可见的 link-B 第 2 版撤回第 1 版。

| 可知截止 | 查询可见证据 | 能确认的事实 |
| --- | --- | --- |
| 10:10:59.999999 | link-A | 来源报告了 A，此刻还看不到 B 的记录 |
| 10:11 至 10:50 前 | link-A、link-B | 两条不同的归类记录均可见。仅凭先后顺序无法确认 A 已失效，也不能证明两者同时有效 |
| 10:50 | link-A | B 的记录已撤回。A 仍是原来的第 1 版，未新增迁回事件 |
| 再查 10:30 | link-A、link-B | 旧截止仍能复核当时可见的两条记录 |

**场景二，来源明确报告唯一主分类的迁移。** [主分类变更请求](../../testdata/lifecycle/category-changes.json)走 `POST /v1/tasks/evolution`。调用方确认初始主分类为 A，且每次变更都有前后态。窗口为 [10:00, 10:35)。10:10 发生的 A → B 到 10:40 才可见，10:30 发生的 B → A 在 10:31 已可见。

| 可知截止 | 验证结果 |
| --- | --- |
| 10:39:59.999999 | 只看得到 back-to-A，它要求前态 B，初态却为 A。HTTP 422，`broken_chain` 指向 back-to-A，不泄露尚不可见的步骤，不返回部分轨迹 |
| 10:40 | 两步齐全，按发生时间执行 move-to-B、back-to-A，终态 A，保留中间的 B |
| 反转投递顺序，分别重复两个截止 | 两个响应分别与原来一致 |

两个请求不能互换。当前观测接口按截止时间返回证据，没有根据有效期判断唯一归属。演化接口只检查调用方明确给出的状态接续。要回答某笔订单发生时应归入哪个分类，还需要订单发生时点、主分类约束和有效期依据。

在 Water 根目录运行 `go test -count=1 -v ./internal/transport -run '^TestCategory(Evidence|Transfers)$'`。

<a id="stock-example"></a>

### 一笔出库被投递两次，库存怎么算

[库存观测样例](../../testdata/lifecycle/stock-observations.json)只涉及仓库 W1 的 SKU-17，单位为件。日期为 2026 年 1 月 1 日，时间为 UTC。请求按乱序提交。使用有查询权限的凭据调用。

```powershell
Invoke-RestMethod "$base/v1/queries" -Method Post -Headers $headers -ContentType application/json -InFile testdata/lifecycle/stock-observations.json
```

| 发生时间 | 可知时间 | 流水与修订 | 来源报告 |
| --- | --- | --- | --- |
| 10:00 | 10:00 | opening v1 | 期初库存 100 件 |
| 10:10 | 10:11 | ship v1 | 出库 10 件，完全相同的记录投递两次 |
| 10:15 | 10:40 | loss v1 | 减少 5 件，迟到 25 分钟 |
| 10:20 | 10:21 | receive v1 | 入库 20 件 |
| 10:10 | 10:50 | ship v2 | 原出库更正为 8 件，取代 v1 |

`POST /v1/queries` 返回截止时可见的事实及证据引用。下面的余额由测试按样例约定独立计算。期初量 `opening_balance` 只取一次，之后逐笔加上有正负号的 `quantity_delta`。没有期初依据、单位不同或流水覆盖未知时，不能把按已见记录算出的数当作实盘库存。

| 顶层 as_of 的时刻 | 按发生时间排列的可见记录 | 按已见流水推算 |
| --- | --- | --- |
| 10:39:59.999999 | opening、ship v1、receive | 100 − 10 + 20 = 110 |
| 10:40:00 | opening、ship v1、loss、receive | 100 − 10 − 5 + 20 = 105 |
| 10:50:00 | opening、ship v2、loss、receive | 100 − 8 − 5 + 20 = 107 |
| 反转投递顺序，再查第一个截止 | opening、ship v1、receive | 110 |

**同额不一定是重投。** 在同一对象下，Water 按 source 和 id 区分流水。同一修订内容一致才合并。若再加一条同刻的独立出库 ship-2，10:40 的推算值为 95 件。若把两份 ship v1 中的一份改成扣 11 件，HTTP 返回 422，不返回部分事实。修订号只在同一条流水内比较。

**迟到记录可能使后续余额失效。** 在独立的 Yi 测试中，调用方先提供 `100 → 90 → 110`。插入 `90 → 85` 后，原入库步骤仍要求从 90 开始。Yi 返回 `broken_chain`，指向 receive，当前为 85，要求为 90。调用方核对入库数量后提供 `85 → 105`，新轨迹才接通，旧结果仍为 110。这个测试直接调用 Yi，不把流水查询结果自动转换成变化，也没有通过 Water 的二状态任务计算库存。

复核命令为 `go test -count=1 -v ./internal/transport ./internal/adapter/yi -run '^(TestStockAsOf|TestYiStockChain)$'`。

<a id="price-example"></a>

### 价格更正和再次调价怎样区分

[商品价格观测请求](../../testdata/lifecycle/price-observations.json)使用 `POST /v1/queries`，在已有查询权限的情况下可直接发送。

```powershell
Invoke-RestMethod "$base/v1/queries" -Method Post -Headers $headers -ContentType application/json -InFile testdata/lifecycle/price-observations.json
```

商品 SKU-17 在 2026 年 1 月 1 日 UTC 有三个价格观测点。10:00 为 100 元，10:10 初报 80 元，10:30 为 100 元。10:45 来源更正了 10:10 的价格，仍使用 `catalog/sale` 这条记录的身份，修订号由 1 增至 2。四条输入故意乱序。只改变顶层 `as_of` 即可复核。

| 可知截止 | 按发生时间排列的三个观测值（分） | 10:10 的证据 |
| --- | --- | --- |
| 2026-01-01T10:44:59.999999Z | 10000、8000、10000 | catalog/sale/v1 |
| 2026-01-01T10:45:00Z | 10000、7999、10000 | catalog/sale/v2 |
| 再查第一个截止 | 10000、8000、10000 | catalog/sale/v1 |

更正针对同一条观测，不能把 10:45 当成一次从 80 元到 79.99 元的调价。样例约定 `TypeCode=cny_fen`，`Text` 为整数分的字符串。Water 保留原文，不会自动校验币种、转换小数或计算差额。两次采样之间的完整价格路径仍然未知。

另一个独立场景中，来源明确给出两次调价 `10000 → 8000 → 7999`，分别使用 sale、adjust 两个事件 ID。Yi 可按状态标识接续两步。Water 现有演化任务只接受定义的 start 和 target 两个状态，声明 10000 和 8000 后，第三档 7999 会返回 HTTP 422，错误码为 `invalid_input`，指向 adjust。多档价格观测走查询接口，不能把价格样本直接交给演化任务。

复核命令为 `go test -count=1 -v ./internal/transport ./internal/adapter/yi -run '^(TestPriceAsOf|TestPriceAxisBoundary|TestYiThreeStateIDs)$'`。

<a id="evolution"></a>

## POST /v1/tasks/evolution

[完整请求](../../testdata/lifecycle/evolution.json) · [实测响应](evolution-response.json) · [权限配置](clients.md)

实测响应使用 `scope=fixed` 和 Yi `v1.2.0`。调用范围参与数据摘要和输入摘要计算，使用其他范围时这两项会变化。

在 WATER_CLIENTS 的授权项中显式设置 `"evolution":true`，旧令牌默认无此权限。调用方确认单对象、单轴、输入完整性和窗口前的初始状态。提供 definition 或 publication 之一，values 按定义主键顺序填写。使用已有授权请求头可在 Water 根目录执行下列命令。

```powershell
Invoke-RestMethod "$base/v1/tasks/evolution" -Method Post -Headers $headers -ContentType application/json -InFile testdata/lifecycle/evolution.json
```

- 使用配置好的 PostgreSQL 来源时，提交 `publication` 和 `source`，省略 `changes`。详见[来源模式](#evolution-source)。
- `changes` 只接受有前后态的变化及撤回。空数组表示调用方确认没有变化，终态沿用初态。仅有快照无法证明变化，不应据此提交任务。
- 每条变化用稳定 id 和正整数 revision 标识。先筛选 available_at_us ≤ as_of_us，同 ID 选择最大可见修订。同版内容冲突报错。较晚才可读的记录不会出现在响应里。最新可见版 retracted 为 true 时该 ID 撤回，不能退回旧版。
- 提供 `initial_state` 时必须为非空白字符串。内联变化的 `retracted` 可以省略或传布尔值。`order_scope` 和 `position` 须同时省略或同时提供，前者为非空白字符串，后者为整数（含 0）。这些字段显式传 `null` 或顺序字段不成对时，同步与异步均返回 400，不登记任务。可用原幂等键提交修正后的请求。
- 发生时间落在 [window_start_us, window_end_us) 内才参与接续。所有时间均为有符号 Unix 微秒，0 有效。同刻多条须给同一来源的 order_scope 及互异的 position。不得用请求顺序替代。
- 返回 applied 及 excluded，排除原因包括 outside_window 和 retracted。样例先收到 return，再收到 enter，按发生时间执行 A → B → A。将 as_of_us 从 40 改到 39 时只可见 enter，终态为 B。
- 缺少时间依据、同刻歧义、断链等返回 HTTP 422 和 code，可定位时包含 ids，不返回部分轨迹。同步计算不保存输入和结果，不负责调度、重试或补算。

<a id="async-evolution"></a>

### 异步提交、取回和取消

原调用不带下面两个请求头时仍同步返回 HTTP 200。使用异步模式时，同时提供 `Prefer: respond-async` 和 `Idempotency-Key`。键长度为 1 到 256 个可见 ASCII 字符，不能包含逗号或空格。以下示例复用已授权的 `$headers` 和上文的请求文件。

```powershell
$key = [guid]::NewGuid().ToString('N')
$asyncHeaders = $headers.Clone()
$asyncHeaders['Prefer'] = 'respond-async'
$asyncHeaders['Idempotency-Key'] = $key
$receipt = Invoke-RestMethod "$base/v1/tasks/evolution" -Method Post -Headers $asyncHeaders -ContentType application/json -InFile testdata/lifecycle/evolution.json
$url = "$base/v1/runs/$($receipt.run_id)"
$run = Invoke-RestMethod $url -Headers $headers
# 若需要停止任务，可显式调用以下命令
# Invoke-RestMethod "$url/cancel" -Method Post -Headers $headers
```

- 异步提交读取入参后，定义解析和受理检查共用 5 秒。受理检查超时返回 504，不新增任务或占用新键。真正的权限拒绝仍返回 403。若无法确认服务端是否已受理，保留原键和原输入重试。
- 受理返回 HTTP 202、`{"run_id":"…"}` 和指向状态接口的 `Location`。202 只表示受理。提交连接断开后任务仍会执行。丢失回执时复用原键和原输入。同客户端同项目下，保留期内返回原 ID。换输入仍用旧键返回 409。要刷新或重试失败任务，使用新键。
- `GET /v1/runs/{id}` 返回 `run_id` 和 `state`。在 `queued` 或 `running` 时稍后再查。`succeeded` 附带 `result`，与同步成功响应结构相同。`failed` 附带 `problem`。`cancelled`、`timed_out` 均无结果。查询不重跑演化。
- `POST /v1/runs/{id}/cancel` 返回当前快照。取消已结束任务不会改变终态。任务从受理起最多 5 分钟，包含排队。Yi 已开始的计算返回后才能释放执行槽。
- 查询和取消必须由原客户端在原范围内发起，仍需演化权限。发布和来源访问会再次校验。取回时任务不可用、无权读取、已清理或进程重启均返回 404。未认证返回 401，缺演化权限返回 403。
- 异步来源要求 PostgreSQL 普通表或分区表，当前角色需有 schema 的 USAGE 和整表 SELECT，且不能对该角色启用行级过滤。不符合条件的异步提交返回 403。下文的授权视图适用于同步调用。异步模式不要求扩大数据库权限。
- 每进程最多同时执行 2 个异步任务。排队与运行合计最多 32 个，连同未过期的终态共限 128 条。请求体上限 1 MiB。每个未完成任务预留 2 MiB，结束后按结果实际编码字节数计入 64 MiB 总预算。单份结果超过 2 MiB 返回 `result_too_large`。终态保留 5 分钟，查询和同键重发不续期。
- [客户端配额](../knowledge/业务语义与分析平台设计.md#evolution-quota)按启用演化权限的客户端数量划分。例如两个客户端各有 1 个执行槽、16 个未完成名额、64 条总记录和 32 MiB 载荷预算。即使另一个客户端空闲，也不借用其额度。所有额度只在当前进程内有效，提交、查询、取消须路由到同一进程，重启不恢复。
- 同步和异步演化提交共用入口。鉴权通过后，最多 4 个请求同时读取请求体并处理，含等待者合计最多 64 个。仅按有演化权限的客户端数量平分这两项额度，各自向下取整且至少为 1，不借用空闲份额。两个客户端时，每方最多同时处理 2 个、含等待最多 32 个。全局上限始终有效。任一入口额度已满（含等待者）或等待 2 秒仍未取得处理名额，返回 429（`evolution intake busy`），此次请求尚未检查幂等键。查询和取消走独立入口。
- 通过入口后，命中进程或客户端的任务容量限制返回 429（`run capacity reached`）。重试时请退避并保留原键和原输入，已受理且未过期的任务仍可取回原 ID。新任务请退避重试。任务结束即可释放未完成名额，但记录数和可用字节仍影响下一次受理。

<a id="evolution-source"></a>

### 按已发布定义从 PostgreSQL 读取变化

`POST /v1/tasks/evolution` 支持两种输入。直接提交 `changes` 沿用原合同。来源模式仅接受已发布定义。服务端按客户端名称、授权范围、发布 UUID 和数据集名称逐项匹配，再按定义中的身份字段顺序绑定 `values`。请求不能指定表名、连接串或项目。调用方仍须确定窗口开始前的初态和数据完整性。

```json
{
  "publication": "b32c2e9d-aed0-4cb3-aef5-c67e86d3e824",
  "source": "changes",
  "values": ["SKU-17"],
  "initial_state": "listed",
  "window_start_us": 10,
  "window_end_us": 40,
  "as_of_us": 50
}
```

服务默认关闭来源读取。启用时给 `waterd` 单独提供 `WATER_EVOLUTION_DSN`，使用只能读取授权视图的独立账号。另把以下 YAML 文本作为 `WATER_EVOLUTION_SOURCE` 的值。示例客户端需在 `WATER_CLIENTS` 中配置 `name=reader`、`scope=demo` 和 `evolution=true`。替换为实际发布 UUID，发布定义的身份字段必须与 `keys` 相符。

```yaml
client: reader
publication: b32c2e9d-aed0-4cb3-aef5-c67e86d3e824
version: v1
keys: {sku: sku}
binding:
  dataset: changes
  project_id: demo
  schema: reporting
  relation: listing_log
  project_column: project
  time_us_column: visible
  columns: {id: id, revision: rev, occurred_at_us: happened, from: prior, to: next_state}
```

- 每个服务进程当前支持一个绑定。切换来源或更改映射时更新 `version`，保留旧配置用于重放。配置摘要参与数据版本计算，不包含连接串。
- `time_us_column` 对应首次可见时刻。时间都用有符号 Unix 微秒。先取截止时刻及之前可见的修订，保留可见时刻缺失的行用于报错。按 ID 选版后才筛发生窗口。来源提供撤回时须映射布尔列 `retracted`，同刻顺序依据须成对映射 `order_scope` 和 `position`。
- 混用来源与自带变化返回 400，绑定不匹配返回 403。来源无可见证据返回 422 和 `missing_source_evidence`，不能由空查询推断状态保持不变。单对象单次读取最多 10,000 行，含旧修订和重投。超限或读取失败返回 503，同步兼容调用超过 50 秒执行预算返回 504，均不返回部分轨迹。

<a id="listing-example"></a>

### 同一商品两次都在售，期间发生了什么

以下是商品 `SKU-17` 的两组独立合成样例。时间为 2026 年 1 月 1 日 UTC，`listed` 表示在售，`unlisted` 表示下架。

**只有两次快照。** 把[两次在售观测](../../testdata/lifecycle/listing-snapshots.json)交给 `POST /v1/timeline`。10:00 和 10:40 都观察到在售，返回的 IDs 按发生时间排列为 `check-0`、`check-40`。快照不能确定上下架时间，也不能证明连续在售 40 分钟。轮次边界的零时间表示未知。不要把两条快照改写成 `changes: []`，那会额外声称已经确认期间无变化。

**有明确的上下架记录。** 把[两条状态变化](../../testdata/lifecycle/listing-changes.json)交给 `POST /v1/tasks/evolution`。调用方确认 10:00 前在售。下架发生在 10:10，10:11 可见。重新上架发生在 10:30，10:45 可见。计算窗口固定为 [10:00, 10:41)，请求故意先传重新上架。

| 可知截止或缺失条件 | 可复核的结果 |
| --- | --- |
| 10:44:59.999999 | 只有 `unlist`，按当时可见记录算出的终态为下架 |
| 10:45:00 | 按 `unlist → relist` 执行，终态为在售。两次变化都保留 |
| 交换输入次序，分别重复两个截止 | 各自响应与交换前一致 |
| 10:45:00，仅保留重新上架，初态仍为在售 | HTTP 422，`broken_chain` 指向 `relist`，不补造下架步骤 |

在 Water 根目录运行 `go test -count=1 -v ./internal/transport -run '^TestListing(Snapshots|Changes)$'`。测试使用内存 HTTP 请求，经过鉴权与实际路由。样例不连接商城数据库，不推断上下架原因。

### PG 轨迹的起点与覆盖

在已有 PG 演化来源 YAML 的根级添加可选字段 `coverage_relation`，与 `client`、`publication`、`version` 同级。两张表使用同一 schema、项目列和对象键物理列，并由同一 PG 角色只读访问。覆盖表额外提供以下列。

| 字段 | 含义 |
| --- | --- |
| `window_start_us`、`window_end_us` | 覆盖声明对应的准确窗口，两端为 Unix 微秒整数 |
| `available_at_us` | 声明首次可用于查询的时刻，Unix 微秒整数，必填。缺失时无法判定先后，该项目、对象和窗口在所有截止下均拒绝还原。项目、对象、窗口及可知时间组合应唯一 |
| `initial_state` | 窗口开始前的状态，须匹配已发布定义 |
| `complete` | 业务来源对窗口内变化覆盖完整性的声明 |
| `evidence_ref` | 业务来源提供的非空证据引用 |

开启该配置后可省略请求的 `initial_state`，由覆盖声明给出。若请求仍携带起点，必须与来源一致。Water 读取在 `as_of_us` 已可见的最新覆盖声明，并用同一只读快照读取变化。旧式来源及内联变化仍须提供请求起点。给定完整覆盖时，`closed_intervals` 只包含已确认的闭合区间，单位为微秒。`coverage.evidence_ref` 可用于追查覆盖依据。窗口已开始前进入起始状态、窗口内尚未见结束、覆盖有缺口等情况均可能没有闭合耗时。

覆盖表的最新可见声明必须唯一。`initial_state` 和 `evidence_ref` 不能为 NULL、空串或纯空白，`complete` 必须为非空布尔值。显式 `false` 允许查看已确认变化，但没有完整耗时。缺失或矛盾的证据不能用较早的完整声明替代。

| 轨迹任务的 `problem.code` | 处理方式 |
| --- | --- |
| `missing_initial_evidence` | 未找到该窗口在指定截止前的起点声明，检查对象键、窗口与可知截止 |
| `missing_or_conflicting_initial_evidence` | 核对声明起点、请求起点与已发布的状态定义 |
| `invalid_track_coverage` | 先检查同一项目、对象和窗口下是否有 `available_at_us` 为 NULL 的声明，再核对最新声明的必填值及可见时刻是否并列 |
| `history_limit_exceeded` | 单对象可见来源行超过 10,000，含旧修订和重投。先检查来源视图与重复投递。页面减小页长不会减少轨迹读取行数 |
| `source_unavailable` | 检查来源可用性与读取权限 |

同步调用遇到无效声明或超过读取上限仍返回 HTTP 503，错误消息带对应原因。异步任务进入 `failed` 后读取 `problem.code`。这两类错误都不返回部分轨迹。

Console 接入复用 `POST /v1/tasks/evolution`、`GET /v1/runs/{run_id}` 和 `POST /v1/runs/{run_id}/cancel`。本地 Console 转发配置可随原有 `WATER_LOCAL_PORT`、`WATER_LOCAL_PROJECT`、`WATER_LOCAL_TOKEN` 加入 `WATER_LOCAL_EVOLUTION_TOKEN`。令牌对应账号需有同一范围内的演化权限，保持在服务端。

### 演化结果的追溯信息

成功响应增加 `provenance`。文档样例使用授权范围 `fixed`。不同空间的相同样本会有不同数据摘要。

| 字段 | 对照依据 |
| --- | --- |
| data_version | 授权范围、对象索引、轴和截止时可见的全部修订。按 ID、修订号排序，合并相同投递，保留被替代与撤回的修订 |
| rule_version | 选版规则标识、发布 UUID（内联定义为空）和解析后的语义定义的摘要 |
| algorithm_version | Water 演化适配规则版本和实际链接的 Yi 版本及模块校验和。缺少构建信息或替换依赖时标记 yi@unknown |
| input_digest | 数据版本、规则版本、起始状态、窗口起止和截止时间的摘要 |
| result_digest | 排除 provenance 后的完整结果摘要，包含应用顺序和排除项 |

摘要按当前 Go 类型经 encoding/json.Marshal 编码后取 SHA-256，格式为 sha256 加冒号和小写十六进制。字段顺序与编码约定属于版本合同。规则或算法变化需更新对应标识。结果摘要相同仍要分别核对输入和版本。留存方应一并保存获授权的输入、定义与构建产物标识，摘要不能还原原始记录。

<a id="evolution-replay"></a>

### 调用方留存和重放

[PowerShell 7.2 工具](../../scripts/replay-evolution.ps1) 访问本机 127.0.0.1 的 Water 服务，默认端口 8096，可传 `-Port`。通过受保护的环境变量 WATER_TOKEN 提供演化权限。每次重放仍然要通过服务端授权。不要把令牌写到输入文件里。

留存文件包含**原始请求全文**及成功响应，可能包括截止后才可见的记录。Base64 无加密作用。只在获准保存整份输入时使用，输出到已限制访问的目录。内联定义随请求保存。使用 publication 时还需保留原范围下的发布记录和定义库备份，工具不会导出目录。

```powershell
# $manifestPath 指向当前部署的 release-manifest/1 文件，$snapshotPath 指向新文件。
$build = (Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json).sha256
$proof = ./scripts/replay-evolution.ps1 -BuildSha256 $build -Snapshot $snapshotPath -RequestFile testdata/lifecycle/evolution.json
# 将 $proof 独立保存到可信记录，复核时读取原值。
./scripts/replay-evolution.ps1 -BuildSha256 $build -Snapshot $snapshotPath -ExpectedSha256 $proof
```

原文件存在时拒绝写入。复核先校验留存文件和声明的构建摘要，再重发原始请求，逐项比较五个追溯字段和完整响应文本。构建摘要由操作方提供，需另行核实服务确实运行对应产物。程序不会自动切换版本或执行快照中的文件。请保留原构建产物及发布清单。运行 `pwsh -NoProfile -File scripts/test-evolution-replay.ps1` 可用本地合成样例验证。

<a id="project-isolation"></a>

## 项目隔离配置

1. **共享来源。** 发布声明的 `fields.project_id` 指向真实项目字段。PG 以项目 ID 等值过滤，可通过只读视图将业务代码转换为 Infra ID。ES 在查询过滤器中限制项目并复核每条命中记录，游标不能跨项目使用。
2. **ES 服务名映射。** 同一个索引的资源登记使用相同的 `project_field`。例如项目 P 在 `WATER_ES_SOURCES` 的登记项中增加 `"project_field":"service.name","project_value":"svc-p"`，项目 Q 用 `svc-q`。两份发布声明都写 `"fields":{"project_id":"service.name", ...}`。省略取值时使用项目 ID。只有字段能精确匹配且取值唯一对应项目时才采用服务名。同一个共享索引的 `project_field` 登记不一致时，整个索引无法使用。字段一致但取值冲突时，只拒绝涉及冲突值的登记。读取受影响的数据集、发布或回退至包含该映射的版本均返回 422 和 `missing or ambiguous project mapping`。其他索引仍可独立读取。应改用独立的项目字段。修改映射时使用新资源版本，保留历史登记。
3. **独占来源。** 在对应的 `WATER_PG_SOURCES` 或 `WATER_ES_SOURCES` 登记项增加 `"dedicated":true`，发布绑定中的 `fields.project_id` 填字面量 `"$scope"`，其余时间、对象和记录键按原约定映射。该标记只代表资源归属，不能用作物理字段。不得与 ES 的项目字段或取值配置混用。PG 进度表和历史汇总表仍保留项目列。
4. **部署核对。** 同一 PG 连接下按 schema 和 relation 判定同一资源，ES 按地址和索引名判定。独占资源被重复分配给不同项目或同时标为共享时拒绝启动。服务无法识别不同 URL、索引别名或视图是否指向相同底层数据，登记前核对数据范围与只读凭据。
5. **目录冲突。** 统计、趋势、明细和 SQL 模板筛选中的 `module_id` 和 `endpoint_id` 使用 Water 目录编号。不筛选时省略对应键。填写时使用 `1` 至 `9223372036854775807` 的十进制字符串，例如 `"101"`。空串、`null`、前导零及带符号的编号返回 400。记录不存在、跨项目或父子关系不符返回 404，禁止将其解释为业务统计为零。以上情况均在调用 Infra 和读取业务来源前终止。


<a id="property-history"></a>
### 属性历史与来源冲突

`POST /v1/queries/property-history` 需要查询凭据。请求与返回见 [OpenAPI](openapi.json) 中的 PropertyHistoryRequest、PropertyHistoryResponse。调用方提交一个对象、一项属性声明、两个时间和记录数组。只对本次输入计算，返回 `origin=caller`。不读取项目服务，不主动保存输入。工作台打开「对象快照 → 属性历史试算」载入示例，或执行以下命令。

```powershell
Get-Content -Raw testdata/lifecycle/property-history.json | go run ./cmd/water query --mode property-history
```

1. [输入示例](../../testdata/lifecycle/property-history.json) 中所有记录属于同一 subject。复合键按声明顺序填写。属性声明采用 Name、Type、Mutability，记录的 text 是该类型与单位下的原文。最多 5000 条，单值最多 4096 字节，仍受 HTTP 总体大小限制。每条记录在 text、`null:true`、`retracted:true` 中选一项。仅 mutable 的非空变化可标 `change:true`。显式空值请传 `"null":true` 并省略 `text`。`text`、`null`、`change`、`retracted` 传 JSON 空值 `null` 均返回 400。
2. 时间都是 Unix 微秒。先保留 available_at_us 不晚于 as_of_us 的最高可见修订，再排除撤回和 occurred_at_us 晚于 at_us 的记录。示例在截止 30 时两来源冲突，截止 35 时更正生效，值为 waiting。原始输入的旧版可供调用方独立留存，响应只含选中记录。
3. 每个来源取最近时点的全部依据。同刻异值也构成冲突。标识符按原文比较，普通数值和时间点按值比较，入选记录保留原文。可选 authority 指定裁决来源，其有唯一值时仍保留 conflict 和双方依据。显式空值用 explicit_null 区分。可选声明 `authority`、`property.Mutability`、`property.Type.Identifier` 和 `property.Type.Unit` 不使用时可省略，显式传 JSON 空值返回 400。指定 `authority` 时与记录的 `source` 使用相同格式，长度为 1 至 256 字节，首尾不得有空白。confirmed_changes 只统计已确认变化，未知时为 null。fixed_conflict 只对固定属性有有效值时给出判断。

### 已发布成员查询的关系方向

可在 HTTP 绑定的 member_sum 增加以下 routing 字段。这里用单键成员、组和两条方向举例。

```json
{
  "member": "entry", "group": "group",
  "edges": [
    {"from":"entry","to":"group","forward":"owner","inverse":"owned"},
    {"from":"entry","to":"group","forward":"viewer","inverse":"viewed"}
  ],
  "paths":[["owner"],["viewer"]]
}
```

先校验方向、连通性和终点，再连同绑定发布。每条路径最多 16 步，每个绑定最多 64 条边、32 条候选路径。一条候选自动采用。多条未选时先返回 HTTP 409 和 `code=path_required`、choices、binding_digest，尚未请求来源。工作台选择路径后重新查询。CLI 在原有四个参数之外传 `"relationship_path":["viewer"]`。未选路径时省略该字段。显式传入 `null`、空数组、超过 16 步或方向名不符合 `^[A-Za-z0-9._-]{1,128}$` 返回 400。格式合法但未绑定或逆向误用返回 422。

来源按顺序接收重复的 direction 参数，负责按指定路径生成成员快照，并在快照顶层回显完整 relationship_path。丢失或次序不符返回 502。Water 成功响应同时带路径和绑定摘要。未声明 routing 的旧绑定保持原行为。这里没有跨源自动 JOIN。
