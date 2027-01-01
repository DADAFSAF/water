# water 部署交接 TODO

**请本项目负责人处理。** 用真实网关复验两项目隔离与单项目回退，保留现有本地测试成果。 先对照当前分支核实已有实现，只补缺口。以下是[原待办](TODO.md)中与本次交接有关的范围，进度回填原待办。

**职责边界**　业务配置、密钥读取、初始化及业务验证由本项目负责。Infra 只处理通用发布和检查。验证时固定提交和制品版本，记录配置来源、重启前后差异及回退结果。原始命令、原始输出和关键日志按项目规则脱敏归档，说明判断依据、未验证项和关联 Case。不要把离线通过标为现场通过。

## 单个 Water 实例支持多个项目

**改造前**　Water 是公共分析服务。原服务启动时通过 `WATER_SCOPE` 固定一个项目，本机调用还共用同一个任务身份。假设实例已经服务 Ink，实验平台要查询自己的数据，即使两边使用完全相同的度量定义，也不能只靠切换请求中的项目 ID 使用这个实例。把启动配置改成实验平台会影响原来的 Ink 调用。要同时服务两边，现有方式需要分别维护实例、端口和发布配置。

**为什么要改**　接入新项目会增加部署和升级工作。更重要的是，固定范围目前也承担了数据隔离职责。直接删掉 `WATER_SCOPE`，仅按调用方填写的项目 ID 查询，会让调用方有机会读取其他项目的发布记录，甚至取消别人的任务。需要让 Water 在每次请求时确认调用方有权访问哪个项目、执行哪种操作，并让异步任务一直沿用这次确认的归属。

**预期效果**　Ink 和实验平台使用同一个 Water 地址。两个项目可以同时查询各自的同名对象、使用不同的数据来源，独立提交和取消演化任务。获得两个项目授权的调用方可以逐次选择项目。新增项目只需配置相应授权和来源绑定，无需为它另起 Water、重启已有实例或修改 Infra 部署逻辑。一次请求仍只处理一个项目，本项不提供跨项目汇总。

### 实施范围与验收进度

