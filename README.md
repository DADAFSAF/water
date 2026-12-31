# 水 · Water

> 上善若水。水善利万物而不争。
> ——《道德经》第八章（节选）

Water 是用 Go 实现的通用语义与演化分析平台。它从有时间依据的观测中还原事物的变化，输出轨迹、度量、覆盖范围和证据。业务含义由外部声明，解释、评价、决策和操作留给消费方。

[实施方案与验收清单](doc/knowledge/业务语义与分析平台设计.md) · [设计对话原文](doc/records/水的设计与命名-对话原文.md) · [开发约定](AGENTS.md)

[第二次升级施工批次 U01～U07](doc/knowledge/业务语义与分析平台设计.md#upgrade-2-batches) · [设计决定与交付依赖](doc/docs/second-upgrade/README.md#upgrade-order) · [跨仓 TODO](doc/TODO.md)。U01 来源注册与旧绑定兼容已通过定向验证。[草稿单数据集试读](doc/external/README.md#draft-observations)支持 HTTP 与 CLI，命令为 `water model preview-observations PROJECT CODE DATASET`。[U02](doc/knowledge/业务语义与分析平台设计.md#upgrade-2-u02) 共用读取、来源能力检查和合同测试已通过离线定向验证，隔离 ES 实例的默认快照分页与兼容分页复验均通过。

[对外接入指南](doc/external/README.md) · [公共类型与字段字典](doc/external/models.md) · [OpenAPI 3.1](doc/external/openapi.json)

历史轨迹查询失败时，按[错误码与事件位置](doc/external/README.md#历史轨迹诊断)定位原始输入。CLI 在标准错误中输出请求编号和诊断。

当前契约版本见 [OpenAPI](doc/external/openapi.json) 的 `info.version`。支持[组合分析、共同覆盖与指标能力约束](doc/external/README.md#combined-analysis)。支持[可选状态轴、多状态演化和复合成员键](doc/external/README.md#state-identity)。HTTP 发布计划支持[两期口径转换、分组差额与条件分支](doc/external/README.md#published-change)。发布分析支持[PG 汇总与 ES 证据独立取数](doc/external/README.md#analysis-sources)，ES 默认使用索引快照续页。支持[复合身份与多级历史归属](doc/external/README.md#analysis-identity-path)。[发布分析](doc/external/README.md#published-analysis)通过只读 HTTP 来源执行时间筛选、度量、状态与关系回看。CLI 入口为 `water query --mode analysis PROJECT PUBLICATION DATASET`。同一 PG 绑定可维护默认模板和命名模板，耗时度量可从 HTTP 或 PG 读取观测。详见[模板和耗时接入约定](doc/external/README.md)。业务日请求数趋势在两期可比时返回半小时分段，尾段截止于共同覆盖终点。访问运行中服务的 `GET /openapi.json` 核对版本。Water 响应头 `X-Request-ID` 用于定位单次请求。接入方可按[生成说明](doc/external/clients.md#生成与调用)生成自己的客户端。

历史回看分别核对现场时点、可知截止和身份键序。发布分析遇到来源键序错误时拒绝该快照。分析报告与演化结果的返回证据和原输入分开保存于内存中，修改返回证据不影响原输入回放。详见[第一批复核与验收](doc/knowledge/业务语义与分析平台设计.md#historical-review)。

查看发布分析时，分别核对来源覆盖、有效样本、步骤可用性和派生资格。见[第三批计算与证据复核](doc/knowledge/业务语义与分析平台设计.md#calculation-review)及[响应字段约定](doc/external/README.md#result-semantics)。

周期查询只读取计划引用的口径。辅助状态来源异常时保留其余来源的证据和独立计数。见[第四批周期与辅助状态来源隔离](doc/knowledge/业务语义与分析平台设计.md#period-state-review)。

## 本机复验入口

- 属性历史与来源冲突、按发布选择成员路径见[外部契约](doc/external/README.md#property-history)。工作台入口在数据观察的对象快照。
- `powershell.exe -NoProfile -File scripts/test-catalog.ps1` 自动建临时 PG、执行备份恢复演练和集成测试。需要同一套 PostgreSQL 客户端及服务端工具。测试归档随临时目录清理。
- `Get-Content -Raw testdata/lifecycle/batch-review.json | go run ./cmd/water-verify-batch` 独立核对同批 PG 事实与 ES 记录。输入含合成样本，真实导出和归档放在仓库以外。详见[施工稿](doc/knowledge/业务语义与分析平台设计.md#batch-review)。

## 当前能运行什么

仓库处于内核和元数据存储的开发阶段。可直接运行 Go 测试和隔离 PostgreSQL 集成测试。已支持只读 HTTP 时间线查询。演化任务可选用[服务端绑定的 PostgreSQL 来源](doc/external/README.md#evolution-source)。[Water CLI](doc/external/clients.md#water-cli) 已接入[接口批量登记与冲突预览](doc/external/clients.md#openapi-接口批量登记)、定义、[发布历史与回退](doc/external/clients.md#发布历史与回退)、[范围统计与事实下钻](doc/external/clients.md#范围统计与事实下钻)、查询、分析与演化任务。标准 `waterd` 已编入固定版本的公共 Go MCP SDK。未配置 `WATER_MCP_SOURCES` 时保持关闭。[U04 只读观测与快照](doc/external/README.md#mcp-read)已通过离线定向验证，真实网关转发待验。使用 [Isolation 模式](scripts/water-mcp.ps1)可单独复核停用 MCP 和重新启用后各来源的读取结果。工作台的对象快照、[轨迹分页与覆盖缺口](doc/knowledge/业务语义与分析平台设计.md#m05-6)和原始观测已用样本通过本地验收，实际业务来源仍需联调。

工作台「对象与度量」支持[按定义查询生效版和按发布复查](doc/external/clients.md#按定义查询耗时与指定发布复查)。CLI 可通过 `catalog PROJECT [BEFORE] [--limit N]` 逐页查找定义与发布。每次按定义查询由 Water 选定本次生效发布，下载和复查使用结果中的发布 ID。

[对象快照](doc/external/README.md#对象快照)通过已发布的 HTTP 来源绑定读取最新状态，支持声明过历史能力的来源按现场时点和可知截止回看。工作台分别展示观测时间和记录可见时间，并核对快照与原始观测的来源绑定，详见[回看验收](doc/knowledge/业务语义与分析平台设计.md#m06-1)。事件轨迹与分页原始观测可以分别读取。工作台「PG 统计 → 按定义查观测」和 [CLI](doc/external/clients.md#按定义查观测) 可独立查询 HTTP 或 ES 明细。每页重新解析生效发布，历史证据按原发布复查。

例如，事件 A 在 10:00 可见，事件 B 在 10:40 发生、10:50 才可见。10:45 的查询只能返回 A。10:50 确认覆盖完整后，可以得到 2400 秒的间隔。重新查询 10:45 仍然只有 A。是否符合某项要求，由外部自行判断。

[商品在售样例](doc/external/README.md#listing-example)演示两次在售快照能说明什么，以及如何用明确的上下架记录复核中间过程。

[商品价格样例](doc/external/README.md#price-example)对照同一价格记录的迟到更正和两次独立调价，说明多档数值观测与二状态演化任务的边界。

[库存流水样例](doc/external/README.md#stock-example)说明怎样识别出库重投、迟到和更正，以及原有余额在哪一步无法继续接续。

[商品分类样例](doc/external/README.md#category-example)用同一商品对照两条归类证据和主分类迁移，验证撤回、迟到与历史回看。

[订单历史归属样例](doc/knowledge/业务语义与分析平台设计.md#order-attribution)与[多层归属样例](doc/knowledge/业务语义与分析平台设计.md#order-hierarchy)用 Go 和隔离 PostgreSQL 对照订单发生时间、关系有效期和可知截止，核对分类、事业部、集团逐层归属的依据。当前仅供测试复核。

[分类更正与报表影响](doc/knowledge/业务语义与分析平台设计.md#order-impact)对照四笔订单，区分金额变化、证据更新和不受影响的记录。

[统计切片与事实分页](doc/external/README.md#统计切片与事实分页)分别显示汇总与明细的实际窗口和可知截止。相对业务日跨零点时，工作台识别续页窗口变化并重读明细首页。

[耗时独立复核](doc/external/README.md#已发布耗时的只读验收命令)按手算清单检查微秒值、显示单位、来源记录和缺失原因。清单还可指定服务、契约、发布绑定 ID 和摘要，以及每条选中记录的模块和接口编号。运行 `go test -count=1 -v ./internal/acceptance` 复查反例，运行 `./scripts/test-catalog.ps1` 在临时 PG 验证[重复投递和分区变化](tests/integration/delivery_matrix_test.go)。普通查询不触发复核。

[字段变化与未知结果](doc/external/README.md#field-drift)说明如何保留 PG 原始状态码、区分结果覆盖率和时间窗口覆盖、按 `require_complete` 控制失败率输出，以及根据来源字段诊断修正绑定并重新发布。

[按发布查询成员汇总](doc/external/README.md#published-member-sum)从已登记的 HTTP 来源一次读取关系和单时点取值。选择「对象快照 → 按已发布来源汇总成员」，可复查实际发布、绑定摘要、关系修订与取值证据。

[成员汇总试算](doc/external/README.md#member-sum)在工作台「对象快照」、HTTP 和 CLI 中使用调用方提供的单时点取值及关系修订。可切换成员时点并复核入选依据与缺口。

[按指定结构时点重分组](doc/external/README.md#fixed-assignment)可在工作台、HTTP 和 CLI 中分别指定结构时点与可知截止，复核原接口、目标归属及关系修订。选择[按每条事实发生时的关系](doc/external/README.md#event-assignment)可观察同一窗口内换组前后的实际归属。默认查询继续按事实原归属统计。

[业务日趋势](doc/external/README.md#按业务日对比请求数)支持在同一统计切片下对比相邻业务日的请求数，显示实际参与计算的窗口、版本和覆盖依据。[归属口径](doc/external/README.md#assignment-trend)与统计页一致，目录子级有未归属记录时只列已确认数量。任一业务日的最新进度有多条并列声明时，趋势查询返回 502。排查时按项目、窗口和可知截止核对来源进度。

[分组与下钻](doc/external/README.md#请求数分组与下钻)沿用本次对比的可知截止。两期合并超过 200 组时保留总计，分组核对失败时工作台提示仍在展示上次结果。切回“不分组”直接使用本次总计。

[关联记录](doc/knowledge/业务语义与分析平台设计.md#related-evidence-check)沿用所选趋势窗口和可知截止。工作台可单独查询日志、发布和实验，分别查看缺失项和已取得的证据。[历史观测与当前目录](doc/knowledge/业务语义与分析平台设计.md#m05-4)分开展示，点击来源接口编号可在新标签页核对现名。

## 首版施工与已有实现

模块和接口目录迁移已接入初始化脚本，PostgreSQL 存储支持按项目登记、读取和改名。HTTP 目录已支持登记、分页查询、单条读取与改名，登记、改名和查询目录时校验 Infra 项目。配置 Infra 后，按项目取数前也核对登记，见[入口对账](doc/knowledge/业务语义与分析平台设计.md#44-入口对账)。来源绑定已可随定义发布并按历史发布读取。来源管理 HTTP 已支持保存草稿、发布和按发布读取绑定。已发布来源可以经过服务端地址登记主动读取单页观测。统计与模板筛选会核对目录归属。工作台可[生成、手改、预览并发布 PG 明细模板](doc/knowledge/业务语义与分析平台设计.md#m05-3)，在「PG 统计」或 [CLI](doc/external/clients.md#pg-模板结果) 按定义查询确认稿。PG、ES 支持共享和独占来源，见[项目隔离配置](doc/external/README.md#project-isolation)。已接入按发布读取两条观测并计算耗时的 HTTP 路径。[独立服务测试](tests/integration/elapsed_service_test.go)已用固定样本核对发布、缺失证据和重启后回读。之后使用实际商城只读契约对账，使 Water 能按已发布的配置主动读取商城只读观测，复算同一订单的支付至收货耗时并返回证据。正式 Console 以上述 HTTP 结果为联调基准。[核心能力施工核对](doc/knowledge/业务语义与分析平台设计.md#water-construction-status)

## PostgreSQL 初始化与外部调用

在仓库根目录用有建库权限的管理账号运行。请先确认目标实例上的同名库属于 Water。可单独复制整个 [sql](sql/) 目录。图形客户端连接目标库后依次执行 [schema.sql](sql/schema.sql) 和 [verify.sql](sql/verify.sql)。历史数据需另行备份，见[数据库重建说明](sql/README.md)。

```powershell
psql -X -h 127.0.0.1 -p 5432 -U postgres -d postgres -f sql/bootstrap-water.sql
```

[初始化脚本](sql/bootstrap-water.sql) 在缺库时创建 UTF8 数据库 water。建库单独提交，十项表迁移与摘要记录在同一事务中执行。重跑跳过已登记版本，摘要冲突停止。只对受信任的专用库使用。服务启动不建表。请使用已有的独立只读账号或在 psql 中首次配置如下账号，密码交互输入。

```sql
\connect water
CREATE ROLE water_reader LOGIN;
\password water_reader
GRANT CONNECT ON DATABASE water TO water_reader;
GRANT USAGE ON SCHEMA public TO water_reader;
GRANT SELECT ON public.publications, public.definition_versions TO water_reader;
```

通过私有环境注入 `WATER_DSN`（pgx 连接串，指定 dbname=water 与最小权限账号），单项目时，项目或发布范围由配置文件的 `scope` 或环境变量 `WATER_SCOPE` 指定。服务默认仅监听 127.0.0.1:8096。`WATER_LISTEN` 仅接受回环 IP 和端口。Water 不验证入站令牌，本机可访问该端口的进程共享同一个身份、任务配额和权限。跨机器访问须由受信任的网关完成认证和授权，限制转发路径，不能直接公开端口。

默认只开放查询和时间线。可用 `WATER_PERMISSIONS` 显式指定权限，详情见[调用方配置](doc/external/clients.md)。旧的多客户端配置不再生效，迁移时按信任边界分开部署，避免合并权限。

```powershell
# 服务端
go run ./cmd/waterd
# 另开本机终端
Invoke-WebRequest http://127.0.0.1:8096/readyz
Invoke-RestMethod http://127.0.0.1:8096/v1/timeline -Method Post -ContentType application/json -InFile testdata/lifecycle/request.json
```

就绪检查按启用的功能验证目录可读性，详见[探针范围](doc/external/README.md#readiness)。

需要核实发布后的来源能否取数时，用 [water diagnose](doc/external/clients.md#diagnose) 读取一个已授权对象的观测页。仅在排障时运行，避免把实际来源读取加入高频探针。

旧 PostgreSQL 连接串可保留 `gssencmode=disable`，驱动初始化时移除该兼容参数，其他 GSS 加密模式会报错。TLS 仍由原连接配置控制。升级前请核对[按请求编号查询发布历史的列级授权](doc/external/README.md#release-recovery)。

构建机应能只读访问 Yi 和公共 MCP SDK。打包脚本先按目标架构解析依赖，每次最长 90 秒，超时重试一次。遇到 `release_private_module_access_failed` 检查私有模块是否已挂载、受信代理是否提供锁定版本，以及读取授权，遇到 `release_dependency_timeout` 检查网络，其他解析失败检查模块和校验和。依赖就绪后离线构建。

时间线接口接收最多 1 MiB JSON，按 [样例](testdata/lifecycle/request.json) 提交观测、身份值和截止时间。新库可直接用内联 definition（最多 16 KiB YAML）试算，得到 10:00 至 10:30 UTC 的一轮轨迹。已有发布记录时可将 definition 替换为 publication（指定范围内的发布 UUID，含历史版本）。两者二选一。事件由调用方提供，服务不持久化请求，不接受 SQL，也不核实来源真实性。零时间表示缺少边界。每个实例固定一个发布范围。启动后通过 /docs 浏览接口，通过 /openapi.json 下载契约。

### 按可知时间回看属性与关系

```powershell
Invoke-RestMethod http://127.0.0.1:8096/v1/queries -Method Post -ContentType application/json -InFile testdata/lifecycle/facts-request.json
```

[示例请求](testdata/lifecycle/facts-request.json) 使用 `mode=observations`。按命名空间、类型和有序键定位 subject。每条记录用 name 指明特征或关系，用 value 表达属性，或用 target 表达有向关系。撤回时两者都省略。evidence_ref 是调用方提供的引用，服务不访问该地址。

先以 available_at ≤ as_of 筛选可知记录，再按对象、source、id 取最大 revision。同版本内容冲突返回 422。已撤回或 occurred_at 晚于截止时间的版本不输出。结果按发生时间、来源和记录编号排列。示例在 10:00 UTC 可见属性和关系，改为 11:00 UTC 只剩关系。

返回 origin=caller，仅反映本次提交的观测。空列表不证明现实中没有变化。服务不登记项目、不写库，也不推断关系持续时间或变化原因。

## Infra 部署

### 制品与故障恢复离线验收

1. 在 Linux 上使用普通用户，从仓库根目录执行。将 `WATER_BINARY` 设为可信 Linux 程序的绝对路径，保留相邻的同名 `.json` 清单。项目标识沿用打包时的 `INFRA_RELEASE_PROJECT_ID`（默认 `water`）。amd64 主机运行 arm64 包需在 PATH 中提供 `qemu-aarch64`。
2. 准备同一版本的 `initdb`、`pg_ctl`、`createdb`、`pg_dump`、`pg_restore`，使用短路径、允许执行的临时目录。下面的[第七批十项验收](tests/integration/release_offline_linux_test.go)与[第八批两项验收](tests/integration/release_restore_linux_test.go)只启停本次创建的 PG 实例，使用私有 Unix 套接字和随机测试密码，忽略外部 `WATER_TEST_DSN`。保留完整的测试名筛选条件。

```sh
export PATH="$(pg_config --bindir):$PATH"
go test -tags=integration,release_smoke -count=1 -timeout=5m -run '^TestOffline(Release|Handover)$' ./tests/integration -args -water.release="${WATER_BINARY:?请指定制品绝对路径}"
```

3. 按[第七批验收记录](doc/knowledge/业务语义与分析平台设计.md#offline-release-review)核对结果。`probe_deadline` 使用本机 PG 协议替身，分别检查 HTTP 响应时限、取消请求和底层连接关闭。
4. `database_outage` 和 `outage_restart` 会立即停止并重启本次创建的 PG。前者在两个读任务阻塞期间停库，恢复后在原进程上核对回执和结果。后者在停库期间重启 waterd，PG 恢复后直接复查新进程。另用 `service_stop` 验证正常停机、锁等待解除及同键重提。

5. [第八批](doc/knowledge/业务语义与分析平台设计.md#offline-handover-review)的 `restore` 在另一个私有 PG 验证缺少角色、归档截断和恢复中断。完整恢复并重启目标 PG 后，复查历史、绑定、证据和并发回滚。`routing` 通过回环代理把请求送到两个独立进程，核对回执丢失、并发重试、查询与取消超时、错投及切换。仅复跑第八批时将上面命令的筛选条件换为 `-run '^TestOfflineHandover$'`，保留制品参数。

### 复用已有临时库的五项制品测试

仅在需要复用专用临时库时执行下列命令。设置键值形式的 `WATER_TEST_DSN`，数据库名为 `water_test`，测试账号可创建角色与 schema。此入口不启停数据库，不含目录撤权、探针超时、信号停机、两项停库恢复或第八批验收。

```sh
go test -tags=integration -count=1 -timeout=5m -run '^Test(ListingWaterd|ElapsedWaterd|PublishedPeriodConversion|PublishedAnalysisRestart|PublishedAnalysisFailover)$' ./tests/integration -args -water.release="${WATER_BINARY:?请指定制品绝对路径}"
```

[制品测试](tests/integration/release_binary_test.go)对照清单、Go 构建信息和 ELF 文件头及程序段校验摘要、项目、源码修订、CPU 与静态链接方式，检查带时区的构建时间格式，启动私有副本并逐次比对运行中 OpenAPI。摘要只能核对文件一致性，制品来源需另行审核。省略制品参数时按日常测试流程编译源码。

Water 的 release-manifest/1 按打包器输出的字段集合验收，拒绝重复字段、大小写别名和额外字段。源码修订为 40 位小写十六进制，构建时间采用带时区的 RFC 3339 格式，最多 9 位小数。构建输出目录须支持同卷硬链接。构建机仅在二进制与清单同时存在且校验通过后交付。中断后用相同源码提交、架构、项目和工具链重新执行原命令。仅剩一个文件时，脚本重建后比对摘要，匹配才补齐缺失文件。若已有文件与重建结果或目标元数据冲突，保留现场并停止，不能以重复执行覆盖冲突。离线回归执行 `python -B scripts/test_package_release.py`，使用 Python 3.11 及以上版本。

### 目标机部署

[停止服务](cmd/waterd/shutdown.go)时，`SIGTERM` 或中断信号会取消 HTTP 请求上下文，停止接收新连接。HTTP 最多等待 5 秒，随后关闭剩余连接。接着等待已发出的就绪查询返回，取消未结束的异步任务，等待工作线程退出后释放连接池。5 秒仅是 HTTP 关闭预算。重启后旧任务回执失效，需要重新提交。强制终止进程无法执行这段清理。

Infra 隔离构建使用控制端 `go-module-proxy.json` 中的 `water` 条目。受信代理需同时提供公开模块和 `go.mod` 锁定的两个私有模块，`private_modules` 应包含 `github.com/DADAFSAF/yi` 与 `github.com/DADAFSAF/yxqdlkaf-sdk/mcp-sdk/go`。保留控制端注入的代理和禁止直接访问 Git 的策略，不把凭据放进项目。若使用离线输入，需提前准备两个模块及其依赖。仅设置私有前缀不能让代理获得源码。工具链按 `.go-version` 预置到控制端，避免冷构建临时下载。

排查候选构建慢时查看打包器标准错误中的 `dependencies`、`compile` 与 `artifact_verified`。命中已有合格制品只显示 `artifact_reused`。此计时不含控制端克隆源码、安装工具链和目标机操作。

在 Infra 登记项目 water，选择含 [infra-deploy.yml](infra-deploy.yml) 的提交和目标机器。构建端读取 .go-version 并执行 `python scripts/package_release.py --arch amd64`，生成 Linux 静态程序及 release-manifest/1。首次启动前完成建库和环境注入。例如在目标机为 platform-water.service 准备 systemd drop-in，内容如下。环境文件由管理员保管，权限 0600，每行一个变量，禁止把密钥放入部署声明或 Git。加载配置后重启服务并验证 /readyz 返回 200。

```ini
[Service]
EnvironmentFile=/etc/water/water.env
```

## 本地验证

在仓库根目录使用 [go.mod](go.mod) 声明的 Go 1.26.12 或兼容工具链。首次运行需能下载模块或已有本地缓存。

```sh
go mod download
go mod verify
go test -count=1 -v ./internal/core/timeline -run '^TestLifecycleAsOf$'
go test -count=1 ./...
go vet -tags=integration ./...
```

[样本](testdata/lifecycle/)与[测试](internal/core/timeline/lifecycle_test.go)可独立于数据库运行。单例应显示四次查询，最后一次复查旧截止时点。

Windows 上将 PostgreSQL 的 `initdb`、`pg_ctl`、`createdb` 加入 PATH，在 PowerShell 中直接运行以下脚本，避免通过输出管道启动。

```powershell
./scripts/test-catalog.ps1
```

[商品上下架集成测试](tests/integration/listing_evolution_postgres_test.go)在临时 PostgreSQL 中使用真实发布目录和独立的只读来源角色，通过 HTTP 处理器调用 Water 取数和 Yi 演化。测试先后发布两版定义，核对旧版重放、跨范围拒绝和来源撤权后的恢复。目录与来源使用同一测试库中的不同 schema，未连接真实业务库。默认集成测试脚本还运行[独立服务测试](tests/integration/listing_service_test.go)，从当前源码构建一次 `waterd`，在两个版本间切换并重放原发布，先后启动五个进程，最多两个同时运行，通过本机回环 HTTP 核对发布绑定、重启重放、撤权恢复及实际链接的 Yi 版本。

默认执行 [Infra 登记合同](tests/integration/infra_registration_test.go)，使用回环服务确认项目引用、创建模块和回读，失败或超时时不写目录。另设 `WATER_TEST_INFRA_URL` 和 `WATER_TEST_INFRA_PROJECT` 才运行外部登记入口。合同服务的通过记录与现场验收分开。

`-ConsoleSmoke` 包含三项联调与一项环境隔离检查。配置页保留开发代理路径，三端对账通过[本机 HTTPS 入口](scripts/console-https.mjs)把浏览器请求送入 Console 正式网关。浏览器只拿临时会话，查询、目录和演化凭据由测试服务注入。本机路由与证书只用于测试。

| 验证场景 | 从 Water 根目录执行 |
| --- | --- |
| [并发提交与取消](doc/knowledge/业务语义与分析平台设计.md#evolution-load)、[客户端配额](doc/knowledge/业务语义与分析平台设计.md#evolution-quota)、[数据库受阻时的双客户端并发](doc/knowledge/业务语义与分析平台设计.md#evolution-mixed-burst) | `powershell.exe -NoProfile -File ./scripts/test-catalog.ps1` |
| [双客户端交替提交和滚动过期](doc/knowledge/业务语义与分析平台设计.md#evolution-mixed-rolling) | `powershell.exe -NoProfile -File ./scripts/test-catalog.ps1 -Rolling` |
| [双客户端并发重试和滚动过期](doc/knowledge/业务语义与分析平台设计.md#evolution-rolling-burst) | `powershell.exe -NoProfile -File ./scripts/test-catalog.ps1 -RollingBurst` |
| [Console 语义配置](tests/integration/console_configuration_smoke_test.go)、[演化网关与实例切换](tests/integration/console_gateway_smoke_test.go)和[三端对账](tests/integration/console_parity_smoke_test.go) | `powershell.exe -NoProfile -File ./scripts/test-catalog.ps1 -ConsoleSmoke`，先将 `WATER_SMOKE_CONSOLE_ROOT` 指向 Console 的 `frontend` 目录 |
| [真实 ES 分页和故障隔离](doc/knowledge/业务语义与分析平台设计.md#m04-2) | `powershell.exe -NoProfile -File ./scripts/test-catalog.ps1 -ElasticSmoke`，按 M04.2 预置隔离索引和只读凭据，复验默认 PIT 与兼容分页 |
| [进程内存峰值](doc/knowledge/业务语义与分析平台设计.md#evolution-memory) | `pwsh -NoProfile -File ./scripts/measure-evolution-memory.ps1 -Burst 32`，改用 `-Burst 2` 对照 |
| [多轮满载、过期和幂等键复用](doc/knowledge/业务语义与分析平台设计.md#evolution-memory-cycles) | `pwsh -NoProfile -File ./scripts/measure-evolution-memory.ps1 -Cycles 3` |
| [单客户端大结果滚动过期](doc/knowledge/业务语义与分析平台设计.md#evolution-rolling) | `pwsh -NoProfile -File ./scripts/measure-evolution-memory.ps1 -Rolling` |

`test-catalog.ps1` 临时启动本机回环实例，创建 `water_test`，测试迁移重入、角色限制、并发发布、审计失败回滚与历史读取，正常退出时清理实例。这里发布的是 Water 语义定义。应用部署、机器操作由原服务负责。普通 Go 测试不包含这项集成验证。

## 现有代码目录

```text
Water/
├── internal/
│   ├── core/
│   │   ├── model/          Thing、ObjectRef、复合键、标量与属性类别
│   │   ├── temporal/       时间区间、自然日、微秒换算与覆盖检查
│   │   ├── semantic/       YAML 声明解析、本体与指标引用校验
│   │   ├── observation/    事件、修订、记录归属更正与覆盖
│   │   ├── timeline/       属性历史、轨迹、分轮与耗时
│   │   ├── hierarchy/      有效关系索引、正反向基数核验
│   │   ├── metric/         单位换算、时间角色筛选、聚合与覆盖说明
│   │   └── analysis/       按目标范围选取来源汇总
│   ├── budget/             同步查询、响应写入和客户端等待上限
│   ├── query/              日窗口、查询截止和发布版本编排
│   ├── catalog/            定义草稿、切换版本、读取发布快照的接口
│   └── storage/postgres/   Water 自身的 PostgreSQL 存储实现
├── sql/                     数据库初始化、独立建表 SQL 与恢复核对
├── migrations/              001～010 SQL、嵌入式迁移执行与摘要校验
├── testdata/lifecycle/      定义、观测、覆盖、独立预期
├── tests/integration/       PostgreSQL 目录与发布事务测试
├── cmd/water/               通过 HTTP 调用已交付操作的 CLI
├── cmd/waterd/              HTTP 服务入口
├── scripts/                 建库、隔离测试与 Infra 打包
├── doc/
│   ├── knowledge/           唯一实施基线与 figures/ 下的 SVG
│   └── records/             历史讨论及原始附件
├── go.mod
└── go.sum
```

## 目标架构与目录归属

![Water 六层职责与四类语义模型](doc/knowledge/figures/water-semantic-architecture.svg)

[当前施工步骤与手算样本](doc/knowledge/业务语义与分析平台设计.md#hierarchy-steps) · [项目目录与规划边界](doc/knowledge/业务语义与分析平台设计.md#water-layout) · [内核依赖](doc/knowledge/业务语义与分析平台设计.md#core-dependencies) · [历史查询与 Yi 演化任务图](doc/knowledge/figures/water-yi-architecture.svg)

首个层级模型按项目、模块、接口下钻。历史查询由 Water 读取事实与时态归属。演化任务经 `internal/adapter/yi` 调用 Yi，计算单对象的时间次序与变化接续。Yi 独立维护并发布 Go Module 版本。Water 在 `go.mod` 固定依赖，构建时将所用的 Yi 代码编入 `waterd`。Infra 只部署 Water。首次构建须具备 Yi 与公共 SDK 仓库的读取权限，在构建进程的 `GOPRIVATE` 中包含 `github.com/DADAFSAF/yi,github.com/DADAFSAF/yxqdlkaf-sdk`，避免向公共代理和校验服务请求私有模块。[CI](.github/workflows/go.yml) 在依赖下载步骤使用 `STACK_READ_TOKEN`，需授予这两个仓库的只读权限。在 Water 根目录用 `go list -m github.com/DADAFSAF/yi` 查看构建选用的模块，用 `go version -m <waterd 文件路径>` 核对交付物实际链接的依赖。用 `go test -count=1 ./internal/adapter/yi` 对照 Water 可见记录与 Yi 接续结果。`waterd` 已接入[同步演化任务](doc/external/README.md#evolution)，成功响应附带数据、规则、算法版本及输入输出摘要。可由调用方[留存和重放](doc/external/README.md#evolution-replay)。原时间线查询保持独立。

内核按依赖划分为 K0 公共值、K1 语义与观测契约、K2 轨迹与度量、K3 数学分析。高层可引用低层。具体包归属和变更检查见 [AGENTS.md](AGENTS.md)。

### 执行路径

- 定义管理由 `catalog.Store` 和 `storage/postgres` 保存修订与发布，表结构见[迁移目录](migrations/)。
- [同步查询预算](internal/budget/time.go)为 50 秒。waterd 写响应上限为 65 秒，CLI 和本地工作台代理为 70 秒。生产代理需给响应传输预留时间。核对步骤见 [M08.2](doc/knowledge/业务语义与分析平台设计.md#m08-2)。
- 查询由 `internal/query` 编排，外部来源使用独立只读身份，结果保留语义版本、时间边界与证据。
- 演化由 `internal/task` 对调用方提交或服务端只读获取的变化选版，经适配器调用 Yi。HTTP 默认同步返回结果。工作台和 CLI 的 `run start` 显式请求[异步受理](doc/external/README.md#async-evolution)，只有取得 202 与有效 `run_id` 后才可查询或取消。同步演化和异步任务分别将请求或任务的上下文经适配器传入 Yi 的 `EvolveContext`，计算在检查点响应取消。[执行器](internal/task/runner.go)在进程内短期留存任务，来源负责迟到修正，Water 按需重新计算。详见[异步验收](doc/knowledge/业务语义与分析平台设计.md#async-http-check)。

现有 Console、MCP、Agent、Harness、Infra 和实验平台各自维护其交互、编排、验证与实际动作。具体协作边界见实施方案第五章。

## 开发顺序与提交范围

按[交付复核清单](doc/knowledge/业务语义与分析平台设计.md#delivery-review-batches)核对当前进度。演化任务验证时间与接续，历史查询验证事实选版与归属，最后按同一输入核对各入口的结果与证据。

提交源码、模块文件、迁移、脱敏样本、脚本和文档。运行证据、数据库文件、私有配置、密钥和编译产物留在本地，详见 [.gitignore](.gitignore)。

## 提交与推送质量检查

新检出后在仓库根目录的 Git Bash 或 POSIX shell 执行下列命令。若已有自定义 hooksPath，先检查原路径中的钩子，避免覆盖其他工具的设置。

```sh
git config --get core.hooksPath
# 若未安装 pre-commit，先执行 pipx install pre-commit==4.7.0
sh scripts/install-quality.sh
chmod +x .githooks/pre-commit .githooks/commit-msg .githooks/pre-push
git config --local core.hooksPath .githooks
sh scripts/quality.sh push
sh scripts/test-hooks.sh
```

| 阶段 | 检查范围 | 失败处理 |
|---|---|---|
| pre-commit | 导出暂存快照，交给 pre-commit 检查私密文件、私钥头、gofmt、goimports、Go AST 和 golangci-lint | 按文件位置修改后重新暂存。钩子不会自动格式化或暂存 |
| commit-msg | 拒绝空标题和单独的 update、fix、修改等占位消息 | 描述具体行为及目的。正文与变更的一致性由评审确认 |
| pre-push | 每个去重后的目标提交快照，跳过删除引用。复用快速检查，增加 tidy 差异、模块校验、vet、构建和非缓存测试 | 修复实际提交后重试。工作区里尚未提交的修复不生效 |
| GitHub Actions | push、PR 与合并队列运行 [Water Go checks](.github/workflows/go.yml)，追加 govulncheck、Linux race 测试、隔离 PostgreSQL 集成和钩子冒烟测试 | 从日志定位首个失败环节。远端通过记录以对应提交为准 |

[检查器](scripts/check/main.go)对函数体、分支、参数、返回、嵌套、文件规模与导出注释做静态检查。内核生产代码不能反向导入外层，也不能直接依赖网络、数据库或操作系统。新增内核包须同步层级表及正反例。具体规则见 [AGENTS.md](AGENTS.md)。

[本地钩子](.githooks/)按快照检查，手动运行质量脚本检查当前工作树。只有可信代码才能在本机运行。Git 本地钩子可以绕过，建议在 GitHub 默认分支规则中要求 PR 和 Water Go checks，禁止强推。多人维护时再要求独立批准和关键目录负责人评审。仓库文件本身不会启用服务器端分支保护。

参考 [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)、[Go 竞态检测](https://go.dev/doc/articles/race_detector) 与 [GitHub 受保护分支](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches)。数值上限是本项目采用的技能规则。


### 工具安装与排障

保留 Git 的 `.githooks` 作为快照入口，由 [.pre-commit-config.yaml](.pre-commit-config.yaml) 调度检查，无需再执行 `pre-commit install`。提交信息与推送引用由 Git 原生钩子读取。全新检出时，先安装 pre-commit 4.7.0，再运行 [安装脚本](scripts/install-quality.sh)。固定版本的 Go 工具位于忽略目录 `.cache/tools/`，不写入应用依赖。

- 在 Git Bash 运行 `pre-commit run --all-files` 检查当前检出，文件规则覆盖 Git 已知文件。实际提交和推送由仓库钩子导出对应快照。检查不会自动改写源文件。
- 导入格式修复可执行 `.cache/tools/goimports -w <文件路径>`，随后核对差异。静态规则见 [.golangci.yml](.golangci.yml)，覆盖集成测试构建标签。
- 本地手动复查漏洞可执行 `.cache/tools/govulncheck -tags=integration -test ./...`，需访问漏洞库。CI 按符号可达性检查，扫描工具或网络失败均需排查。
- 敏感文件规则覆盖常见私钥头、密钥文件名、环境配置和 secrets 目录，不能识别所有明文令牌。仅提交脱敏样本。

### 推送耗时与并发

推送和 CI 分阶段打印秒数及退出码。静态检查、模块核对、vet、构建和测试顺序执行，避免多组 Go 工具同时争用 CPU 和缓存。

| 环境变量 | 默认 | 作用 |
|---|---:|---|
| WATER_LINT_JOBS | 5 | golangci-lint 的并发上限 |
| WATER_TEST_PACKAGES | 5 | 单元测试的 go test -p，限制包级构建与测试进程 |
| WATER_TEST_PARALLEL | 3 | 单个测试进程的 -parallel，仅对显式调用 t.Parallel 的用例生效 |

5 × 3 是并行测试的容量估算，不保证有 15 个用例同时运行。集成套件固定 1 × 1，测试内部验证并发事务的 goroutine 仍正常运行。保留生命周期回放的执行顺序。编译缓存可复用，用例始终以 -count=1 重跑。

在 Git Bash 运行以下命令对比同一输入。不要根据一次冷启动时间调整全局配置。

```sh
sh scripts/test-go.sh unit
WATER_TEST_PACKAGES=1 WATER_TEST_PARALLEL=1 sh scripts/test-go.sh unit
WATER_LINT_JOBS=2 WATER_TEST_PACKAGES=2 WATER_TEST_PARALLEL=2 sh scripts/quality.sh push
```

本地报告写入 reports/go/，真实推送按提交 SHA 分目录保存。文件名含 UTC 时间、套件及随机后缀。终端输出包耗时与最慢 20 个通过的用例或子用例，父子耗时有重叠，不可直接相加。失败时输出原始报告并原样返回测试退出码。报告仅供本地排查，不进入 Git。

## 项目启动配置

waterd 启动时读取 [cmd/waterd/application.yml](cmd/waterd/application.yml)。可用 WATER_CONFIG 指定站点 YAML 的绝对路径，同名 WATER_ 环境变量优先。单项目填写 scope，多项目改用 gateway_socket 和 infra_url，详见[入口配置及回退](doc/external/clients.md#多项目私有入口)。通过受保护的运行环境提供 WATER_DSN。
