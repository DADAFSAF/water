# Water 对外接入指南

[调用方配置、在线文档与多语言生成](clients.md)

供服务端、工作台后端、MCP 和测试工具使用。先选择问题，再选择请求类型。

| 想知道什么 | HTTP | 请求 → 响应 |
|---|---|---|
| 服务能否读取发布目录 | GET /readyz | 无请求体，成功返回 200 空正文 |
| 在某一刻，哪些属性和关系记录已经可知 | POST /v1/queries | [ObservationRequest](../../testdata/lifecycle/facts-request.json) → [ObservationResponse](queries-response.json) |
| 一个对象经历了几轮开始和结束 | POST /v1/timeline | [TimelineRequest](../../testdata/lifecycle/request.json) → [History](timeline-response.json) |

两种查询都由调用方提交观测，不会自动读取 Infra、实验平台或业务表。只有 timeline 使用 publication 时才从目录读取已发布定义。查询不会保存数据。响应样例由本地 HTTP 处理器使用表中请求生成。部署旧版本时请先确认已包含对应路由，readyz 不验证接口版本。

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

## 公共类型与客户端

[字段字典](models.md)解释字段、约束和计算顺序。[OpenAPI 3.1](openapi.json) 中的 components.schemas 是跨语言类型定义。可以将文件导入支持 OpenAPI 3.1 的工具，按 operationId 生成客户端。生成后用上表的请求和响应做序列化往返测试，尤其核对复合键顺序、字段大小写和可空数组。

- Go、Java、TypeScript 调用方可根据契约生成自己的 DTO。当前没有单独发布的 SDK。请勿依赖 Water 的 internal 包。
- 工作台前端经受信任的后端调用，服务令牌留在服务端。远程连接使用 HTTPS。调用方负责任务授权和来源隔离，发送前移除凭据与无关敏感字段。
- 两个 POST 使用 Authorization 请求头，值为 `Bearer <token>`。提交单个 JSON 对象，正文最多 1 MiB，不接受未知字段、SQL 或额外 JSON。时间使用带时区的 RFC 3339 字符串。请求按样例拼写，响应按原始键名解析。
- 文档描述推荐发送的完整结构。Go 解码器可能接受省略值或大小写变体，跨语言调用不要依赖这些宽松行为。

## 失败处理

先读 HTTP 状态码。成功查询返回 JSON，默认错误为纯文本。明确发送 `Accept: application/json` 时，已匹配接口的应用错误返回 ErrorResponse，例如 `{"status":403,"code":"forbidden","message":"forbidden"}`。status 是 HTTP 状态，code 是状态对应的英文标识，message 仅供排查。未匹配路由、405 和网关错误可能仍为纯文本。

| 状态 | 排查与处理 |
|---|---|
| 400 | 检查大小、字段名、时间格式、mode、定义二选一和 UUID 格式。超过 1 MiB 也可能返回 400 |
| 401 | 检查 Bearer 令牌，避免将令牌输出到日志 |
| 403 | 令牌有效但没有该操作权限，请核对调用方配置 |
| 404 | 核对路由及部署版本。timeline 还需核对发布 UUID 与服务端配置的范围 |
| 405 | 核对 GET 和 POST |
| 422 | 排查身份、观测版本冲突、缺失证据、状态与定义不匹配或同一时间顺序不明 |
| 503 | 检查目录连接、权限与迁移。可有限重试，不能解释成没有观测 |

## 维护约定

新增公共类型或接口时，同步更新 OpenAPI、字段字典、最小请求和实际响应。变更字段名、含义或必填性前，先核对已有调用方。规划中的能力不列作已发布接口。
