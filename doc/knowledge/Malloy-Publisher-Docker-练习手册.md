# Malloy Publisher 电商语义层练习

在一台约 6 GB 内存的 Linux 虚拟机上，用 Docker 跑 Malloy Publisher 的 `storefront` 样例。一次只启动一套工具。跳过实际所需内存接近或超过 6 GB 的方案。本次使用样例自带的 DuckDB 数据，图灵商城和 Water 接入留待后续练习。

以下 Linux 命令在虚拟机上执行。本次用的是 `node8` 的 root 终端。普通用户执行 Docker 和系统配置命令时按需使用 `sudo`。

## 1. 安装 Docker Engine 和 Compose

先看系统和已有安装。

```bash
cat /etc/os-release
free -h
df -h /
docker version
docker compose version
```

如果 Docker 和 Compose 已经正常运行，跳到第 2 节。下面是 **Ubuntu / Debian** 的安装命令。

```bash
bash <<'DOCKER_INSTALL'
set -e

. /etc/os-release
case "$ID" in
  ubuntu) distro=ubuntu; codename="${UBUNTU_CODENAME:-$VERSION_CODENAME}" ;;
  debian) distro=debian; codename="$VERSION_CODENAME" ;;
  *) echo "此命令只适用于 Ubuntu 和 Debian，当前系统是 $ID"; exit 1 ;;
esac

sudo apt-get update
sudo apt-get install -y ca-certificates curl
sudo install -m 0755 -d /etc/apt/keyrings
sudo curl -fsSL "https://download.docker.com/linux/$distro/gpg" \
  -o /etc/apt/keyrings/docker.asc
sudo chmod a+r /etc/apt/keyrings/docker.asc

sudo tee /etc/apt/sources.list.d/docker.sources >/dev/null <<EOF
Types: deb
URIs: https://download.docker.com/linux/$distro
Suites: $codename
Components: stable
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/docker.asc
EOF

sudo apt-get update
sudo apt-get install -y docker-ce docker-ce-cli containerd.io \
  docker-buildx-plugin docker-compose-plugin

sudo systemctl enable --now docker
sudo docker version
sudo docker compose version
DOCKER_INSTALL
```

