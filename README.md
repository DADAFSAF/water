# 水 · Water

> 上善若水。水善利万物而不争。
> ——《道德经》第八章（节选）

Water 是用 Go 实现的通用语义与演化分析平台。它从有时间依据的观测中还原事物的变化，输出轨迹、度量、覆盖范围和证据。业务含义由外部声明，解释、评价、决策和操作留给消费方。

[实施方案与验收清单](doc/knowledge/业务语义与分析平台设计.md) · [设计对话原文](doc/records/水的设计与命名-对话原文.md) · [开发约定](AGENTS.md)

[对外接入指南](doc/external/README.md) · [公共类型与字段字典](doc/external/models.md) · [OpenAPI 3.1](doc/external/openapi.json)

## 当前能运行什么

仓库处于内核和元数据存储的开发阶段。可直接运行 Go 测试和隔离 PostgreSQL 集成测试。已支持只读 HTTP 时间线查询。CLI、外部业务 PG 与 ES 读取、工作台及 MCP 联调尚未交付。

例如，事件 A 在 10:00 可见，事件 B 在 10:40 发生、10:50 才可见。10:45 的查询只能返回 A。10:50 确认覆盖完整后，可以得到 2400 秒的间隔。重新查询 10:45 仍然只有 A。是否符合某项要求，由外部自行判断。

## PostgreSQL 初始化与外部调用

在仓库根目录用有建库权限的管理账号运行。请先确认目标实例上的同名库属于 Water。入口使用 psql 元命令和相对路径，保留 [migrations](migrations/) 目录，不能直接粘贴到 GUI 查询窗口。

```powershell
psql -X -h 127.0.0.1 -p 5432 -U postgres -d postgres -f scripts/bootstrap-water.sql
```

[初始化脚本](scripts/bootstrap-water.sql) 在缺库时创建 UTF8 数据库 water。建库单独提交，七项表迁移与摘要记录在同一事务中执行。重跑跳过已登记版本，摘要冲突停止。只对受信任的专用库使用。服务启动不建表。请使用已有的独立只读账号或在 psql 中首次配置如下账号，密码交互输入。

```sql
\connect water
CREATE ROLE water_reader LOGIN;
\password water_reader
GRANT CONNECT ON DATABASE water TO water_reader;
GRANT USAGE ON SCHEMA public TO water_reader;
GRANT SELECT ON public.publications, public.definition_versions TO water_reader;
```

通过私有环境注入 `WATER_DSN`（pgx 连接串，指定 dbname=water 与只读账号）、`WATER_SCOPE`（固定的发布范围）、`WATER_TOKEN`（随机密钥，至少 32 字节）。服务默认仅监听本机 127.0.0.1:8096。远程调用经 HTTPS 反向代理转发，避免通过明文网络传输令牌。可用 `WATER_LISTEN` 调整监听地址，Infra 探针仍需能从回环地址访问。

```powershell
# 服务端
go run ./cmd/waterd
# 另开终端，注入同一 WATER_TOKEN
Invoke-WebRequest http://127.0.0.1:8096/readyz
Invoke-RestMethod http://127.0.0.1:8096/v1/timeline -Method Post -Headers @{Authorization="Bearer $env:WATER_TOKEN"} -ContentType application/json -InFile testdata/lifecycle/request.json
```

就绪检查验证目录表可读性。时间线接口接收最多 1 MiB JSON，按 [样例](testdata/lifecycle/request.json) 提交观测、身份值和截止时间。新库可直接用内联 definition（最多 16 KiB YAML）试算，得到 10:00 至 10:30 UTC 的一轮轨迹。已有发布记录时可将 definition 替换为 publication（指定范围内的发布 UUID，含历史版本）。两者二选一。事件由调用方提供，服务不持久化请求，不接受 SQL，也不核实来源真实性。零时间表示缺少边界。单令牌对应一个受信任调用范围。多调用方使用 WATER_CLIENTS 替代 WATER_TOKEN 和 WATER_SCOPE，见[独立授权与客户端生成](doc/external/clients.md)。启动后通过 /docs 浏览接口，通过 /openapi.json 下载契约。

### 按可知时间回看属性与关系

```powershell
Invoke-RestMethod http://127.0.0.1:8096/v1/queries -Method Post -Headers @{Authorization="Bearer $env:WATER_TOKEN"} -ContentType application/json -InFile testdata/lifecycle/facts-request.json
```

[示例请求](testdata/lifecycle/facts-request.json) 使用 `mode=observations`。按命名空间、类型和有序键定位 subject。每条记录用 name 指明特征或关系，用 value 表达属性，或用 target 表达有向关系。撤回时两者都省略。evidence_ref 是调用方提供的引用，服务不访问该地址。

