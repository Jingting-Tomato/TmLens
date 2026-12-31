# TmLens Docker / 飞牛 fnOS 部署说明

Docker 版本把服务端、前端、Linux Agent 安装包以及所需的数据库镜像打包成一套编排，无需 systemd，数据落在宿主机目录中。

## 一、Docker Compose

### 1. 默认版（PostgreSQL 日志后端，轻量）

在项目根目录执行：

```bash
docker compose up -d --build
```

- 访问：`https://<主机IP>:20443`（首次启动自动生成自签证书，浏览器提示不受信任可继续访问；证书持久化在数据卷 `tls/` 目录）
- 管理员：`admin` / `Admin@123.`（首次登录强制改密）
- syslog 接入：宿主机 `514/udp`、`514/tcp` → 容器 `514`
- 数据卷：`pgdata`（PostgreSQL）、`lldata`（归档 / 授权 / 监控数据）
- 修改端口或数据库密码：创建 `.env`，例如：

```env
TMLENS_PORT=20443
TMLENS_SYSLOG_PORT=1514
POSTGRES_PASSWORD=请改成强密码
TZ=Asia/Shanghai
```

### 2. 完整功能版（ClickHouse 日志后端，与离线安装版口径一致）

```bash
docker compose -f docker-compose.ch.yml up -d --build
```

额外启动 `clickhouse/clickhouse-server:24.8-alpine`（`default` 用户密码 `loglens`），日志明细读写走 ClickHouse，元数据仍在 PostgreSQL。NAS / 小内存主机建议用默认版。

### 3. 使用导出的离线镜像包（不构建源码、不联网拉镜像）

```bash
# 离线包内含 tmlens、postgres、clickhouse 三个镜像及完整功能 compose
tar -xzf tmlens_docker_full_x86_v1.9.28.tar.gz
cd tmlens_docker_full_v1.9.28
for f in images/*.tar.gz; do docker load -i "$f"; done
docker compose -f docker-compose.ch.yml up -d   # 或 docker compose up -d（轻量版）
```

镜像内已包含服务端二进制和 Linux Agent 安装包（`/app/release`，x86_64 / ARM64），平台「Agent 管理 → 客户端下载」的一键远程安装与「主机升级」在容器中可直接使用。一键远程安装由平台 SSH 到目标 Linux 服务器执行，不向用户展示脚本文件；安装与升级地址自动使用宿主机直连端口（`https://<主机IP>:20443`），syslog 引导按宿主机对外映射端口展示（飞牛版 `5514`）。

### 4. 说明与限制

- 镜像默认同时监听内部 HTTP `8080`（仅容器内健康检查用）与 HTTPS `8443`，compose 将宿主机 `20443` 映射到 `8443`；如需换成正式证书，把证书/私钥挂载到 `/data/loglens/tls/server.crt`、`/data/loglens/tls/server.key` 并重启容器即可。
- 容器内默认开启 syslog `0.0.0.0:514`；如不需要映射，可从 `ports` 和 `SYSLOG_UDP`/`SYSLOG_TCP` 环境变量中去掉或设为 `off`。
- 平台「版本更新」在容器环境中不支持原地替换二进制；升级请更换镜像 tag 并重建容器，数据卷保留。
- 当前镜像为 `linux/amd64`；ARM 设备需自行用 `docker buildx` 重新构建。

## 二、飞牛 fnOS 应用（.fpk，离线完整版）

`deploy/fnos/tmlens/` 是飞牛 Docker 应用模板工程，生成的 `tmlens_fnos_x86_v1.9.28.fpk` 位于 `dist-packages/`。

### 工作原理（重要）

应用**不使用** `docker-project` 资源：飞牛安装阶段一旦看到 `docker-project` 就会直接按 compose 拉镜像，内置镜像来不及导入，且依赖外网访问 `registry-1.docker.io`。因此：

- `config/resource` 为 `{}`；`config/privilege` 以 root 运行宿主脚本；
- `cmd/main` 自行管理完整生命周期（`start` 先导入包内三套镜像再 `docker compose up -d`，`stop` 停容器，`status` 检查三个容器）；
- `cmd/install_callback`、`cmd/upgrade_callback` 导入内置镜像；`cmd/install_init` 在全新安装时清掉旧版残留数据；`cmd/uninstall_init` / `cmd/uninstall_callback` 移除容器、网络、镜像并彻底清理应用数据；
- compose 中所有镜像设 `pull_policy: never`，全程零外网请求。

