# CASE-WATER-0002 可选来源配置错误阻止 Water 启动

## 现象与判断

Water 自身的数据库可用时，HTTP、ES、MCP、分析 PG 或演化 PG 中任一可选来源的设置不合法，旧入口仍会在监听 HTTP 前返回错误。启动链路中 `configureClients` 与 `serveConfigured` 直接返回来源装配失败。故障发生在配置解析阶段，不能用探测外部服务连通性来确认。

## 修复与验证

各可选来源独立装配。验证失败时仅记录来源类型，并保留其他已经注册的来源。Water DSN、操作权限和实际监听仍使用原有错误处理。

执行过的回归命令如下。

```powershell
go test ./cmd/waterd ./internal/transport ./internal/source/... -count=1
go vet ./cmd/waterd ./internal/transport
```

另用当前代码构建临时 waterd，使用 node2 的 Water 配置。测试进程中把 WATER_HTTP_SOURCES、WATER_ES_SOURCES、WATER_MCP_SOURCES、WATER_PG_SOURCES 和 WATER_EVOLUTION_SOURCE 设为 invalid。对本机临时端口请求 GET /readyz，得到以下输出摘录。

```text
water_optional_source_unavailable source=http
water_optional_source_unavailable source=mcp
water_optional_source_unavailable source=elasticsearch
water_optional_source_unavailable source=evolution_postgres
water_optional_source_unavailable source=analytics_postgres
readyz 200
```

这次涵盖监听与 Water 自身数据库就绪。受影响来源保持不可用。页面保存、按请求加载、在线配置更正后恢复，以及真实部署仍待验收。

复验后续变更时，对同一个临时进程依次请求 GET /readyz、GET /openapi.json 和 POST /v1/queries（空对象）。前两次分别返回 200 且来源日志为空。业务请求返回 400 后出现五项来源不可用日志，再次请求 GET /readyz 仍返回 200。

进一步调整后，重复前述坏来源配置实验。真实 waterd 进程返回以下结果。空查询被请求校验拒绝，所有来源均未被打开。分析 PG 与演化 PG 的延迟加载、复用和退出时清理由 TestDeferredSourceOpensOnlyOnUse 覆盖。

```text
readyz=200 openapi=200 query_validation=400 readyz_after_query=200 unrelated_sources_opened=0
```