其他发行版按对应的 Docker 官方安装说明执行。[Ubuntu](https://docs.docker.com/engine/install/ubuntu/) · [Debian](https://docs.docker.com/engine/install/debian/) · [其他发行版](https://docs.docker.com/engine/install/)

## 2. 配置国内镜像源

下面是本次练习记录的 `node8` 配置，原文件路径为 `/etc/docker/daemon.json`。

```json
{
  "registry-mirrors": [
    "https://docker.m.daocloud.io",
    "https://hub-mirror.c.163.com",
    "https://ipo8033o.mirror.aliyuncs.com"
  ]
}
```

编辑已有配置时先备份，再合并 `registry-mirrors`，保留其他键。首次配置且文件不存在时，可直接将上面的 JSON 保存到该路径。

```bash
if [ -f /etc/docker/daemon.json ]; then
  cp -a /etc/docker/daemon.json "/etc/docker/daemon.json.bak.$(date +%Y%m%d-%H%M%S)"
fi
```

保存配置后校验并重载。随后跑一个小镜像检查容器能否正常启动。

```bash
dockerd --validate --config-file=/etc/docker/daemon.json &&
systemctl reload docker &&
docker info --format '{{json .RegistryConfig.Mirrors}}'
docker run --rm hello-world
```

`docker info` 能确认 Docker 加载了哪些源。各源能否提供特定镜像，要以拉取结果为准。[Docker 镜像加速说明](https://docs.docker.com/docker-hub/image-library/mirror/)

## 3. 拉取 Publisher 镜像

本次实际拉取成功的镜像地址如下。显式写出镜像站地址，可以直接复现本次的拉取路径。

```bash
docker pull docker.1ms.run/ms2data/malloy-publisher:latest
docker image inspect docker.1ms.run/ms2data/malloy-publisher:latest \
  --format '{{.Id}} {{join .RepoDigests ", "}}'
```

官方发布名称是 `ms2data/malloy-publisher`。记录实际版本和镜像摘要，方便以后复验。本次运行从状态接口确认版本为 `0.26.3`，当时镜像列表显示磁盘用量约 1.66 GB，内容大小约 387 MB。[Publisher 官方 Docker 说明](https://github.com/malloydata/publisher/blob/main/packages/server/README.docker.md)

| 本次遇到的提示 | 判断 |
| --- | --- |
| `registry-1.docker.io` 的 443 端口超时 | 请求镜像清单时连接失败，尚未下载镜像层 |
| 轩辕提示免费节点繁忙 | 当前请求被该镜像站拒绝 |
| DaoCloud 提示镜像不在白名单 | 该站未提供这个镜像 |
| `docker images` 里有镜像，`docker ps -a` 里没有容器 | 镜像已下载，继续下一节创建容器 |

## 4. 准备样例并启动容器

在新目录首次练习时创建配置。已有 `publisher.config.json` 时先核对内容，可直接复用这一文件。

```bash
mkdir -p ~/malloy-storefront-demo
cd ~/malloy-storefront-demo

cat > publisher.config.json <<'EOF'
{
  "environments": [
    {
      "name": "examples",
      "packages": [
        {
          "name": "storefront",
          "location": "https://github.com/malloydata/publisher/tree/main/examples/storefront"
        }
      ],
      "connections": []
    }
  ]
}
EOF
chmod a+r publisher.config.json
```

只启动一个 Publisher 容器。内存上限设为 3 GiB，端口绑定在虚拟机本机地址。样例和缓存保存在命名卷里。

```bash
docker run -d \
  --pull=never \
  --name malloy-storefront \
  --memory=3g \
  -e PUBLISHER_MCP_HOST=0.0.0.0 \
  -p 127.0.0.1:4000:4000 \
  -p 127.0.0.1:4040:4040 \
  --mount "type=bind,source=$PWD/publisher.config.json,target=/publisher/publisher.config.json,readonly" \
  -v malloy_storefront_data:/publisher/publisher_data \
  docker.1ms.run/ms2data/malloy-publisher:latest
```

`--pull=never` 使用本机已下载的镜像。容器首次加载样例还需要访问 GitHub。容器如果已存在并处于停止状态，用 `docker start malloy-storefront` 即可继续练习。

## 5. 检查服务状态和内存

```bash
docker ps -a --filter name=malloy-storefront
docker logs --tail 50 malloy-storefront
curl -sS http://127.0.0.1:4000/api/v0/status
docker stats --no-stream malloy-storefront
```

- 首次启动时可能返回 `initializing`，`packages` 暂时为空。用 `docker logs -f --tail 50 malloy-storefront` 看加载进度。按 Ctrl+C 只退出日志查看。
- 服务验收时检查容器为 `Up`，状态为 `serving`，`examples` 下有 `storefront`，`loadErrors` 为空或缺省。若卡在初始化，检查日志里的 GitHub 下载和加载错误。
- 本次初始化时实测约 **449.9 MiB / 3 GiB**。这是一次启动期采样。做容量判断时在运行查询前后各看一次 `docker stats`，并用 `free -h` 看虚拟机剩余内存。[Publisher 状态说明](https://github.com/malloydata/publisher/blob/main/docs/deployment.md)

## 6. 打开页面并验收语义查询

在 Windows 的 PowerShell 中开 SSH 转发，将 `NODE8_IP` 改成虚拟机地址。这个终端在使用页面期间保持开启。REST 页面走 4000，4040 留给后续的 MCP 练习。

```powershell
ssh -N -L 4000:127.0.0.1:4000 -L 4040:127.0.0.1:4040 root@192.168.1.108
```

1. 打开 [Storefront 模型](http://localhost:4000/examples/storefront/storefront.malloy)，在 **Source** 中选择 `order_items`。
2. 在 **Views** 找到 `by_category`，添加视图并点击 **Run**。验收结果是按商品类别展示销售额。
3. 清空查询后手动组一次。把 `category` 加到 **Group By**，把 `total_sales` 加到 **Aggregate**，运行并对照结果。
4. 点结果区的 **SQL**，核对类别由商品关系取得，销售额按明细销售价格汇总。再试 `order_count` 和 `order_item_count`，比较按订单去重的计数和明细条数。

本次截图已看到 `by_category` 的柱状结果，证明电商样例已能查询。MCP 调用和图灵商城接入属于后续练习。[Explorer 操作说明](https://docs.malloydata.dev/documentation/user_guides/publishing/explorer) · [样例指标定义](https://github.com/malloydata/publisher/blob/main/examples/storefront/storefront.malloy)

## 7. 练完停用

在换别的工具前停止当前容器。后面再练时启动同一个容器。

```bash
docker stop malloy-storefront
# 下次使用
docker start malloy-storefront
```
