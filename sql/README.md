# Water 数据库重建

此目录可单独复制到装有 PostgreSQL 客户端的机器。默认数据库名为 `water`，对象放在 `public`。以下命令从仓库根目录运行，示例使用本机 PostgreSQL 18。执行前确认主机和库名，使用有建库、建表权限的管理账号。应用运行账号另行授权。

## 空库初始化

```powershell
psql -X -h 127.0.0.1 -p 5432 -U postgres -d postgres -f sql/bootstrap-water.sql
```

[bootstrap-water.sql](bootstrap-water.sql) 供 psql 执行。它在库不存在时创建 UTF8 数据库，切换到 water，依次执行 [schema.sql](schema.sql) 和 [verify.sql](verify.sql)。三份 SQL 放在同一目录。建库单独提交，所有待执行的表迁移在同一事务中执行。脚本没有删库、清空表或插入演示数据的步骤。

使用图形数据库客户端时，先创建并连接专用 UTF8 数据库，启用自动提交，依次整份执行 `schema.sql` 和 `verify.sql`。这两个文件使用 PostgreSQL SQL，不依赖 psql 的反斜线命令。已存在的数据库也可以按这一方式更新。

## 重建后核对

| 迁移 | 表 | 用途 |
|---|---|---|
| 001 | definitions | 定义、草稿和修订号 |
| 002 | definition_versions | 不可变版本、依赖与校验结果 |
| 003 | bindings | 数据来源与字段映射 |
| 004 | publications | 发布、回退与生效时间 |
| 005 | runs | 显式留存的执行记录 |
| 006 | evidence_refs | 证据引用与摘要 |
| 007 | audit_events | 操作审计 |
| 008 | modules | 项目下的模块及有效期 |
| 009 | endpoints | 模块下的接口及有效期 |

另有 `water_migrations` 记录文件名和 SHA-256。当前共 10 张表、9 条迁移记录。核对脚本检查表、两条自增序列和当前发布唯一索引是否存在，并列出迁移记录。服务配置和运行账号见[项目说明](../README.md#postgresql-初始化与外部调用)。

重跑时跳过已登记且摘要相同的迁移。摘要冲突时停止，先核对代码版本和库的迁移历史。若单张表被误删而迁移记录还在，重跑不会找回该表或数据，请从备份恢复到新库后核对。不要删除迁移记录来强制重跑。

## 恢复已有数据

Git 中的 SQL 可以重建结构。要恢复原项目的定义、绑定、发布历史和编号，必须在数据库丢失前定期备份，备份放在仓库外的独立存储。以下 PowerShell 示例以新的库名演练恢复。请替换备份路径，使用已有目录。

```powershell
$archive = "D:/backups/water-$(Get-Date -Format yyyyMMdd-HHmmss).dump"
pg_dump -h 127.0.0.1 -p 5432 -U postgres -Fc -d water -f $archive
if ($LASTEXITCODE) { throw 'backup failed' }
```

恢复时将 `$archive` 指向已保存的备份。先在目标实例准备原有角色和必要的扩展。完整备份自带表结构，目标库应为空。恢复完成后再按需应用新迁移。

```powershell
createdb -h 127.0.0.1 -p 5432 -U postgres -T template0 -E UTF8 water_restore
if ($LASTEXITCODE) { throw 'use a new restore database' }
pg_restore -h 127.0.0.1 -p 5432 -U postgres --single-transaction --exit-on-error -d water_restore $archive
if ($LASTEXITCODE) { throw 'restore failed' }
psql -X -h 127.0.0.1 -p 5432 -U postgres -v ON_ERROR_STOP=1 -d water_restore -f sql/schema.sql -f sql/verify.sql
```

核对当前发布、模块与接口编号、应用账号和来源连接，再切换 `WATER_DSN`。外部业务库、ES、证据文件、服务凭据和集群角色需要单独备份或配置。

## Git 维护

表结构以 [migrations](../migrations/) 为准。保持已有文件名、内容和 LF 换行。增加迁移时按序追加，例如 `010_*.sql`，确保 SQL 能在事务和 PL/pgSQL 块中执行。新增或改名的表同步调整 `verify.sql` 与验收清单。

```powershell
go run ./scripts/schema
go test -count=1 ./scripts/schema
./scripts/test-catalog.ps1
```

将新增迁移、生成的 `sql/schema.sql`、核对脚本和相关测试一起提交。未同步生成文件会导致 Go 测试失败。不要提交数据库备份、凭据或真实数据。