**状态：Water 后端已交付，现场验收待完成。** 配置加载与多项目入口已随提交 `fd7ba52` 推送到 `main`。node2 的独立 `water` 数据库已初始化，10 张表及 10 条迁移摘要已核对，`water_app` 的 28 项权限检查全部通过。换机步骤和命令输出见[数据库部署手册](../sql/README.md#node2-换机复现)。

已实现[两种入口与回退配置](external/clients.md#多项目私有入口)。本机 TestAnalysisProjectIsolation 使用临时 PG、同一网关和同名对象并发读取 store 和 ads，分别得到 13 和 29，未单独断言缓存命中。TestProjectRunAccessPinsRequestButRechecksDispatch 覆盖派发前撤销登记。Console 网关测试通过，真实会话挂载、站点迁移回退及原任务追溯仍待部署验收。实施项的勾选表示 Water 代码或配置说明已交付。现场验收项按对应场景单独勾选。

- [x] **按请求确定范围。** 由可信入口认证调用方，Water 核对其项目和操作权限。明确无项目路径的接口如何传递目标项目。缺少授权、项目不明确、路径与授权不一致或绕过可信入口时拒绝请求。不得直接信任客户端自填的请求头。保持现有本机访问边界，不恢复 Water 自建入站令牌机制。
- [x] **贯穿查询和任务。** 目录、发布版本、来源绑定、缓存和配额均按已确认的项目范围处理。提交时保存项目和调用方，后台执行、重试、查结果及取消时复核归属。调用方切换项目后，已提交任务仍归原项目。
- [x] **兼容现有部署。** 多项目模式不依赖固定的 `WATER_SCOPE`。记录单项目配置、历史任务和来源绑定的迁移与回退步骤。无法确认归属的旧记录不得向所有项目开放。同步更新接口契约和调用示例。Infra 只负责通用部署，不选择业务项目。

### 验收场景

- [ ] **同址并发查询。** 给项目 A、B 配置同名对象和相同度量，来源分别返回 10 和 20。交替及并发查询同一时间段，含缓存命中时，A 始终得到 10，B 始终得到 20，来源和发布版本各自正确。
- [ ] **任务互不干扰。** 两项目用相同幂等键提交，得到不同任务。同一项目同一调用方重试不重复创建。A 耗尽配额不影响 B。仅获 A 授权的调用方即使拿到 B 的任务 ID，也不能读取结果或取消该任务。
- [ ] **接入与越权。** 保持 A 持续查询，新增 B 授权和绑定后，无需重启即可查询 B。伪造项目头、缺少项目上下文或仅有查询权限却提交任务时均应拒绝，且不访问未授权的数据源。
- [ ] **升级与回退。** 用已有单项目数据验证迁移前后查询结果一致、原任务可追溯。回退后只能访问原授权范围。记录实际请求、脱敏响应和任务归属，完成验证后再勾选。

**企业实践对照**　[AWS SaaS Lens](https://docs.aws.amazon.com/pdfs/wellarchitected/latest/saas-lens/wellarchitected-saas-lens.pdf) 的独立资源模式用于比较每项目单独部署的成本与隔离收益。[Azure 多租户请求映射](https://learn.microsoft.com/en-us/azure/architecture/guide/multitenant/considerations/map-requests) 将请求定位和访问授权分开，可用于设计无项目路径的接口。[Grafana Loki](https://grafana.com/docs/loki/latest/operations/authentication/) 由认证代理写入租户标识，可用于核对 Water 的可信入口及防绕过要求。

关联 [CASE-WATER-0001 Water 入站令牌与项目范围耦合](external/clients.md#case-water-0001-water-入站令牌与项目范围耦合)。

### 配置切换和真实网关验收（待联调）

**背景与目标**　[网关入口](../cmd/waterd/private.go)已将 TCP 探针与 Unix Socket 业务请求分开。8096 返回 200 时，网关仍可能因套接字路径或权限不匹配而无法查询。沿用上面的本地隔离结果，现场需要证明改配置后真实调用方也能访问获准项目。

- [ ] **切换和回退。** 同一制品依次使用单项目配置、`WATER_CONFIG` 站点文件和环境覆盖。切换到网关模式时核对 `WATER_GATEWAY_SOCKET`、`WATER_INFRA_URL` 并清除固定范围。保留固定范围时应明确拒绝冲突。重启后记录实际监听入口，恢复原配置再核对单项目访问及旧任务归属。
- [ ] **分开验证两条路径。** 网关模式下 TCP 的 `GET /readyz` 可用，业务路由不能经 TCP 绕过网关。用两个真实授权会话通过网关重复查询同名对象，记录缓存命中证据和各自结果。模拟网关不可达时，区分代理连接失败、权限拒绝与业务无数据。恢复后验证原任务可追溯且跨项目取消被拒绝。

**配置生效的三种做法**　[Grafana](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/) 允许按配置项覆盖默认值，适合验证优先级。[GitLab](https://docs.gitlab.com/omnibus/settings/configuration/) 通过显式重新配置应用变更，便于追溯生效时间。[Gitea](https://docs.gitea.com/administration/config-cheat-sheet/) 以配置文件和重启为边界，便于回退。这里优先复用项目已有入口，验证重启或下一次启动后的实际行为，不增加配置中心。

**可用性验证的三种做法**　[Azure](https://learn.microsoft.com/en-us/azure/architecture/patterns/health-endpoint-monitoring) 按检查目的选择健康信号，[GitLab](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch_Synthetics_Canaries.html) 区分存活、就绪和依赖检查，[AWS CloudWatch](https://docs.gitlab.com/administration/monitoring/health_check/) 用模拟用户操作验证完整路径。项目侧保留脱敏的配置来源、版本、请求结果和恢复记录，业务验证不放入 Infra 心跳。
