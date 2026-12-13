# 公共类型与字段字典

[接入指南](README.md) · [机器可读契约](openapi.json)

除标注可选、条件字段外，请求字段均应提供。对象标识和记录编号按字符串传递，保留前导零。时间字段使用 RFC 3339，例如 `2026-01-01T10:00:00Z`。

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

## TimelineRequest → History

| 请求字段 | 类型 | 含义 |
|---|---|---|
| definition | string，条件 | 内联单份 YAML，最多 16384 字节。与 publication 二选一 |
| publication | string，条件 | 发布记录 UUID，按服务端固定范围读取指定历史定义。不要传定义 ID 或版本 ID |
| values | string[] | 按定义 identity 的字段顺序给出非空键值，数量必须一致 |
| at | 时间 | 事件发生和可知的截止时刻，包含端点。此接口字段叫 at |
| events | Event[]，可选 | 同一受权来源的事件。不同来源不要混传，事件按 id 区分 |
| coverage | Coverage，可选 | 来源确认的覆盖区间。start 包含，end 不含，available_at 是确认可知的时间。三项均为时间，调用方保证区间有效 |

[内联定义示例](../../testdata/lifecycle/definition.yaml) 中 namespace 表示命名空间，subject 为对象类型，identity 为有序且不重复的键名数组，axis 是状态轴，start 和 target 是互不相同的起止状态。六项都需要填写。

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
