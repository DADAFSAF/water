# CASE-WATER-0006 已保存演化配置绕过异步任务转发

原无项目运行配置页执行保存的演化请求时不发送异步头。Console 服务端网关也只为 /v1/tasks/evolution 保留这两个头，因此即使页面添加异步头，运行保存配置仍可能变成同步执行。

将保存配置的演化执行地址和原演化提交地址接入同一操作白名单与异步头转发。目录权限允许保存配置，执行演化单独使用演化权限。配置页收到 202 后显示 run_id，轮询原任务并允许取消。受理结果不明时继续使用同一请求键。找不到回执时提示任务可能过期或服务已重启。

实际验证命令如下。

```text
go test -tags=integration ./tests/integration -run '^Test(StandaloneOperationConfig|ListingWaterd)$' -count=1 -v
node --test tests/water-gateway.test.mjs tests/water-proxy.test.mjs
```

临时 PostgreSQL 验证保存的演化配置返回 202，同键重试返回相同 run_id，现有状态与取消接口可用。网关和代理测试 6 项通过，70 秒超时用例本轮未启用。Vue 类型和定向 ESLint 通过。正式网关与业务来源待在部署环境复验。
