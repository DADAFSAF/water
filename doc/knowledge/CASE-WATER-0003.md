# CASE-WATER-0003 Water 默认权限缺少目录和演化操作

Water 默认能查询和读取时间线，但目录及演化接口在标准入口下会因缺少权限返回 403。检查内置 application.yml 可见 permissions 示例为注释。对照 transport.newClients 的初始值，只有 Queries 和 Timeline 为 true。

内置 application.yml 现在明确开启四项权限。覆盖来源及操作级校验保持原有规则。TestEmbeddedDeploymentSettings 在仓库外的临时目录清除权限覆盖后，通过实际客户端装配检查四项默认权限。

```powershell
go test ./cmd/waterd ./internal/transport -count=1
go vet ./cmd/waterd ./internal/transport
```

两包测试及 vet 通过。部署后页面复验仍待现场执行。
