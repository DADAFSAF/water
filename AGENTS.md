# Water 仓库协作约定

适用于本仓库。先读 [README](README.md) 确认当前目录和可运行入口，再按[实施方案](doc/knowledge/业务语义与分析平台设计.md)第二章找任务、第四章核对契约。历史讨论保存在 `doc/records/`，保留原文，不将其中的旧提议当成现行要求。

## 先确定变更归属

Water 只描述对象、关系、观测、时间、变化和客观度量。保留来源报告的状态并标注来源。业务好坏、是否达标、原因推断和实际操作归外部。不要引入评价模块、阈值视角、具体业务目录或按项目名称分支。

| 要改什么 | 落点 | 检查边界 |
|---|---|---|
| 身份、属性、时间区间 | K0 `internal/core/{model,temporal}` | 不依赖其他内核层，复合键防碰撞，时点显式传入 |
| 声明与观测 | K1 `internal/core/{semantic,observation}` | 依赖 K0，分开发生与可见时间，未知字段拒绝 |
| 轨迹、度量 | K2 `internal/core/timeline`、规划的 `core/metric` | 只引用下层，先按可见性再选修订，未知与零分开 |
| 数学运算 | K3 规划的 `internal/core/analysis` | 校验单位、粒度、可加性和覆盖，不直接取数 |
| 定义版本 | `internal/catalog`、`internal/storage/postgres`、`migrations/` | 存储实现接口，旧版本可回看，事务失败不切换活动版本 |
| 外部来源 | 规划的 `internal/query` 与 `internal/source/<adapter>` | 消费方定义接口，换表优先改绑定，换协议扩展适配器 |
| 查询编排与交付 | 规划的 `internal/{workflow,evidence,governance,telemetry}` | 记录来源、版本和缺失项，聚合数不能充当逐条证据 |
| 服务与客户端 | 规划的 `cmd/{waterd,water}`、`internal/{bootstrap,config,transport,authorization}`、`api/` | 入口统一鉴权，CLI 调 HTTP，不直接连接业务源 |

内核同层包保持独立，不引用数据库驱动、网络服务、外层实现或 Agent。启动入口装配具体适配器。外部业务源只读，Water 元数据读写与外部源隔离。不得在本仓复制统一前端、部署、实验、MCP 或 Harness 的实现。

## 目录与版本管理

- 按职责增量创建目录，规划路径不建空壳。单元测试与包同目录，脱敏固定输入和手算预期放 `testdata/`，真实来源测试放 `tests/integration/`，执行脚本放 `scripts/`。
- 已应用的 SQL 迁移保留原文件和序号。变更用新序号，验证空库初始化、重复执行、历史兼容和运行角色权限。发布或回退仅影响语义定义，不操作外部机器。
- 结构、命令或状态改变时同步 README 与唯一实施稿。图用高对比度 SVG，保存在 `doc/knowledge/figures/`。历史记录只在要求归档时追加。
- 保留已有工作区改动。检查待提交文件，不纳入真实凭据、生产样本、运行清单或本地数据库。共享配置只放占位值。

## 按改动验证

1. Go 变更先对涉及文件运行 `gofmt`，执行 `go test -count=1 ./...` 和 `go vet -tags=integration ./...`。依赖变化再执行 `go mod tidy`、`go mod verify` 并检查模块差异。
2. 时间或轨迹变更运行 `go test -count=1 -v ./internal/core/timeline -run '^TestLifecycleAsOf$'`。覆盖乱序、重复、迟到、旧截止时点、缺失覆盖与真实零耗时。新增声明带正反例，不能用被测函数生成预期答案。
3. 目录存储、发布事务或迁移变更，在 Windows PowerShell 直接运行 `./scripts/test-catalog.ps1`，不接输出管道。仅使用临时测试实例，不连接业务库。记录实际执行结果，未运行的测试标为未验证。
4. 文档和目录调整检查相对链接、图示及命令。修改忽略规则后用 `git check-ignore -v --no-index` 抽查受保护路径与本地产物。交付前核对 `git status --short`，说明验证范围与限制。

## Codex 技能与评审分工

先按会话可用技能清单定位同名 SKILL.md。维护源在相邻的 yxqdlkaf-plugins 仓库，实际加载以会话登记目录为准。Windows 上可用下列命令核对目录链接、目标和实际文件。不要在 Water 内复制技能或依赖某位开发者的绝对路径。