### 包内包含（与离线安装版功能一致）

| 镜像 | 用途 |
| --- | --- |
| `tmlens/tmlens:1.9.28` | 服务端 + Web 前端 + Linux Agent 安装包（x86_64 / ARM64） |
| `postgres:16-alpine` | 管理数据库（配置、规则、资产、监控元数据） |
| `clickhouse/clickhouse-server:24.8-alpine` | 日志数据库（默认启用 `LOGLENS_LOG_BACKEND=clickhouse`） |

功能覆盖：日志采集（syslog / 文件 / Agent）、解析与规则、主机监控、安全告警、资产发现、数据清理、导出等。

### 安装

1. 打开 fnOS Web 管理界面 → 应用中心 → 手动安装，选择 `tmlens_fnos_x86_v1.9.28.fpk`；
2. 安装时会导入包内自带的三个镜像，无需设备联网拉取；
3. 启动应用，从飞牛桌面/应用中心图标直接打开（统一网关 HTTPS，路径 `/app/com-jingting-tmlens`，由飞牛平台托管证书）；直连 `https://<NAS_IP>:20443` 使用应用自签证书，供 Agent 与备用访问；
4. 默认管理员 `admin` / `Admin@123.`，首次登录强制改密；
5. syslog 映射在宿主机 `5514/udp`、`5514/tcp`，设备配置 syslog 服务器时填 NAS 地址和 `5514`。

### 数据目录

- TmLens 数据（归档 / 授权 / 监控）：`${TRIM_PKGVAR}/data` → `/data/loglens`
- PostgreSQL：`${TRIM_PKGVAR}/pgdata`
- ClickHouse：`${TRIM_PKGVAR}/chdata`
- 运行日志：`${TRIM_PKGVAR}/tmlens-fnos.log`
- 卸载应用会停止并移除容器、网络与内置镜像，并彻底删除上述数据目录（重新安装为全新状态，管理员恢复为 `admin` / `Admin@123.`）。
- 飞牛版服务端以 `LOGLENS_FNOS=1` 运行：系统设置内只展示 HTTPS 20443 访问入口，网络、时间、SSH、端口与证书均由飞牛系统统一管理，应用内不提供修改。
- 桌面入口通过飞牛统一网关暴露：`app/ui/config` 声明 `gatewayPrefix=/app/com-jingting-tmlens`、`gatewaySocket=tmlens.sock`，compose 仅挂载 `${TRIM_APPDEST}` 用于创建 Socket（`LOGLENS_PATH_PREFIX`、`LOGLENS_UNIX_SOCKET`），服务端同时监听该 Unix Socket 并在收到网关前缀请求时剥离前缀、重写入口资源地址。

### 重新打包

```bash
# 1. 构建/更新三个镜像并导出到 deploy/fnos/tmlens/app/docker/
#    tmlens-image.tar.gz / postgres-image.tar.gz / clickhouse-image.tar.gz
# 2. 同步修改 manifest、app/ui/config、app/docker/docker-compose.yaml、cmd/* 中的版本或端口
cd deploy/fnos && bash build_fpk.sh
```

> `--nosign` 生成的是无签名调试包，适合本机手动安装；提交飞牛应用中心上架需要申请开发者证书并签名。fnOS 应用包当前为 `platform=x86`，与内置 `amd64` 镜像一致。

## 三、常见问题

- **20443 打不开 / 证书提示**：首次启动会自动生成自签证书，浏览器提示「连接不是私密连接」时选择「高级 → 继续访问」即可；正式环境可把证书挂载到 `/data/loglens/tls/server.crt` 与 `server.key` 后重启容器。
- **端口被占用**：在 `.env` 中设置 `TMLENS_PORT`、`TMLENS_SYSLOG_PORT` 后重新 `docker compose up -d`。
- **升级**：替换镜像 tag 并重建容器，数据卷 `pgdata`/`chdata`/`lldata` 保留。
- **卸载**：`docker compose down` 仅移容器；需要清空数据时同时删除对应数据卷。
