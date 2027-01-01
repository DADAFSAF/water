# Water 项目选择与配置流程

## 项目归属

Infra 维护项目 ID、名称、分类及登记状态。Water 不维护项目目录，也不保存页面勾选状态。项目资料按需从 Infra 已有的项目登记接口读取。

## 页面操作

1. 打开 Water 页面时，通过现有 Infra 接入路径读取 `GET /infra/api/project-registrations`，展示可选项目。
2. 用户在页面选择项目。前端在需要项目范围的 Water 操作中传递所选 `project_id`。Water 将这个 ID 用作请求范围及归属引用。项目资料以 Infra 返回为准。
3. 在项目下创建模块时，沿用 `modules.project_id` 保存模块所属的项目引用。接口继续通过 `endpoints.module_id` 归属模块。选择项目本身不写 Water 数据库，无需新增表。

## 启动与部署

Water 自行管理启动所需的服务配置。目标设计取消项目选择对 `WATER_SCOPE`、`WATER_GATEWAY_SOCKET` 和 `WATER_INFRA_URL` 的启动依赖。Infra 负责通用打包部署并提供现有项目登记接口。默认回环入口已可在无项目配置下启动。旧固定范围与套接字入口仍可用于现有部署。无项目运行配置有单独页面入口，并从 Water 数据库读取。生产网关与 Infra 的部署联调另验。
