# Water 后续事项

## Agent 辅助分析与独立验收

对应 [施工方案](knowledge/业务语义与分析平台设计.md#discussion-list) M07.3、施工任务 4.3，以及 M06.4 中的可选对话入口。首版不依赖 Agent 或 MCP。直接分析、筛选、下钻和来源跳转按 [M06.4](knowledge/业务语义与分析平台设计.md#m06-4) 独立交付。

[设计决定与交付责任](docs/second-upgrade/README.md#mcp)按原编号追踪。下列待办只在相应实现和验收完成后勾选，讨论确认不计为交付。

**U01、U02 已通过离线定向验证，U02 隔离 ES 复验已通过。** [U01～U02](knowledge/业务语义与分析平台设计.md#upgrade-2-u01)是公共前置。以下 7 项未完成任务沿用[原编号及责任分工](docs/second-upgrade/README.md#mcp)。U07 合并回归，不以讨论或替身通过代替现场结果。

- [ ] **1 · U06**　Console 的“问 Agent”入口传递问题与所选结果的已提交条件，Agent Lab 实时重查。验证未提交修改、切页、历史截止和降级，见[第 12 题](docs/second-upgrade/README.md#mcp-12)。
- [ ] **2 · U05**　Water 全部公开 API 均可经 OpenAPI 做成 MCP 工具。逐项核对路由、操作、候选和网关转换，在 MCP 能力配置页按需发布。分别验证查询结果和写入效果，检查未发布、停用、冲突和超时。解包后核对原响应和错误。见[工具范围](docs/second-upgrade/README.md#mcp-09)及[结果验收](docs/second-upgrade/README.md#mcp-11)。
- [ ] **3 · U06**　在 enterprise-agent-lab 以 Skill 或 Workflow 按需查询日志、发布与实验记录，分别展示已核实变化、证据缺口和待验证原因。见[第 13 题](docs/second-upgrade/README.md#mcp-13)。
- [ ] **4 · U07**　Harness 独立核对工具调用、引用、错误披露与反例。语义层收益对照按施工稿延期，进度分开记录。详见[第 15～17 项](docs/second-upgrade/README.md#mcp-review)。

**验收样本。** 从同一张订单量趋势图分别手动排查和发起对话。固定样本下核对时间、指标、分组和来源。模拟 ES 超时，确认 Agent 不把缺失说成无异常。关闭 Agent 和 MCP 后工作台的独立分析仍可用。

## MCP 工具作为 Water 的观测来源 · 第二次升级接入与验收

Water 对外按 OpenAPI 发布，读取外部来源时只调用绑定的具体工具。两者独立验收。参见[第 02 题决定](docs/second-upgrade/README.md#mcp-02)和 [MCP Go 客户端待办](../../yxqdlkaf-mcp-servers/TODO.md#mcp-go-client)。Water 通过公共 Go SDK 调用网关，独立 MCP 目标的发现与调用均经过 Go MCP 服务。验证原生工具时不需要独立目标。

- [x] Infra 项目列表与详情已返回 `category_codes`，支持 `?category_code=mcp_code` 筛选，无需增加字段。
- [ ] **5 · U03、U04**　[U03 已通过定向复核](knowledge/业务语义与分析平台设计.md#upgrade-2-u03)，[U04 已完成三种来源组合的离线对账](knowledge/业务语义与分析平台设计.md#upgrade-2-u04)。正式 SDK 已锁定并核对二进制，真实网关转发证据待补。Water 后端核对来源项目 ID，检查 `category_codes` 是否包含完整标签 `mcp_code`。由绑定解析网关服务与工具，分类读取失败时禁止自动切换协议。扩展 PG、ES 已有的来源绑定编辑方式，使 HTTP 与 MCP 共用按数据集预配置的字段映射，接口属性不参与字段解析。前端不重复选择协议。见[项目标识与兼容要求](docs/second-upgrade/README.md#mcp-project)。
- [ ] **6 · U04**　标准构建已验证工具检查、调用记录及错误分类。待真实转发和现场验证。按功能绑定读取工具并校验参数与返回结构。同一服务上的其他工具不影响选择。记录来源、调用标识、时间、超时和失败。工具不可用时展示缺失，不能当作零。
- [ ] **7 · U04、U07**　U04 本地进程和合同替身通过，U07 复核真实转发。同一语义定义引用不同模块的 HTTP 与 MCP 来源，验证换来源后调用方仍只传对象、度量和时间范围。关闭 MCP 后已有独立查询可用。
