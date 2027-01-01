# 调用方配置与代码生成

[接入指南](README.md) · [字段字典](models.md) · [OpenAPI](openapi.json)

## 接入流程

1. 由服务管理员固定发布范围和操作权限。本机进程共享权限。
2. 调用方配置 WATER_BASE_URL，例如 http://127.0.0.1:8096。跨机器访问经完成调用方鉴权的 HTTPS 网关。
3. 访问 GET /docs 查看本机内置 Swagger UI，试调已关闭。GET /openapi.json 返回此次构建的契约。两个入口均免鉴权，必要时在网关限制可访问范围。不要在页面输入密钥。
4. 下载并固定契约版本。由消费方选择生成器，生成代码保留在消费方。升级时用接入指南中的样例验证字段大小写、时间和空值。
5. 按 HTTP 状态判断成败。内联查询使用调用方提交的观测。发布查询按服务端登记的绑定读取数据。

### 项目定位失败

配置 `WATER_INFRA_URL` 后，凭据范围先于项目登记检查。目录列表、单条目录记录、耗时发布列表、耗时与 PG 模板试算，以及按定义或发布读取业务数据时，每次有效请求核对一次项目登记。项目不存在返回 404（`project not found`），登记服务异常或身份不符返回 503（`project lookup unavailable`）。两者都停止读取，不切换项目或来源。未配置 Infra 的独立读取保留原项目范围和绑定校验，无法感知 Infra 撤销。

CLI 失败时退出码为 1，诊断写入标准错误，标准输出为空。工作台耗时查询清除旧结果，分别提示项目未登记或暂时无法核对登记。

## CASE-WATER-0001 Water 入站令牌与项目范围耦合

**排查顺序**　先问请求有没有到达 Water。若 Infra 在依赖排序后就返回 dependency_go_module_unapproved，连进程都未发布，查 Yi 消费授权（CASE-INFRA-0225）。若旧版控制端在启动前报告凭据缺项，核对运行版本及准入规则（CASE-INFRA-0236）。只有请求到达监听端口后，才检查应用对调用方的处理。这里是代码路径对照，没有采集生产请求日志。

**如何区分身份与范围**　固定同一实例、同一种只读操作和同一份数据，先从回环地址访问获准项目且不传旧令牌，再只改变项目路径。前者通过、后者拒绝，说明当前接口允许本机访问且范围约束仍在。若两者均通过，先检查请求是否实际走了同一条受限路由，再核对 WATER_SCOPE 和来源绑定。仅看到 /readyz 返回 200 无法判断业务请求是否隔离。

