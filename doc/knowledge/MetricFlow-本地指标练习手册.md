# MetricFlow 本地指标练习手册

这次用 **dbt + MetricFlow + DuckDB** 练习指标定义、按维度查询和查看生成的 SQL。DuckDB 使用样例生成的本地文件。全程无需启动容器或部署图灵商城。继续沿用 6 GB 虚拟机一次只练一套工具的做法。

## 1. 准备虚拟环境

以下命令在 `node8` 上执行。练习用的包是 `dbt-metricflow[dbt-duckdb]==0.16.0`。本次 `node8` 报告 Python `3.14.4`。如果上一套练习容器仍在运行，先停用，再查看可用内存。

```bash
docker ps --format 'table {{.Names}}\t{{.Status}}'
free -h
python3 --version
```

如果创建虚拟环境时出现 `ensurepip is not available`，先安装与 Python 版本对应的 venv 包。本次 `node8` 的处理命令是：

```bash
apt-get update
apt-get install -y python3.14-venv
```

然后创建环境并安装依赖。如果命令执行失败，先处理该步再继续。

```bash
mkdir -p ~/metricflow-lab
cd ~/metricflow-lab
python3 -m venv .venv &&
source .venv/bin/activate &&
python -m pip install 'dbt-metricflow[dbt-duckdb]==0.16.0'
```

如果虚拟环境没有成功创建，后续的 `python`、`mf` 和 `dbt` 可能都找不到。错误提示中的 `texlive-binaries` 提供的是同名的其他命令。这次的 `mf` 由 `dbt-metricflow` 安装。[MetricFlow 官方仓库](https://github.com/dbt-labs/metricflow) · [PyPI 包与 Python 版本要求](https://pypi.org/project/dbt-metricflow/0.16.0/)

## 2. 生成样例和构建本地数据库

`mf tutorial` 生成 `mf_tutorial_project`，含 dbt 项目、DuckDB 配置、样例数据和指标定义。目录已经存在时直接复用，避免覆盖已有练习。

```bash
cd ~/metricflow-lab
source .venv/bin/activate

if [ ! -d mf_tutorial_project ]; then
  mf tutorial --yes
fi

cd mf_tutorial_project
dbt build && mf list metrics
```

- `dbt build` 把样例数据和模型建进本地 DuckDB。
- `mf list metrics` 列出模型对外提供的指标。接下来使用 `transactions`。

## 3. 验收一项指标和两种分组

先查每天的交易笔数，再显示 SQL。带 `--explain` 的命令用来读生成的查询文本。

```bash
mf query --metrics transactions --group-by metric_time --limit 5
mf query --metrics transactions --group-by metric_time --limit 5 --explain
```

再加客户所在国家，检查生成的 SQL 怎样关联两张表。

```bash
mf query --metrics transactions \
  --group-by metric_time,customer__customer_country \
  --limit 5 --explain
```

最后查询实际数据并按日期排序。本次安装的 `mf query` 使用 **`--order`**。用错 `--order-by` 会报 `No such option`。复练换版本时用 `mf query --help` 核对参数。

```bash
mf query --metrics transactions \
  --group-by metric_time,customer__customer_country \
  --order metric_time \
  --limit 10
```

## 4. 本次验收记录

| 验收内容 | 本次结果 |
| --- | --- |
| 按天查实际数据 | `node8` 已返回 `metric_time__day` 和 `transactions`，例如 2022-03-22 有 3 笔交易 |
| 查看单表 SQL | `node8` 已输出 SQL，通过 `DATE_TRUNC('day', ds)` 分天，再汇总交易笔数 |
| 增加客户国家维度 | `node8` 已输出 `LEFT OUTER JOIN`，按交易的客户标识关联客户表，并按日期和国家分组 |
| 修正排序参数 | 用同版本样例在本地复跑了 `--order metric_time`，返回按日期排列的分组结果 |

`LIMIT` 只限制行数。需要对照结果顺序时再加 `--order`。如果同一天有多个国家且需要它们也固定排列，给查询再加国家作为第二个排序条件，并按当前版本的帮助填写参数。

这次练习验证到 **选择指标与维度 → 生成 SQL → DuckDB 返回数据**。Cube 的练习通过 API 选择指标，本次通过 CLI 选择指标。交易笔数怎么算、时间列怎么取、客户表怎么关联，都由 dbt 语义模型定义。图灵商城、Water 和 MCP 接入留在后续练习。

## 5. 结束与复练

练完执行 `deactivate` 退出虚拟环境。这个样例没有后台服务需要停止，项目和 DuckDB 文件保留。下次从这里继续：

```bash
cd ~/metricflow-lab
source .venv/bin/activate
cd mf_tutorial_project
mf query --metrics transactions --group-by metric_time --limit 5
```

[dbt DuckDB 连接说明](https://docs.getdbt.com/docs/local/connect-data-platform/duckdb-setup) · [MetricFlow CLI 文档](https://docs.getdbt.com/docs/build/metricflow-commands)
