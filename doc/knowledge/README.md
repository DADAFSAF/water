# Water 故障知识库

[归档规则](rules.md) · [新建模板](case-template.md) · [CASE-WATER-0001 Water 入站令牌与项目范围耦合](../external/clients.md#case-water-0001-water-入站令牌与项目范围耦合)

沿用 Infra 规则基线 4857414，按本仓职责分类。先查历史和独立案例，按根因归入一个目录。新条目保留完整标题、编号、状态与证据链接。历史案例沿用原编号和入口，未独立归档的不推断验证状态。

## 分类

| 目录 | 主要职责 |
| --- | --- |
| `catalog` | 项目引用、目录、语义定义与发布 |
| `source` | 来源能力、字段映射、HTTP、MCP、PG 与 ES 读取 |
| `evolution` | 身份、时间、状态变化、轨迹和 Yi 交互 |
| `analysis` | 统计、趋势、派生指标、证据与复核 |
| `transport` | HTTP、CLI、OpenAPI、调用范围和错误回执 |
| `runtime` | 异步任务、取消、超时、并发与恢复 |
| `storage` | PostgreSQL、迁移与历史兼容 |
| `delivery` | 构建、依赖、制品与部署交接 |

## 案例索引

- transport · [CASE-WATER-0001 Water 入站令牌与项目范围耦合](../external/clients.md#case-water-0001-water-入站令牌与项目范围耦合)

- runtime · [CASE-WATER-0002 可选来源配置错误阻止 Water 启动](CASE-WATER-0002.md)

- transport · [CASE-WATER-0003 Water 默认权限缺少目录和演化操作](CASE-WATER-0003.md)

- evolution · [CASE-WATER-0004 默认 HTTP 入口拒绝已配置轨迹的演化请求](CASE-WATER-0004.md)

- evolution · [CASE-WATER-0005 同步演化丢失来源错误码和页面重复恢复无效提交](CASE-WATER-0005.md)

- evolution · [CASE-WATER-0006 已保存演化配置绕过异步任务转发](CASE-WATER-0006.md)