**重放验证的边界**　对演化任务还要比较原操作键和任务归属。即使查询可用，也要确认重试不会创建第二个任务，其他范围无法读取或取消原任务。单实例多项目见 [验收记录](../TODO.md#单个-water-实例支持多个项目)，不能依赖调用方自行填写项目头实现隔离。

原先只配置数据库和项目范围时，服务与部署预检都会要求额外的客户端凭据。现由本机实例固定身份和权限，保留项目范围校验。迁移时先核对原调用方的权限和历史来源绑定，移除旧的入站凭据配置，避免将不同调用方的写权限合并到同一个端口。

验收覆盖无令牌查询、禁止越权、拒绝非回环监听和演化任务重放，分别见 `TestAccess`、`TestWaterLocalAccess` 和 `scripts/test-evolution-replay.ps1`。部署预检见 Infra 的 `TestEnvironmentAdmission`。

## Water 服务端配置

Water 自行读取内置 application.yml。站点 YAML 可通过 WATER_CONFIG 的绝对路径指定，环境变量优先。WATER_DSN 通过受保护的站点配置或运行环境提供。来源清单字段沿用 JSON 字符串。Water 项目自行准备、加载和校验站点配置。Infra 提供项目登记 HTTP 接口，负责通用发布和就绪检查。

### 站点配置分文件

Water 发布制品内置项目维护的 [application.yml](../../cmd/waterd/application.yml) 和 [sources.yml](../../cmd/waterd/sources.yml)，随 waterd 一起交付。默认库地址为 node2，库和账号分别为 water、water_app。标准部署直接运行制品，准备数据库账号和凭据即可启动，无需额外复制 YAML 或事先选择项目。通过受保护的运行环境提供 PGPASSWORD，或用 WATER_DSN 完整覆盖连接配置。项目来源文件当前为空。

可选站点覆盖的主 YAML 放监听地址、Water 自身数据库及操作权限。需要外部来源时填 `sources_file: sources.local.yml`，相对路径以站点主文件所在目录为基准。来源 YAML 只放 HTTP、ES、分析 PG、演化 PG、MCP 的连接和来源注册。参照[来源 YAML 示例](../../configs/sources.example.yml)。来源文件在实际使用来源时读取并缓存，变更后重启生效。环境变量优先于来源 YAML，来源 YAML 优先于主 YAML 中同名外部来源字段。旧站点可继续单文件。页面保存的业务配置仍单独写 Water 数据库。

### 默认 HTTP 入口

Water 默认监听 127.0.0.1:8096。页面按需查询 Infra 登记，在项目相关请求路径里传项目 ID。无项目请求继续使用自己的接口和已保存配置。内置配置开启查询、时间线、目录管理和演化。受限部署可以覆盖 WATER_PERMISSIONS。

### 兼容固定项目入口

配置 WATER_SCOPE，决定项目路径与发布读取范围，不能由请求覆盖。服务只绑定回环 IP，同一实例的请求共享身份 default、任务记录和配额。旧多客户端部署应按独立身份拆分实例，网关负责认证、路由和访问控制。

### 多项目私有入口（兼容模式）

在 Linux 上移除 scope 和 WATER_SCOPE，设置以下站点配置。infra_url 替换为实际 Infra 地址，数据库配置单独提供。

```yaml
gateway_socket: /run/water/gateway.sock
infra_url: http://127.0.0.1:8080
permissions: '{"queries":true,"timeline":true}'
```

1. 由服务管理器准备同一服务账号拥有的 0700 目录。仅 Water 与受信的会话网关使用该账号。WATER_GATEWAY_SOCKET 与 WATER_SCOPE 互斥。回环 TCP 只供 GET /readyz 探活。异常停机遗留套接字时，先查明所属进程，确认无监听后再清理。
2. Console 服务端挂载 waterGateway，使用 socketPath。每次从已认证会话取调用方、当前获准项目和操作。丢弃浏览器的身份头和 Cookie，发往私有入口的示例为 X-Water-Project: mall、X-Water-Principal: alice、X-Water-Operations: query。操作从 query、timeline、directory、evolution 中选，以逗号分隔，受 Water 权限上限和网关路由白名单共同限制。无项目路径也必须提供项目。静态站点自身不能证明会话身份。
3. Water 核对路径和授权，按请求读取 Infra 登记。新项目可复用已配置的来源，新增物理来源清单仍需重载启动配置。任务按调用方与项目隔离，排队后派发时重新确认登记。历史来源只允许配置中的身份和项目。
4. 切换前留存原范围、授权、绑定和必要的结果，停止接单并等任务结束。复用原数据库，按项目核对发布和来源。回退时移除 gateway_socket 及对应环境变量，恢复原 scope 和单项目网关后重启，复查其他项目被拒绝。内存任务不会随重启迁移。

### 操作权限

可选的 WATER_PERMISSIONS 为 JSON 对象。未提供覆盖时使用内置的四项权限。显式设置为空字符串时使用代码中仅开启 queries 和 timeline 的回退值。显式配置时只开启列出的 true 项，至少开启一项。例如只允许查询时填写 `{"queries":true}`。

- queries 允许查询。
- timeline 允许时间线。
- directory 允许目录操作，包括修改和发布，仅对受信任的管理入口开放。
- evolution 允许提交、读取和取消演化任务。单项目模式外部历史来源的 client 必须为 default，scope 必须与 WATER_SCOPE 一致。

## Water CLI

在 Water 根目录执行 `go run ./cmd/water --help` 查看命令。CLI 从内嵌 OpenAPI 解析操作、HTTP 方法和路径。设好 `WATER_BASE_URL`。CLI 允许 HTTPS 和回环 HTTP，禁止重定向。CLI 的 HTTP 等待上限为 70 秒。普通业务查询共享 50 秒执行预算，waterd 写响应上限 65 秒。本地工作台代理的上游等待上限为 70 秒。生产代理另行配置。异步演化受理后按任务时限执行，关闭提交或轮询连接不会自动取消任务。

```powershell
$env:WATER_BASE_URL = 'http://127.0.0.1:8096'
$OutputEncoding = [Text.UTF8Encoding]::new($false)
go run ./cmd/water contract
Get-Content -Raw testdata/lifecycle/facts-request.json | go run ./cmd/water query
Get-Content -Raw testdata/lifecycle/request.json | go run ./cmd/water query --mode timeline
Get-Content -Raw -Encoding utf8 testdata/lifecycle/member-sum.json | go run ./cmd/water query --mode member-sum
```

普通请求体从标准输入读取一份最多 1 MiB 的 UTF-8 JSON 对象。批量导入先按下文解析 OpenAPI 文档，再检查转换后的请求体大小。成功时标准输出保留服务端 JSON。CLI 按内置契约核对操作的成功状态码和 application/json 媒体类型。普通成功响应最多 64 MiB，完整读到单个合法的 UTF-8 JSON 对象后，按内置 OpenAPI 核对顶层必填字段及其 JSON 类型。允许为空的值仍须保留字段。分析响应须匹配一个分支。通过后按原字节输出，不重排字段，不把大整数转换为浮点数。嵌套业务规则和证据另由服务端及独立复核器核对。异步回执和任务状态另按下文限制。响应中断、超时或格式不符时不输出残缺正文，也不自动重发。HTTP 状态与 `X-Request-ID` 写入标准错误，失败时退出非零。业务请求设置 `Accept: application/json`，处理器拒绝请求时返回 `code`、`message` 和 `status`。发布和回退请求体的 `request_id` 由调用方提供，用于关联审计记录，与每次请求的追踪 ID 独立。响应丢失时先核对发布历史，重复提交可能因预期发布 ID 已变化而返回 409。

- `catalog PROJECT [BEFORE] [--limit N]` 列出耗时发布，每次读取一页。默认 30 条，页长可选 1 至 100。下一页使用上页的 `next_before`，缺少该字段时停止。项目查询需匹配 scope 并具备 queries。配置管理需 directory，试算需两者同时开启。
- `model preview-observations PROJECT CODE DATASET` 从标准输入读取[单数据集试读请求](README.md#draft-observations)。先用 `model show` 取得已保存的修订号。响应只含一页样本，检查 `truncated` 和 `page.coverage` 后再解释结果。
- `model show PROJECT CODE` 读取草稿，`model import PROJECT CODE` 提交保存请求，`model preview PROJECT CODE` 提交耗时试算请求，`model publish PROJECT DEFINITION_ID` 提交含修订号和幂等键的发布请求。输入模型见 [OpenAPI](openapi.json)。
- `query --mode published-member-sum PROJECT PUBLICATION DATASET` 使用[已发布的成员求和声明](README.md#published-member-sum)，请求仅传组编号和三个时点，凭据需要该项目的 queries 权限。
- `query --mode member-sum` 使用[调用方提供的成员关系和固定时点取值](README.md#member-sum)，只需要查询权限。更改成员时点时保留样本与可知截止。
- `query --mode elapsed PROJECT PUBLICATION` 读取耗时。将模式改为 `snapshot` 或 `observations` 时在发布 ID 后追加数据集。请求体按各自操作提供。
- 使用 `query --mode snapshot PROJECT PUBLICATION DATASET` 回看时可提交 `{"object_id":"X","at_us":36000000000,"as_of_us":36300000000}`。省略两个时间字段读取最新可见状态，不能使用 `null` 代替省略。详情与原始观测对账时沿用响应的可知截止，核对同一发布、数据集、绑定编号和摘要。参见[对象快照](README.md#对象快照)。
- `analyze PROJECT DEFINITION_ID DATASET` 提交[业务日趋势请求](README.md#按业务日对比请求数)。
- `run start KEY` 提交演化任务并指定异步模式。CLI 只接受 HTTP 202 和仅含 `run_id` 的 JSON 回执。与工作台一致，编号为 1 至 128 个英文字母、数字、下划线或连字符。CLI 最多接受 4 KiB 的回执。遇到同步 200 或无效回执时以非零状态退出，标准输出为空，不自动重发。重试同一请求时复用同一幂等键。用返回的 ID 执行 `run show ID` 或 `run cancel ID`。任务失败时核对 [PG 轨迹的起点与覆盖](README.md#pg-轨迹的起点与覆盖)中的 `problem.code`。仅在 `coverage.complete` 为真时使用返回的 `closed_intervals`，缺少闭合区间时无法确认完整耗时。
- `run show ID` 与 `run cancel ID` 仅接受 HTTP 200。CLI 在输出前核对任务编号、状态及对应字段，拒绝各层对象中的重复键。响应上限为服务端 2 MiB 任务载荷另加 4 KiB 外层字段。失败任务必须带 `problem.code`，成功任务必须带结果，其余状态不带两者。取消请求可能读到已完成的原结果。CLI 检查演化结果中的算法版本和四项摘要格式、参与变化的时间边界、排除原因及覆盖声明。部分覆盖时允许返回已确认的变化，禁止附带闭合耗时。检查不含原始输入重放或摘要重算。无效响应不写标准输出，保留原 ID 重读，勿重新提交。

### 检查来源能力

两个命令从标准输入读取 JSON，路径与权限见[能力检查合同](README.md#source-capabilities)。执行时使用已有的项目凭据配置。以下为 PowerShell 示例。

```powershell
'{"http":[{"dataset":"payment","service":"mall","contract":"v1","path":"/payment"}]}' | water model capabilities P
'{"datasets":["payment"]}' | water model published-capabilities P $publication
```

候选编辑按当前输入检查。查询旧发布时核对返回的绑定与摘要，按 `items[].operations.elapsed` 判断该侧能否提供耗时观测。重新配置服务后应重新请求。能力可用不保证当前窗口有记录或覆盖完整。

### 按定义查询耗时与指定发布复查

先用 `catalog` 找到度量。每行的 `definition_id` 指向定义，`publication_id` 指向一次发布。一个定义可以有多条发布记录。示例使用列表第一条记录的定义，请将 demo 换成已登记的项目 ID，按实际需要选择定义编码。

```powershell
$project = 'demo'
$raw = go run ./cmd/water catalog $project --limit 10
if ($LASTEXITCODE) { throw '读取耗时发布失败' }
$page = $raw | ConvertFrom-Json
if (-not $page.items.Count) { throw '没有耗时发布' }
if ($page.next_before) {
    go run ./cmd/water catalog $project $page.next_before --limit 10
    if ($LASTEXITCODE) { throw '读取下一页失败' }
}
$definition = $page.items[0].definition_id
$body = @{ object_id = 'ORD-10482'; start_us = 1796090400000000; end_us = 1796097600000000; as_of_us = 1796097600000000 } | ConvertTo-Json -Compress
$rawResult = $body | go run ./cmd/water query --mode current-elapsed $project $definition
if ($LASTEXITCODE) { throw '读取生效版失败' }
$result = $rawResult | ConvertFrom-Json
$body | go run ./cmd/water query --mode elapsed $project $result.publication_id
if ($LASTEXITCODE) { throw '按发布复查失败' }
```

`current-elapsed` 每次请求重新解析生效发布。没有生效发布时返回 404。即使目录里还有旧发布，也不会自动改查历史版本。工作台「对象与度量」默认保留“指定发布版本”，切换到“按定义查生效版”后按定义编号选择。留存与翻页使用结果的实际发布 ID，复查时还需要原对象、时间窗口、可知截止和当时的输入依据。指定发布固定了配置，来源补录或修订仍可能影响复查。

### 按定义查观测

`query --mode current-observations PROJECT DEFINITION DATASET` 读取当前发布绑定的 HTTP 或 ES 明细，要求项目的查询凭据。示例中的定义 ID、项目、对象、数据集请换成登记值。

```powershell
$definition = $env:WATER_DEFINITION_ID
$inputPage = @{ object_id = 'host-8'; day = '1970-01-05'; time_zone = 'UTC'; page_size = 20 }
$result = $inputPage | ConvertTo-Json -Compress | go run ./cmd/water query --mode current-observations demo $definition logs
if ($LASTEXITCODE) { throw '读取观测失败' }
$page = $result | ConvertFrom-Json
if ($page.page.next_cursor) {
    $inputPage.cursor = $page.page.next_cursor
    $inputPage | ConvertTo-Json -Compress | go run ./cmd/water query --mode current-observations demo $definition logs
}
```

默认续页只带回游标和原始条件。显式指定 `as_of_us` 时每页保持同一截止。需要指定发布时用 `query --mode observations PROJECT PUBLICATION DATASET`。具体时间和失效处理见[原始观测分页](README.md#原始观测分页)。

### 范围统计与事实下钻

三个模式复用已有[统计切片与事实分页](README.md#统计切片与事实分页)契约。CLI 将标准输入里的 JSON 交给 Water，统计和排序均由 PG 完成。

- `query --mode count PROJECT DEFINITION DATASET` 按当前生效的定义取全范围统计。省略模块和接口即查项目，添加 `module_id` 后查模块，再添加 `endpoint_id` 后查接口。
- `query --mode details PROJECT DEFINITION DATASET` 按当前生效的定义查一页统计事实。先检查汇总的 `details_supported`，再传 `page` 和 `page_size`。页码从 1 开始，页长 1 至 200。按 `has_more` 决定是否继续翻页。比较相邻页的 `start_us` 和 `end_us`，实际窗口改变时从第一页开始。保留本次响应的 `as_of_us` 用于独立复查，普通翻页仍按原请求条件查询。
- `query --mode published-count PROJECT PUBLICATION DATASET` 按指定发布复查统计。发布 ID 固定定义与绑定。要复查相同可见范围，还应使用首次返回的绝对窗口和可知截止。来源缺少历史修订时无法保证重建原数据。

下面示例沿用当前项目的凭据，需设置 `WATER_DEFINITION_ID`。项目、数据集、模块和接口编号请换成实际登记值。

```powershell
$definition = $env:WATER_DEFINITION_ID
$filter = @{ day = '2026-12-01'; time_zone = 'Asia/Shanghai'; module_id = '1'; endpoint_id = '101' }
$result = $filter | ConvertTo-Json -Compress | go run ./cmd/water query --mode count demo $definition requests
if ($LASTEXITCODE) { throw '范围统计失败' }
$summary = $result | ConvertFrom-Json
$window = @{ start_us = $summary.start_us; end_us = $summary.end_us; as_of_us = $summary.as_of_us; module_id = '1'; endpoint_id = '101' }
$window | ConvertTo-Json -Compress | go run ./cmd/water query --mode published-count demo $summary.publication_id requests
if ($summary.details_supported) {
    $page = $window + @{ page = 1; page_size = 50 }
    $page | ConvertTo-Json -Compress | go run ./cmd/water query --mode details demo $definition requests
}
```

使用 `count` 或 `published-count` 时，可只在汇总请求体添加 `"require_complete": true`。检查 `coverage.complete` 判断时间窗口，再看 `statistics.unknown` 和 `statistics.result_coverage` 核对结果覆盖。无请求时没有结果覆盖率，只有未知请求时覆盖率为零。两者都没有失败率。明细和趋势请沿用未添加该字段的窗口。

明细请求会重新解析发布。对账时先核对 `publication_id`、`start_us` 和 `end_us`。不同则重新查询。即使相同，分页和汇总的可知截止也可能不同。需按同一截止复查时用各自返回的绝对窗口与指定的 `as_of_us` 查询，不能把查询开始时间当作来源水位。返回模块层要移除 `endpoint_id` 和接口专用的 `min_duration_us`，返回项目层再移除 `module_id`。跨模块错配返回 404，页长越界返回 400。

按[指定结构时点重分组](README.md#fixed-assignment)时，保留原有事实窗口，用同一组微秒值查询汇总和明细。下面对应隔离测试的 UTC 1970-01-04，结构时点 10:03，可知截止 10:05。环境需具备对应的关系视图和已发布定义。

```powershell
$fixed = @{ day = '1970-01-04'; time_zone = 'UTC'; structure_at_us = 295380000000; as_of_us = 295500000000 }
$fixed | ConvertTo-Json -Compress | go run ./cmd/water query --mode count demo $definition requests
($fixed + @{ module_id = '2'; page = 1; page_size = 20 }) | ConvertTo-Json -Compress | go run ./cmd/water query --mode details demo $definition requests
```

将 `as_of_us` 改为 `295440000000` 可回看 10:04。工作台进入「PG 统计」，在「归属口径」选择「按指定结构时点重分组」，填写同一组时点再查询。切回「按事实原归属」后重新查询。比对时保留两次响应与各自的发布和绑定引用。

选择[按每条事实发生时的关系](README.md#event-assignment)时，只填可知截止。以下例子使用联调样本的业务日。将 `$project`、`$definition` 和 `$publication` 设为对应的项目、定义和发布编号，保持当前发布与复查发布一致。

```powershell
$eventQuery = @{ day = '1970-01-05'; time_zone = 'UTC'; assignment_at_event = $true; as_of_us = 381900000000 }
$eventQuery | ConvertTo-Json -Compress | go run ./cmd/water query --mode count $project $definition requests
$eventQuery | ConvertTo-Json -Compress | go run ./cmd/water query --mode published-count $project $publication requests
($eventQuery + @{ page = 1; page_size = 20 }) | ConvertTo-Json -Compress | go run ./cmd/water query --mode details $project $definition requests
```

[对比前一业务日](README.md#assignment-trend)时使用相同的归属参数。以下示例在两天都按事件发生时归属，筛选目标模块 1。

```powershell
($eventQuery + @{ module_id = '1' }) | ConvertTo-Json -Compress | go run ./cmd/water analyze $project $definition requests
```

读取 `analyze` 输出时先看两期 `version`、实际起止时间和 `coverage`，再看 `reason`。上期确认为零时只读 `delta`，任一期 `count` 为 `null` 时保留缺数。遇到 502 可检查[两日进度](README.md#按业务日对比请求数)是否存在同一时刻的多条最新声明，同时检查来源可用性。

### OpenAPI 接口批量登记

使用开启目录操作的实例。先在工作台选择 Infra 项目并创建模块，确认模块编号和有效时间。下面以项目 demo、模块 12、从 Unix 微秒 0 起生效为例。有限期模块须在开始时间后追加结束时间，区间左闭右开。

```powershell
$OutputEncoding = [Text.UTF8Encoding]::new($false)
$spec = Get-Content -Raw -Encoding utf8 ./service.yaml
$spec | go run ./cmd/water endpoints preview demo 12 0
# 核对 items、conflicts 和项目后执行
$spec | go run ./cmd/water endpoints import demo 12 0
```

CLI 从单份 OpenAPI 3 JSON 或 YAML 提取内联 paths 下的 HTTP 操作。版本字段须采用三段数字格式（如 `3.0.3`、`3.1.0`），不接受 `3.0` 或 `3.bad`。操作中即便 `$ref` 为空字符串或 null 也须先展开或移除。CLI 仅校验登记所需的文档子集。优先取 summary 为名称，其次为 operationId、方法加路径。保留 description。忽略 servers 和参数定义，不读取外部引用，不执行被登记的接口。路径或操作使用引用时请先展开。单份输入最多 8 MiB，提取后每批 1 至 500 项，请求体最多 1 MiB。批内重复操作直接拒绝。

两个命令都调用 `POST /v1/projects/{project}/modules/{module}/endpoint-imports`。预览使用 `apply=false`，显式提交使用 `apply=true`。例子如下。

```json
{"apply":false,"active_from_us":0,"items":[{"name":"查看记录","description":"按编号读取","method":"GET","path":"/records/{id}"}]}
```

- 同一模块内，生效区间有交集、方法相同、路径相同的操作标为 conflict。路径参数改名仍算同一路径。返回最早的冲突编号。同名、不同方法或相邻有效期可独立登记。
- 预览返回 new 或 conflict，仅读取目录。提交时重新检查，发现任何冲突返回 HTTP 409，整批不写入。此时请重新预览查看完整清单。成功返回 created 和服务端生成的字符串编号。重复提交不会更新旧接口。该策略仅用于批量登记。直接调用批量登记 API 时，省略 `apply` 表示预览，省略 `active_to_us` 表示无结束时间。这两个字段显式传 `null` 返回 400。

### PG 模板结果

`template generate PROJECT` 和 `template preview PROJECT` 使用项目目录凭据生成或试算 [PG 明细模板](README.md#postgresql-明细模板)。预览限第 1 页、1 至 20 条。保存并发布确认稿后，用查询凭据执行 `query --mode sql-results PROJECT DEFINITION DATASET`。请求只提交参数，服务端解析当前发布与绑定。普通查询不接收 SQL 或绑定内容。

以下命令使用联调样本，定义 ID 取自保存回执。实际调用请使用已发布模板的项目与数据集。

```powershell
$definition = $env:WATER_DEFINITION_ID
$window = @{ start_us = 86400000000; end_us = 172800000000; as_of_us = 172800000000; page = 1; page_size = 20 }
$window | ConvertTo-Json -Compress | go run ./cmd/water query --mode sql-results demo $definition rows
```

按 `fields` 的顺序解读每一行 `rows`。核对 `publication_id` 和 `dataset`。过滤参数使用字符串字典，键与模板声明完全一致。每次翻页重新解析定义，指定 `as_of_us` 只固定可见截止。

### 耗时单位与历史证据

OpenAPI 1.9.0 新增可选的错误详情 `drift` 和统计明细 `outcome_raw`。重新生成客户端后，可按[字段变化与未知结果](README.md#field-drift)展示受影响的字段和原始状态码。旧响应缺少这两个字段时沿用通用错误和结果分类。

从 OpenAPI 1.8.0 起，保存草稿时可以指定 `elapsed.unit`。取值为微秒 `us`、毫秒 `ms`、秒 `s`、分钟 `min`、小时 `h`。省略时按微秒处理。窗口和可知截止仍使用 Unix 微秒。

```json
{"elapsed":{"start_dataset":"payment","end_dataset":"receipt","unit":"min"}}
```

上例是草稿片段。预览按草稿修订取单位，查询按发布快照取单位。耗时 61 分钟时，精确值 `elapsed_us` 为 3660000000，`elapsed_unit` 为 `"min"`，`elapsed_value` 为字符串 `"61"`。换算值四舍五入到小数点后最多 12 位，去除末尾小数零。继续计算使用原始微秒。无法计算时两个数值均为 null，保留单位和原因。导入旧留存文件时，缺少这两个新增字段按原微秒值复核。

### 发布历史与回退

在工作台「语义配置」读取已发布定义，点击「查看发布差异与历史」。默认对照已保存草稿，选择历史发布后对照当时的来源与角色。查看或取消均不改变版本。回退需要确认。服务端会重新核对项目、定义、绑定摘要、来源登记、草稿修订和预期生效发布。

以下命令使用项目 ID、定义 UUID 和目标历史发布 UUID。先通过 `model show PROJECT CODE` 读取当前草稿。后续命令中的 DEFINITION 使用返回的 definition_id。

- `model history PROJECT DEFINITION [BEFORE]` 读取发布历史，默认每页 30 条。下一页传上页的 next_before。相同版本可有多条发布记录。
- `model inspect PROJECT DEFINITION PUBLICATION` 返回持久化声明、来源、版本 ID、修订和 `compatible`。配置 Infra 时核对项目身份，接口绑定另查分类，再校验当前资源登记及映射。不发起业务查询，也不保证来源在线。无法确认兼容时保留原配置，通过 `compatibility_issue` 说明原因。临时故障恢复后重新执行查看命令。
- `model rollback PROJECT DEFINITION` 从标准输入读取 JSON。target_publication 取自历史记录，expected_publication 取当前 active_publication，revision 取**当前草稿修订**。每次新操作指定独立 request_id。

```json
{
  "target_publication": "11111111-1111-4111-8111-111111111111",
  "expected_publication": "22222222-2222-4222-8222-222222222222",
  "revision": 3,
  "request_id": "review-restore-001"
}
```

上述命令分别使用 `/v1/projects/{project}/definitions/{definition}` 下的 `GET /history`、`GET /history/{publication}` 和 `POST /rollback`。成功返回 201、新 publication_id、复用的 version_id 和 active_revision。历史发布和当前草稿保留。目标与当前版本相同或修订落后时返回 409，需重读。旧绑定不兼容时返回 422。请求结果不明时先查历史再决定是否重试。

## Console 类型生成

在相邻的统一控制台仓库 `frontend` 目录运行 `yarn water:types`。需要 Bun 提供 bunx。脚本按操作抽取本仓库 OpenAPI 和引用模型，用 openapi-typescript 7.10.1 生成到 `src/features/water/generated`。执行 `yarn water:types --check` 核对生成结果，再运行 `yarn typecheck`。目前接入发布快照、耗时发布列表、按定义及按发布读取耗时、当前观测、PG 模板结果、业务日趋势、历史列表、版本详情与回退。运行时仍检查返回对象、时间和证据。

<a id="diagnose"></a>

## 命令行排查发布与观测

设置 `WATER_BASE_URL`。以下为 PowerShell 示例，文件内容与同一数据集的 `query --mode observations` 请求体一致。

```powershell
water model history PROJECT DEFINITION --request-id REQUEST_ID
Get-Content -Raw observation.json | water diagnose PROJECT PUBLICATION DATASET
```

历史筛选可在 `--request-id` 前传入上一页的游标。用[发布确认流程](README.md#release-recovery)核对结果。诊断依次请求就绪探针、发布能力和一页观测。项目、发布、绑定及摘要、数据集或对象不一致时停止。标准错误保留状态和追踪编号，标准输出只给核对摘要。`coverage_complete=false` 表示可读取但覆盖不完整。单页通过不能据此推断所有分页、其他数据集或其他操作可用。

## 生成与调用

以下命令在调用方仓库根目录运行，使用空的输出目录。PowerShell 先拉取契约。

```powershell
Invoke-WebRequest "$env:WATER_BASE_URL/openapi.json" -OutFile water.json
uvx --from openapi-python-client==0.27.1 openapi-python-client generate --path water.json --output-path water_client --meta none
bunx openapi-typescript@7.10.1 water.json -o water.d.ts
```

Python 生成客户端和模型，调用项目需安装 httpx、attrs 和 python-dateutil。示例使用 `sync_detailed` 获取状态与响应头。该版本生成器遇到同时声明纯文本和 JSON 的错误时可能将 `parsed` 解析成字符串。需要结构化错误时，先检查响应媒体类型，再读取 `content`。以下代码使用[观测请求](../../testdata/lifecycle/facts-request.json)，将样例复制到当前目录。

```python
import json
import os
from pathlib import Path
from water_client import Client
from water_client.api.default import query_observations
from water_client.models import ObservationRequest

body = ObservationRequest.from_dict(json.loads(Path("facts-request.json").read_text("utf-8")))
with Client(base_url=os.environ["WATER_BASE_URL"],
                         headers={"Accept": "application/json"}) as client:
    response = query_observations.sync_detailed(client=client, body=body)
    request_id = response.headers.get("X-Request-ID", "unknown")
    if response.status_code != 200:
        code = "unknown"
        if response.headers.get("content-type", "").split(";")[0] == "application/json":
            code = json.loads(response.content).get("code", "unknown")
        raise RuntimeError(f"Water HTTP {response.status_code} code={code} request_id={request_id}")
    print(request_id, response.parsed)
```

TypeScript 命令只生成类型。以下函数在服务端调用，base 为不含尾斜杠的地址。

```typescript
import type { components } from "./water";
type Models = components["schemas"];

export async function observe(base: string, body: Models["ObservationRequest"])
  : Promise<Models["ObservationResponse"]> {
  const result = await fetch(base + "/v1/queries", {
    method: "POST", signal: AbortSignal.timeout(5000),
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(body)
  });
  const requestId = result.headers.get("X-Request-ID") ?? "unknown";
  if (!result.ok) throw new Error("Water HTTP " + result.status + " request_id=" + requestId);
  return result.json();
}
```

生成工具不一定将 oneOf 等互斥条件落实到语言类型中。服务端仍会校验。其他语言可选择支持 OpenAPI 3.1 的生成器，当前仅验证上述两种生成方式。

## 契约维护

在 Water 仓库执行以下命令。最后一条使用先前发布的契约作为基线。

```powershell
uv run --no-project --with openapi-spec-validator==0.7.2 --with jsonschema==4.25.1 python scripts/check_contract.py
go test ./internal/transport
go run github.com/oasdiff/oasdiff@v1.11.7 breaking previous.json doc/external/openapi.json --fail-on ERR
```

CI 校验结构、请求和响应样例，并对有历史契约的基线检查破坏性差异。首次引入契约时没有可比较的历史版本。业务含义和时间规则的变化仍需人工复核。