```powershell
Get-ChildItem "$HOME/.codex/skills","$HOME/.agents/skills" -Directory | Select-Object FullName,LinkType,Target
Get-Content ../yxqdlkaf-plugins/skill-links.toml
```

| 场景 | 使用的技能 | 要留下的依据 |
|---|---|---|
| Go 实现、重构和提交前复核 | `go-project-check` | 改动文件、适用 GO 条款、GOM/GOS 结果、具名测试、跳过范围 |
| 高风险实现、执行链变化、重复开销 | `code-quality-review` | 明确本次差异，从实际入口追到消费方，核对失败路径、调用次数和重复扫描，不用格式分数代替评审 |
| 起草或检查提交信息 | `git-commit-purpose` | 只看实际暂存差异，说明目的、改动、验证与未覆盖边界 |
| 多阶段流程设计 | `workflow-design-closure` | 前置产物、状态转换、重试边界与完成证据 |
| 多阶段失败定位 | `pipeline-failure-recovery` | 找出最早失效环节，记录复跑范围和新旧证据 |
| 用户要求持续处理 GitHub PR 评审 | `github-codex-review-closure` | 绑定具体提交的评审、修复与复核结果 |

Go 技能源在 `go-toolkit/skills/go-project-check`，公共评审和提交技能分别在插件仓库的 `code-quality-review/`、`git-commit-purpose/`。按任务触发技能，未加载时明确说明缺口。Git 钩子和 CI 只依赖仓库内脚本与工具链，不假定有 Codex。

## 提交、推送与合并

- 提交前检查 `git diff --cached`，核对暂存快照与实际测试版本。执行 [质量检查](scripts/quality.sh)。修改钩子时在 Git Bash 运行 `sh scripts/test-hooks.sh`。不自动暂存、提交、推送或绕过失败。
- 写具体标题。正文说明为什么改、谁承担职责、怎么验证、还有哪些边界。用户要求 Codex 提交且包含 Codex 实质贡献时保留现有 Git 身份，在提交末尾仅追加一次 `Co-authored-by: Codex <noreply@openai.com>`。纯评审或非 Codex 所写改动不加。
- 机械上限按函数体 80 行、12 个分支、6 个参数、6 个 return、4 层嵌套、非生成文件 500 行执行。检查导出声明说明、内核导入方向。提交前仍按技能原版复核错误、命名、日志、并发与资源释放。不得通过匿名函数搬运分支或删除必要校验来规避指标。
- 评审时明确每段代码负责的事实和副作用。检查取消是否传递、事务失败是否泄漏新状态、真实入口是否使用新逻辑、结果是否有独立测试依据。大规模读取和循环须说明输入上限与数据库往返次数。新增依赖说明必要性。没有实际调用证据时标记未验证。

### Go 工具链补充

- Go 版本以 go.mod 为准。按 README 安装仓库固定版本的 goimports、golangci-lint、govulncheck 与 pre-commit。保留 core.hooksPath 的快照机制，不额外安装重复钩子。
- 变更质量规则时检查 pre-commit validate-config、golangci-lint config verify 及 scripts/test-hooks.sh。正反例必须覆盖正确快照、暂存与工作树不同、敏感文件、提交标题和推送引用。
- 修复可达漏洞时优先更新受影响的工具链或依赖，再执行相同范围的扫描。不得用全局忽略清空报告。

### 推送性能

- 先比对相同提交、套件和并发度的阶段耗时与 reports/go/ 中的多次结果。区分冷构建、包启动与测试本身。不要为缩短时间跳过测试或开启结果缓存。
- 新测试确认没有共享可变状态、进程环境、固定端口、路径或数据库冲突后才用 t.Parallel。按时间先后回放、共享夹具或涉及进程环境的场景保持串行。怀疑竞争时按 README 的 1 × 1 命令复现，并对比 CI 的 race 结果。

## 错误知识库

- 故障排查先查[分类索引](doc/knowledge/README.md)，遵循[归档规则](doc/knowledge/rules.md)与[模板](doc/knowledge/case-template.md)。从首轮记录证据，明确判断依据、反例、原始命令和实际输出。长命令或长日志单独归档并链接，未采集的内容明确标注。定因后先归档再修复，复验后更新同一 Case 和索引。交付列出编号、完整标题和链接。
