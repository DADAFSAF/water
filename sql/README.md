# Water 数据库重建

此目录可单独复制到装有 PostgreSQL 客户端的机器。默认数据库名为 `water`，对象放在 `public`。以下命令从仓库根目录运行，示例使用本机 PostgreSQL 18。执行前确认主机和库名，使用有建库、建表权限的管理账号。应用运行账号另行授权。

## node2 换机复现

[现场终端原文，含建库前检查、密码重设、权限、导入及完整输出](../doc/records/water-node2-postgresql.txt)。原文保留第一次空密码提示，复现时只设置一次非空密码。原机的访问规则仅作记录，换机只放行实际应用来源。以下是操作清单，上传、退出和应用表授权命令不冒充现场回执。需要恢复业务数据时先看下方备份恢复流程，空库初始化只恢复结构。

1. 在新数据库主机执行 `sudo -u postgres psql -p 5432 -d postgres`。先用 `\l` 和 `\du` 查重。仅在库和角色均不存在时执行以下整组命令。

```sql
CREATE DATABASE water OWNER postgres ENCODING 'UTF8';
CREATE ROLE water_app LOGIN;
\password water_app
REVOKE ALL ON DATABASE water FROM PUBLIC;
GRANT CONNECT ON DATABASE water TO water_app;
\c water
GRANT USAGE ON SCHEMA public TO water_app;
\q
```

2. 在 node2 执行 `mkdir -p /tmp/water-sql`。确认目录归自己所有，再从 Windows PowerShell 上传同一版本的脚本。换机时替换地址和 SSH 账号。

```powershell
scp D:\workspace-tool\water\sql\*.sql root@192.168.1.102:/tmp/water-sql/
```

3. 回到 node2 逐条执行，出错即停。比对本次使用的 schema.sql 与 verify.sql 输出，核对迁移名、摘要和表名。

```bash
ls -lh /tmp/water-sql/
sudo -u postgres psql -X -p 5432 -d water -v ON_ERROR_STOP=1 -f /tmp/water-sql/schema.sql
sudo -u postgres psql -X -p 5432 -d water -v ON_ERROR_STOP=1 -f /tmp/water-sql/verify.sql
sudo -u postgres psql -p 5432 -d water -c '\dt'
```