先以 available_at ≤ as_of 筛选可知记录，再按对象、source、id 取最大 revision。同版本内容冲突返回 422。已撤回或 occurred_at 晚于截止时间的版本不输出。结果按发生时间、来源和记录编号排列。示例在 10:00 UTC 可见属性和关系，改为 11:00 UTC 只剩关系。

返回 origin=caller，仅反映本次提交的观测。空列表不证明现实中没有变化。服务不登记项目、不写库，也不推断关系持续时间或变化原因。

## Infra 部署

在 Infra 登记项目 water，选择含 [infra-deploy.yml](infra-deploy.yml) 的提交和目标机器。构建端读取 .go-version 并执行 `python scripts/package_release.py --arch amd64`，生成 Linux 静态程序及 release-manifest/1。首次启动前完成建库和环境注入。例如在目标机为 platform-water.service 准备 systemd drop-in，内容如下。环境文件由管理员保管，权限 0600，每行一个变量，禁止把密钥放入部署声明或 Git。加载配置后重启服务并验证 /readyz 返回 200。

```ini
[Service]
EnvironmentFile=/etc/water/water.env
```

## 本地验证

在仓库根目录使用 [go.mod](go.mod) 声明的 Go 1.26.10 或兼容工具链。首次运行需能下载模块或已有本地缓存。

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

脚本临时启动本机回环实例，创建 `water_test`，测试迁移重入、角色限制、并发发布、审计失败回滚与历史读取，正常退出时清理实例。这里发布的是 Water 语义定义。应用部署、机器操作由原服务负责。普通 Go 测试不包含这项集成验证。

## 现有代码目录

```text
Water/
├── internal/
│   ├── core/
│   │   ├── model/          Thing、ObjectRef、复合键编码
│   │   ├── temporal/       时间区间与覆盖检查
│   │   ├── semantic/       YAML 声明解析与结构校验
│   │   ├── observation/    事件、修订、可见时间和覆盖记录
│   │   └── timeline/       截止时点还原、去重、分轮与耗时
│   ├── catalog/            定义草稿、切换版本、读取发布快照的接口
│   └── storage/postgres/   Water 自身的 PostgreSQL 存储实现
├── migrations/              001～007 SQL、嵌入式迁移执行与摘要校验
├── testdata/lifecycle/      定义、观测、覆盖、独立预期
├── tests/integration/       PostgreSQL 目录与发布事务测试
├── cmd/waterd/              HTTP 服务入口
├── scripts/                 建库、隔离测试与 Infra 打包
├── doc/
│   ├── knowledge/           唯一实施基线与 figures/ 下的 SVG
│   └── records/             历史讨论及原始附件
├── go.mod
└── go.sum
```

## 目标架构与目录归属

![Water 六层目标架构](doc/knowledge/figures/water-overview.svg)

六层划分服务职责。下表中的“规划”表示尚未创建的路径，随实际实现加入同一个 Go 模块。

| 服务职责 | 当前实现 | 规划目录 |
|---|---|---|
| L6 接入 | `cmd/waterd`、`internal/transport` | `cmd/water`、`internal/{bootstrap,config,authorization}`、`api/` |
| L5 确定性计算 | 逐轮耗时由轨迹包提供 | `internal/core/analysis`、`internal/workflow` |
| L4 查询与还原 | `internal/core/timeline` | `internal/query`、`internal/evidence` |
| L3 定义与绑定 | `internal/catalog`、`internal/storage/postgres`、`migrations/` | 目录内扩展绑定、依赖和选版，按需增加 `internal/graph` |
| L2 元模型 | `internal/core/{model,temporal,semantic,observation}` | `internal/core/metric`、`api/schemas` |
| L1 外部只读适配 | 固定样本由测试加载 | `internal/source/{memory,postgres,elasticsearch}`、`tests/contract` |
| 横向能力 | 元数据审计与集成测试 | `internal/{governance,telemetry,storage/filesystem}`、`tests/regression` |

内核按依赖划分为 K0 公共值、K1 语义与观测契约、K2 轨迹与度量、K3 数学分析。高层可引用低层。具体包归属和变更检查见 [AGENTS.md](AGENTS.md)。

### 两条执行路径

- 定义管理从声明校验进入 `catalog.Store`，由 `storage/postgres` 保存版本、发布记录和审计。七张元数据表见 [迁移目录](migrations/)，另有迁移校验表 `water_migrations`。
- 目标查询路径从授权和版本解析开始，经外部绑定只读取数，规范化后交给内核，再返回度量和来源证据。未来的 `source/postgres` 与 `storage/postgres` 各自使用独立身份和连接池。

现有 Console、MCP、Agent、Harness、Infra 和实验平台各自维护其交互、编排、验证与实际动作。具体协作边界见实施方案第五章。

## 开发顺序与提交范围

先完成语义绑定和来源契约，再接 PG、ES 与证据存储，随后补齐通用计算、统一入口和独立回归。各批次按实施方案第二章验收。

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
