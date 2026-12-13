# 调用方配置与代码生成

[接入指南](README.md) · [字段字典](models.md) · [OpenAPI](openapi.json)

## 接入流程

1. Water 管理员决定调用方可用的操作与发布范围。每个后端使用独立随机令牌。
2. 调用方在自己的环境中配置 WATER_BASE_URL 和 WATER_TOKEN。地址示例为 http://127.0.0.1:8096，跨机器通过 HTTPS 代理访问。禁止在浏览器或代码仓库中分发服务令牌。
3. 访问 GET /docs 查看本机内置 Swagger UI，试调已关闭。GET /openapi.json 返回此次构建的契约。两个入口均免鉴权，必要时在网关限制可访问范围。不要在页面输入密钥。
4. 下载并固定契约版本。由消费方选择生成器，生成代码保留在消费方。升级时用接入指南中的样例验证字段大小写、时间和空值。
5. 调用时携带 Authorization Bearer 令牌。按 HTTP 状态判断成败。服务只处理提交的观测，来源授权由调用方负责。

## Water 服务端配置

WATER_DSN 仍必填。认证配置选择一种，修改后重启。

- 兼容模式使用 WATER_TOKEN 和 WATER_SCOPE，允许两种查询。
- 多调用方模式只设置 WATER_CLIENTS，值为下列 JSON 数组。数组中每个 token 都要替换为独立的随机密钥，至少 32 字节，不含空白。通过受保护的配置注入。不要同时配置旧变量。

```json
[
  {"name":"console-backend","scope":"lab","token":"<secret-A>","queries":true,"timeline":true},
  {"name":"observer","scope":"lab","token":"<secret-B>","queries":true,"timeline":false}
]
```

name 是唯一的服务标识。queries 授权 POST /v1/queries，timeline 授权 POST /v1/timeline。未配置的权限默认关闭，至少启用一项。scope 限制发布 UUID 的目录读取，不证明内联定义或调用方提供的数据属于该范围。令牌与名称均不可重复。失效令牌返回 401，有效令牌越权返回 403。

## 生成与调用

以下命令在调用方仓库根目录运行，使用空的输出目录。PowerShell 先拉取契约。

```powershell
Invoke-WebRequest "$env:WATER_BASE_URL/openapi.json" -OutFile water.json
uvx --from openapi-python-client==0.27.1 openapi-python-client generate --path water.json --output-path water_client --meta none
bunx openapi-typescript@7.10.1 water.json -o water.d.ts
```

Python 生成客户端和模型，调用项目需安装 httpx、attrs 和 python-dateutil。以下代码使用[观测请求](../../testdata/lifecycle/facts-request.json)，将样例复制到当前目录。

```python
import json
import os
from pathlib import Path
from water_client import AuthenticatedClient
from water_client.api.default import query_observations
from water_client.models import ObservationRequest

body = ObservationRequest.from_dict(json.loads(Path("facts-request.json").read_text("utf-8")))
with AuthenticatedClient(base_url=os.environ["WATER_BASE_URL"],
                         token=os.environ["WATER_TOKEN"]) as client:
    response = query_observations.sync_detailed(client=client, body=body)
    if response.status_code != 200:
        raise RuntimeError(f"Water HTTP {response.status_code}")
    print(response.parsed)
```

TypeScript 命令只生成类型。以下函数在服务端调用，base 为不含尾斜杠的地址。

```typescript
import type { components } from "./water";
type Models = components["schemas"];

export async function observe(base: string, token: string, body: Models["ObservationRequest"])
  : Promise<Models["ObservationResponse"]> {
  const result = await fetch(base + "/v1/queries", {
    method: "POST", signal: AbortSignal.timeout(5000),
    headers: { Authorization: "Bearer " + token,
               "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(body)
  });
  if (!result.ok) throw new Error("Water HTTP " + result.status);
  return result.json();
}
```

生成工具不一定将 oneOf 等互斥条件落实到语言类型中。服务端仍会校验。其他语言可选择支持 OpenAPI 3.1 的生成器，当前仅验证上述两种生成方式。

## 契约维护

在 Water 仓库执行以下命令。最后一条使用先前发布的契约作为基线。

```powershell
uv run --no-project --with openapi-spec-validator==0.7.2 --with jsonschema==4.25.1 python scripts/check_contract.py
go test ./internal/transport
go run github.com/oasdiff/oasdiff@v1.11.7 breaking previous.json doc/external/openapi.json --fail-on ERR
```

CI 校验结构、请求和响应样例，并对有历史契约的基线检查破坏性差异。首次引入契约时没有可比较的历史版本。业务含义和时间规则的变化仍需人工复核。