4. 目录读写和发布权限按 [集成测试角色](../tests/integration/catalog_test.go#L71) 设置。node2 首次授权已提交，但漏了 publications.effective_to 的 UPDATE。用应用账号检查返回 f，补授权后管理员与应用账号均实测返回 t。在 node2 执行 `sudo -u postgres psql -X -p 5432 -d water -v ON_ERROR_STOP=1` 后逐条运行。无需授予迁移表写入或库所有权。

```sql
BEGIN;
GRANT SELECT, INSERT ON public.definitions, public.definition_versions, public.bindings, public.publications TO water_app;
GRANT UPDATE (draft, draft_rev, updated_at) ON public.definitions TO water_app;
GRANT UPDATE (effective_to) ON public.publications TO water_app;
GRANT INSERT ON public.audit_events TO water_app;
GRANT SELECT (request_id, target_kind, target_ref, actor_ref, action, outcome) ON public.audit_events TO water_app;
GRANT SELECT, INSERT ON public.modules, public.endpoints TO water_app;
GRANT UPDATE (name, updated_at) ON public.modules, public.endpoints TO water_app;
COMMIT;
\pset pager off
\dp public.*
```

如果已提交其余权限，只需由 postgres 在 water 库补执行上面的 GRANT UPDATE (effective_to) 语句。切换发布时 [catalog.go](../internal/storage/postgres/catalog.go#L230) 要写入旧发布的结束时间。可单独复查，不必实际修改发布记录。

```sql
SELECT has_column_privilege('water_app', 'public.publications', 'effective_to', 'UPDATE') AS can_close;
```

5. 从应用机用 `psql -X -h 192.168.1.102 -p 5432 -U water_app -d water -W` 交互验证登录和 `SELECT count(*) FROM public.modules;`。换机时同步修改私有配置中的地址，密码不入库。

### 应用账号只读复核

在上一步的 water_app 会话执行。node2 实测输出如下，覆盖目录与发布集成测试的授权清单，不写入业务数据。

```sql
WITH checks(ok) AS (
  SELECT has_schema_privilege('public','USAGE')
  UNION ALL SELECT has_table_privilege('public.'||tbl,op)
    FROM unnest(ARRAY['definitions','definition_versions','bindings','publications','modules','endpoints']) tbl
    CROSS JOIN unnest(ARRAY['SELECT','INSERT']) op
  UNION ALL SELECT has_table_privilege('public.audit_events','INSERT')
  UNION ALL SELECT has_column_privilege('public.audit_events',col,'SELECT')
    FROM unnest(ARRAY['request_id','target_kind','target_ref','actor_ref','action','outcome']) col
  UNION ALL SELECT has_column_privilege('public.'||tbl,col,'UPDATE')
    FROM (VALUES ('definitions','draft'),('definitions','draft_rev'),('definitions','updated_at'),
                 ('publications','effective_to'),('modules','name'),('modules','updated_at'),
                 ('endpoints','name'),('endpoints','updated_at')) t(tbl,col)
)
SELECT current_user, current_database(), has_column_privilege('public.publications','effective_to','UPDATE') AS can_close,
       count(*) FILTER (WHERE ok) AS passed, count(*) AS total FROM checks;
```

```text
 current_user | current_database | can_close | passed | total
--------------+------------------+-----------+--------+-------
 water_app    | water            | t         |     28 |    28
(1 row)
```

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
| 010 | endpoints | 可选类型发布引用与属性组。升级保留旧记录，未绑定时两列为空 |

另有 `water_migrations` 记录文件名和 SHA-256。当前共 10 张表、10 条迁移记录。核对脚本检查表、两条自增序列和当前发布唯一索引是否存在，并列出迁移记录。服务配置和运行账号见[项目说明](../README.md#postgresql-初始化与外部调用)。

重跑时跳过已登记且摘要相同的迁移。摘要冲突时停止，先核对代码版本和库的迁移历史。若单张表被误删而迁移记录还在，重跑不会找回该表或数据，请从备份恢复到新库后核对。不要删除迁移记录来强制重跑。

## 恢复已有数据

Git 中的 SQL 可以重建结构。要恢复原项目的定义、绑定、发布历史和编号，必须在数据库丢失前定期备份，备份放在仓库外的独立存储。以下 PowerShell 示例以新的库名演练恢复。请替换备份路径，使用已有目录。

```powershell
$archive = "D:/backups/water-$(Get-Date -Format yyyyMMdd-HHmmss).dump"
if (Test-Path -LiteralPath $archive) { throw 'choose a new backup path' }
$partial = "$archive.$([guid]::NewGuid().ToString('N')).partial"
pg_dump -h 127.0.0.1 -p 5432 -U postgres -Fc --lock-wait-timeout=50s -d water -f $partial
if ($LASTEXITCODE) { throw 'backup failed, do not restore the partial file' }
[System.IO.File]::Move($partial, $archive)
```

示例给备份取锁预留 50 秒，可按现场维护窗口调整。超时或中断后保留临时文件供排查，重试使用新路径。只用完整备份做试恢复。

恢复时将 `$archive` 指向已保存的备份。先在目标实例准备原有角色和必要的扩展。完整备份自带表结构，目标库应为空。恢复完成后再按需应用新迁移。

```powershell
createdb -h 127.0.0.1 -p 5432 -U postgres -T template0 -E UTF8 water_restore
if ($LASTEXITCODE) { throw 'use a new restore database' }
pg_restore -h 127.0.0.1 -p 5432 -U postgres --single-transaction --exit-on-error -d water_restore $archive
if ($LASTEXITCODE) { throw 'restore failed' }
psql -X -h 127.0.0.1 -p 5432 -U postgres -v ON_ERROR_STOP=1 -d water_restore -f sql/schema.sql -f sql/verify.sql
if ($LASTEXITCODE) { throw 'verification failed, do not switch WATER_DSN' }
```

在新库开放写入前执行 `verify.sql`，校验账号需要表和两条序列的读取权限。脚本只读核对迁移 010 的接口属性约束表达式及验证状态、接口指向模块和类型发布的外键、当前发布唯一索引的键与条件，以及模块和接口的自增列。表达式按迁移生成的 PostgreSQL 形式匹配，若手工改写过等价条件，须在切换前核对差异。序列须按步长 1 递增、不循环，下一编号须高于表内最大编号且未耗尽。允许跳号。脚本不会取号或重置序列。并发写入期间不能据此判断切换是否安全。

核对当前发布、模块与接口编号及两条序列、审计事件、显式留存记录和证据引用。再用应用账号验证来源连接、历史发布和绑定，核对同一截止的结果后才切换 `WATER_DSN`。任何一步失败都保留原库，核对角色、归档和迁移后使用新空库重试。离线演练见[第八批](../doc/knowledge/业务语义与分析平台设计.md#offline-handover-review)。外部业务库、ES、证据文件、服务凭据和集群角色需要单独备份或配置。

## Git 维护

表结构以 [migrations](../migrations/) 为准。保持已有文件名、内容和 LF 换行。增加迁移时按序追加，例如 `011_*.sql`，确保 SQL 能在事务和 PL/pgSQL 块中执行。新增或改名的表同步调整 `verify.sql` 与验收清单。

```powershell
go run ./scripts/schema
go test -count=1 ./scripts/schema
./scripts/test-catalog.ps1
```

将新增迁移、生成的 `sql/schema.sql`、核对脚本和相关测试一起提交。未同步生成文件会导致 Go 测试失败。不要提交数据库备份、凭据或真实数据。
