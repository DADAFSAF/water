# 公共类型与字段字典

[接入指南](README.md) · [机器可读契约](openapi.json)

除标注可选、条件字段外，请求字段均应提供。对象标识和记录编号按字符串传递，保留前导零。以 `_us` 结尾的时间字段使用 Unix 整数微秒。其余时间字段使用 RFC 3339，例如 `2026-01-01T10:00:00Z`。

## PG 统计的归属口径

- 原归属查询省略两个归属参数，读取事实上的模块和接口。
- `structure_at_us` 是所有事实共用的结构时点。填 0 表示 Unix 纪元。
- `assignment_at_event=true` 表示逐条使用 `occurred_at_us`，与固定时点互斥。两种重分组都要求显式填写 `as_of_us`，限制可见事实与关系修订。
- 汇总在 `assignment` 中回显选用的归属参数和目标筛选前的未归属数 `missing`、冲突数 `conflicts`。分页在顶层回显归属参数。两种结果的可知截止均在顶层。
- [业务日趋势](README.md#assignment-trend)在 `previous.assignment` 和 `current.assignment` 分别返回两期的归属参数、未归属和冲突数量。两期共用顶层可知截止。
- 明细 `rows[].assignment` 保留原编号和匹配状态。唯一命中时附目标编号、`evidence_ref`、`revision` 和关系的 `available_at_us`。行上的 `available_at_us` 描述事实本身。见[关系视图与取数限制](README.md#fixed-assignment)。

## ObjectRef、KeyPart 和 Value

| 字段 | 类型 | 含义 |
|---|---|---|
| ObjectRef.Namespace | string | 身份命名空间，由接入方约定隔离范围，例如 lab |
| ObjectRef.TypeCode | string | 对象类型编码，例如 unit |
| ObjectRef.Key | KeyPart[] | 至少一项，按身份声明顺序排列。顺序变化会改变身份 |
| KeyPart.Name | string | 键名，非空且在同一身份中唯一 |
| KeyPart.Value | string | 非空键值，"01" 与 "1" 不同 |
| Value.TypeCode | string | 属性值类型编码，例如 text。调用方约定单位与编码，服务当前只检查非空 |
| Value.Text | string，可选 | 规范文本，省略时为空字符串。数字也使用文本 |
| Value.Null | boolean，可选 | 默认 false。true 表示来源明确报告空值，此时 Text 必须为空或省略 |

没有收到某属性、收到空字符串、收到显式空值是三种情况。不要用 JSON null 代替带有 Null 标志的 Value。

## ObservationRequest → ObservationResponse

| 字段 | 类型 | 含义 |
|---|---|---|
| mode | string | 请求固定为 observations |
| subject | ObjectRef | 请求和响应中的目标身份，完整匹配 Namespace、TypeCode 和有序 Key |
| as_of | 时间 | 请求和响应的可知截止时刻，包含端点 |
| facts | Fact[] | 请求可传空数组，不能省略或为 null。响应仅保留该对象可见的记录 |
| origin | string | 响应固定为 caller，说明输入由调用方提供，Water 未独立核验来源 |

### Fact

| 字段 | 类型 | 含义 |
|---|---|---|
| source | string | 稳定来源标识，例如 a。与对象命名空间分开 |
| id | string | 来源内一条逻辑记录的编号。同一记录的修正、撤回沿用原编号，新观测用新编号 |
| revision | integer | 从 1 起递增的记录版本，不能用到达顺序替代 |
| subject | ObjectRef | 记录属于哪个对象，关系的起点 |
| name | string | 属性名或有向关系名，由来源约定 |
| value | Value，条件 | 属性记录填写，不同时传 target |
| target | ObjectRef，条件 | 关系记录填写，指向另一个对象，不同时传 value |
| occurred_at | 时间 | 事实发生时间，决定历史排列位置 |
| available_at | 时间 | 此版本最早可被观察的时间，决定能否用于当时的回看 |
| evidence_ref | string | 非空证据引用，例如 a/1。由来源负责解析和授权，Water 不访问引用 |
| retracted | boolean，可选 | 默认 false。撤回时设为 true，省略 value 和 target，其余字段仍需提供 |

先排除截止时刻之后才可知的版本，再按目标对象、source、id 选最高 revision。同一版本重复提交相同内容只计一次，内容冲突返回 422。若最高版本已撤回或发生在截止时刻之后，该记录不输出，也不回退到旧版。结果依次按发生时间、来源、编号排序。不同 id 的同名属性可以并存，返回的是记录历史。空数组仅说明本批输入没有匹配记录。

<a id="published-member-fields"></a>
## PublishedMemberQuery → PublishedMemberSum

[发布声明与请求示例](README.md#published-member-sum)。路径确定项目、发布与数据集。请求体必填 `group_id`、`membership_at_us`、`sample_at_us`、`as_of_us`。多条候选需补充 `relationship_path`，声明与重试见[按发布选择路径](README.md#property-history)。含义与下表相同。字段 `origin` 为 published，其余成员、覆盖和证据沿用 MemberSumResponse 的结构。

| 字段 | 类型 | 含义 |
|---|---|---|
| HTTPSourceBinding.member_sum | 可选对象 | 发布时以 measure 和 unit 声明单一可加度量。省略时该绑定不支持求和 |
| project_id、publication_id、dataset | string | 实际读取的项目、发布 ID 与数据集 |
| binding_id、binding_digest | string | 绑定编号与包含度量、单位的绑定摘要 |
| service、contract | string | 只读服务引用及契约版本 |
| snapshot_id | string | 本次上游提供的样本编号，与 Water 发布 ID 独立 |

## MemberSumRequest → MemberSumResponse

[调用样例和验收步骤](README.md#member-sum)。响应回显请求范围，关系与样本数组仅返回所选依据。各时间均须在 JavaScript 安全整数范围内。

| 字段 | 类型 | 含义 |
|---|---|---|
| snapshot_id、group_id | string | 调用方样本编号、目标组编号 |
| measure、unit | string | 可加度量名称和目标单位 |
| membership_at_us、sample_at_us、as_of_us | integer | 选择成员的有效时点、整批取值的时点、允许看到的最后时刻 |
| relations_complete | boolean | 调用方是否确认关系集合完整，与取值覆盖分开声明 |
| links、samples | MemberLink[]、MemberSample[] | 关系修订与已解析取值，均可为空数组 |
| member_id、available_at_us、evidence_ref | string、integer、string | 两类记录共有的成员标识、可知时点、来源依据 |
| MemberLink.record_id、revision | string、integer | 成员内稳定的关系记录编号，修订在 1 到 2147483647 之间 |
| MemberLink.from_us、until_us | integer | 左闭右开，失效时点可省略 |
| MemberLink.group_id、retracted | string、boolean | 正常关系须给出组编号。撤回传 true 并省略组编号和失效时点。默认未撤回 |
| MemberSample.value、unit | string | 十进制取值文本和实际单位，单位须与目标一致才能参与计算 |
| origin | string | 响应固定为 caller |
| expected、valid | integer 或 null、integer | 关系覆盖未知时应有人数为 null。有效取值数始终给出 |
| gaps | object | missing_sample、wrong_unit、invalid_format 等原因对应的缺口数量。关系覆盖未知时，missing_sample 只统计已知入选成员中缺少可见取值的人数 |
| total | string 或 null | 精确合计。无有效成员或覆盖不足时为 null |

## TimelineRequest → History

| 请求字段 | 类型 | 含义 |
|---|---|---|
| definition | string，条件 | 内联单份 YAML，最多 16384 字节。与 publication 二选一 |
| publication | string，条件 | 发布记录 UUID，按服务端固定范围读取指定历史定义。不要传定义 ID 或版本 ID |
| values | string[] | 按定义 identity 的字段顺序给出非空键值，数量必须一致 |
| at | 时间 | 事件发生和可知的截止时刻，包含端点。此接口字段叫 at |
| events | Event[]，可选 | 同一受权来源的事件。不同来源不要混传，事件按 id 区分 |
| coverage | Coverage，可选 | 来源确认的覆盖区间。start 包含，end 不含，available_at 是确认可知的时间。三项均为时间，调用方保证区间有效 |

[内联定义示例](../../testdata/lifecycle/definition.yaml) 中 namespace 表示命名空间，subject 为对象类型，identity 为有序且不重复的键名数组，axis 是状态轴，start 和 target 是互不相同的起止状态。前三项必填。axis、start、target 按需一起提供。可选 states 列出全部允许状态，包含起止状态且不可重复。无状态轴时不支持时间线和演化。成员汇总的 member_keys、group_keys 分别规定 member_key、group_key 的 Name 顺序，每项用 Value 传值。见[状态轴与复合身份](README.md#state-identity)。

### Event

| 字段 | 类型 | 含义 |
|---|---|---|
| object | string | 单键用原始键值。复合键使用下方的身份索引字符串 |
| id | string | 事件编号，修订时保持不变 |
| revision | integer | 正整数，选择截止时刻已知的最高版本 |
| state | string | 对应定义中的 start 或 target，大小写需一致 |
| occurred_at、available_at | 时间 | 分别为事件发生时间和该版本可知时间 |
| sequence | integer，可选 | 默认 0。同一发生时刻按升序排列，存活事件的时间与序号同时重复会返回 422 |
| snapshot | boolean，可选 | 默认 false。true 表示只观测到状态，不能用快照时间充当准确的变化边界 |
| retracted | boolean，可选 | 默认 false。最高可见版本为 true 时排除事件 |

复合键示例中，object 的字符串内容如下。作为 JSON 字段发送时由客户端再次进行字符串转义。

```json
{"Namespace":"lab","TypeCode":"unit","Key":[{"Name":"zone","Value":"01"},{"Name":"id","Value":"x"}]}
```

当前实现逐字匹配 Go ObjectRef.Index 的紧凑 JSON。必须保留大小写、字段顺序和 Go JSON 转义规则，包括对小于号、大于号、与号的转义。不要用分隔符自行拼接。

### History 与 Round

| 响应字段 | 类型 | 含义 |
|---|---|---|
| Subject | ObjectRef | 根据定义与 values 还原的对象 |
| At | 时间 | 查询截止时刻 |
| IDs | string[] 或 null | 按发生时间和序号排列的可见事件编号，无记录时可能为 null |
| Rounds | Round[] 或 null | 观测到的轮次，可缺起点或终点，无轮次时可能为 null |
| Round.Start、Round.End | 时间 | 该轮实际观测到的开始与结束边界 |
| Coverage | 对象 | 返回键名为 Start、End、available_at。未提供或尚不可知时均为零时间 |

零时间 `0001-01-01T00:00:00Z` 表示缺少边界或确认信息。不要据此计算持续时间，也不要用查询时刻补齐结束时间。


属性历史字段与时间约束见[属性历史与来源冲突](README.md#property-history)。
