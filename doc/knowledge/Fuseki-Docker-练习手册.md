# Apache Jena Fuseki Docker 练习手册

用一份小型商城知识图谱练习 **对象、关系和 SPARQL 查询**。沿用 [Docker 安装与国内镜像源配置](Malloy-Publisher-Docker-练习手册.md)。图灵商城无需部署，数据来自本手册里的固定样例。

## 1. 确认虚拟机并停用上一套工具

在虚拟机执行。一次只跑一个练习工具，保留已有容器和数据。

```bash
free -h
docker version
docker ps --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}'

for name in malloy-storefront cube-orders-demo; do
  if [ "$(docker inspect --format '{{.State.Running}}' "$name" 2>/dev/null)" = true ]; then
    docker stop "$name"
  fi
done

mkdir -p ~/fuseki-storefront-demo
cd ~/fuseki-storefront-demo
```

## 2. 下载 Fuseki 并构建练习镜像

本手册用 Apache 官方 Fuseki 发行包和 Java 21 运行时构建镜像，以便保留自带的浏览器查询页面。样例构建固定为 Fuseki `6.4.0`。复练时可从[官方发布页](https://jena.apache.org/download/index.html)选版本，并把发行包名称、校验文件及容器镜像标签一起更新。

```bash
bash <<'DOWNLOAD'
set -e
version=6.4.0
archive="apache-jena-fuseki-${version}.tar.gz"
curl -fL --retry 2 --connect-timeout 15 \
  "https://dlcdn.apache.org/jena/binaries/$archive" -o "$archive"
curl -fL --retry 2 --connect-timeout 15 \
  "https://downloads.apache.org/jena/binaries/$archive.sha512" -o "$archive.sha512"
expected=$(grep -Eo '[[:xdigit:]]{128}' "$archive.sha512" | head -n 1)
test -n "$expected"
printf '%s  %s\n' "$expected" "$archive" | sha512sum --check -
DOWNLOAD
```

若发布页已移除这一版本，可从 [Apache 历史归档](https://archive.apache.org/dist/jena/binaries/)获取同版本发行包及校验文件。

```bash
cat > Dockerfile <<'EOF'
ARG JAVA_IMAGE=eclipse-temurin:21-jre
FROM ${JAVA_IMAGE}
WORKDIR /opt/fuseki
ADD apache-jena-fuseki-6.4.0.tar.gz /opt/fuseki/
WORKDIR /opt/fuseki/apache-jena-fuseki-6.4.0
EXPOSE 3030
ENTRYPOINT ["./fuseki-server"]
EOF

cat > .dockerignore <<'EOF'
*
!Dockerfile
!apache-jena-fuseki-6.4.0.tar.gz
EOF

docker build -t fuseki-storefront-lab:6.4.0 .
```

如果基础镜像从 Docker Hub 拉取超时，可以用上次成功的国内镜像站。是否能拉取该镜像以虚拟机实测为准。

```bash
docker pull docker.1ms.run/library/eclipse-temurin:21-jre &&
docker build \
  --build-arg JAVA_IMAGE=docker.1ms.run/library/eclipse-temurin:21-jre \
  -t fuseki-storefront-lab:6.4.0 .
```

[Apache Jena Docker 文档](https://jena.apache.org/documentation/fuseki2/fuseki-docker.html)

## 3. 建一份可手算的商城数据

用 Turtle 写四种关系。一笔订单有多条明细，一条明细关联一个商品，订单可以用券，商品有名称。

```bash
cat > storefront.ttl <<'EOF'
@prefix shop: <https://example.org/storefront/> .

shop:O1001 a shop:Order ;
    shop:usesCoupon shop:WELCOME10 ;
    shop:hasLine shop:L1001A, shop:L1001B .

shop:O1002 a shop:Order ;
    shop:usesCoupon shop:VIP20 ;
    shop:hasLine shop:L1002A .

shop:L1001A a shop:OrderLine ; shop:product shop:PEN .
shop:L1001B a shop:OrderLine ; shop:product shop:NOTEBOOK .
shop:L1002A a shop:OrderLine ; shop:product shop:PEN .

shop:PEN a shop:Product ; shop:name "签字笔" .
shop:NOTEBOOK a shop:Product ; shop:name "笔记本" .
shop:WELCOME10 a shop:Coupon .
shop:VIP20 a shop:Coupon .
EOF
```

手算预期：只有 `O1001` 用了 `WELCOME10`。它有两条明细，买了签字笔和笔记本。虽然 `O1002` 也买了签字笔，但它用的是另一张券。

## 4. 启动 Fuseki

启动一个容器，堆上限设为 768 MiB，容器上限设为 2 GiB。数据文件只读挂载，每次启动从这份文件载入。练习端口只在虚拟机本机监听，用 SSH 转发访问。

```bash
docker run -d \
  --name fuseki-storefront \
  --pull=never \
  --memory=2g \
  -e JAVA_TOOL_OPTIONS=-Xmx768m \
  -p 127.0.0.1:3030:3030 \
  --mount "type=bind,source=$PWD/storefront.ttl,target=/data/storefront.ttl,readonly" \
  fuseki-storefront-lab:6.4.0 \
  --file /data/storefront.ttl /storefront

docker logs --tail 60 fuseki-storefront
docker stats --no-stream fuseki-storefront
```

Fuseki 会提供 `/storefront/sparql`。768 MiB 是 Java 堆配置，2 GiB 是容器上限，实际占用用 `docker stats` 测。[Fuseki 快速入门](https://jena.apache.org/documentation/fuseki2/fuseki-quick-start.html)

## 5. 用接口和页面做同一条查询

先保存查询，再从虚拟机调用接口。

```bash
cat > coupon-products.rq <<'EOF'
PREFIX shop: <https://example.org/storefront/>

SELECT ?order ?productName
WHERE {
  ?order a shop:Order ;
         shop:usesCoupon shop:WELCOME10 ;
         shop:hasLine ?line .
  ?line shop:product ?product .
  ?product shop:name ?productName .
}
ORDER BY ?productName
EOF

curl -fsSG http://127.0.0.1:3030/storefront/sparql \
  -H 'Accept: application/sparql-results+json' \
  --data-urlencode query@coupon-products.rq
```

应有两行，两行的订单都是 `O1001`，商品分别是「签字笔」和「笔记本」。`O1002` 不应出现。待对照的另一个结果是 `COUNT(DISTINCT ?order)` 应为 1。

想在 Windows 页面再验一遍，先在 PowerShell 打开转发，替换 `NODE8_IP`。

```powershell
ssh -N -L 3030:127.0.0.1:3030 root@NODE8_IP
```

打开 [Fuseki 查询页面](http://localhost:3030/#/dataset/storefront/query)，选择 `storefront` 数据集，把 `coupon-products.rq` 的内容粘贴进去并执行。核对页面和 API 都返回相同的两条记录，再看查询时的容器内存占用。

## 6. 停用与下次复练

```bash
docker stop fuseki-storefront
# 下次练习
docker start fuseki-storefront
```

本手册记录的是待运行的练习步骤和独立手算预期。实际验收时记录镜像版本、接口结果、页面结果和内存采样。
