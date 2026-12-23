# TmLens · 日志分析与主机监控平台

自托管的日志采集、解析、主机监控与安全告警平台。单二进制服务端、单二进制 Agent，覆盖 **Linux / Windows / macOS**，内置 Web 控制台与完整规则库，开箱即用。

- **Web 控制台**：`https://<主机IP>:20443`（内置 HTTPS，首次访问需确认自签证书）
- **默认管理员**：`admin` / `Admin@123.`（首次登录强制修改密码）
- **syslog 接入端口**：`5514`（UDP/TCP，飞牛版）；Docker 默认 `514`，可通过 `TMLENS_SYSLOG_PORT` 修改
- **当前版本**：`1.9.28`

> 社区版永久免费，默认提供 50 个资产授权。商业授权仅由作者本人签发，联系邮箱：**wenkee@foxmail.com**。

---

## 功能概览

| 模块 | 说明 |
| --- | --- |
| 日志采集 | syslog（UDP/TCP）、文件尾随（轮转安全）、systemd journal、Windows 事件日志、HTTP 直推、Kafka、API 拉取 |
| 日志解析 | syslog RFC3164/RFC5424、JSON、journald、Windows 事件等；内置 90+ 规则库与解析器，支持字段映射、中文事件归类、在线检索/导出 |
| 主机监控 | CPU、内存/交换、负载、磁盘、网卡、进程 Top5、TCP 连接、运行时长，实时/历史曲线 |
| 安全告警 | 日志滑动窗口、指标持续阈值、主机离线、资产新增端口；冷却去重、认领处置、Webhook 通知（企微/钉钉/飞书/通用 JSON） |
| 事件中心 | 内置事件归类与订阅，事件聚合、统计与溯源 |
| 资产管理 | 资产台账、设备类型/编号、启用/停用与授权额度联动、nmap 存活与端口扫描 |
| 平台能力 | 配置备份与自动备份、数据保留与清理、日志归档、六平台 Agent 一键安装与升级、HTTPS 访问、角色权限 |

更多技术细节见 [`docs/`](docs/)：设计说明、接口协议、Docker / 飞牛部署说明、架构决策。

---

## 版本与授权

| 项目 | 社区版（免费） | 商业版（付费授权） |
| --- | --- | --- |
| 价格 | 永久免费 | 联系作者购买授权 |
| 资产授权 | 50 个 | 按授权文件（可扩展，0 为不限） |
| 数据留存 | 在线 30 天 / 离线 60 天 | 按授权放开上限 |
| 新增告警/事件订阅 | 仅可调整内置订阅 | 支持自定义新增 |
| 报表 / SSO / 开放接口 / 品牌定制 | 不支持 | 支持 |
| 技术支持 | 社区 | 按授权等级 |

**商业版仅通过作者本人购买**，无第三方代理或分销渠道。用于企业生产、提高额度，或需要其他商业合作，请邮件联系 **wenkee@foxmail.com**。

### 使用限制（请务必阅读）

- 允许个人学习、评估，以及在个人/企业内部免费使用社区版（受内置额度限制）。
- **未经作者书面授权，禁止**：转售、分发、打包进付费产品、对外提供 SaaS/托管/代运维服务，或基于本项目源码/二进制二次开发（改名、换壳、去品牌、裁剪功能）后商业化。
- 禁止移除或绕过版权标识、许可校验与资产额度限制。
- 完整条款见 [`LICENSE`](LICENSE)。

---

## 快速开始

### 方式一：Docker Compose（推荐）

环境要求：Linux x86_64，Docker 20+ 与 Docker Compose v2，至少 2 核 4G 内存；构建镜像需要能访问 Docker 镜像源与 npm/Go 模块代理。

**完整功能版（ClickHouse 日志后端，与离线安装版功能一致）：**

```bash
git clone https://github.com/Jingting-Tomato/TmLens.git
cd TmLens
docker compose -f docker-compose.ch.yml up -d --build
```

**轻量版（PostgreSQL 日志后端，适合 NAS / 低内存主机）：**

```bash
docker compose up -d --build
```

启动后访问 `https://<主机IP>:20443`，用 `admin` / `Admin@123.` 登录并按提示改密。

首次启动会自动生成自签 HTTPS 证书并保存在数据卷 `tls/` 目录；浏览器提示“连接不是私密连接”时选择“高级 → 继续访问”。如需正式证书，将证书与私钥挂载到 `/data/loglens/tls/server.crt`、`/data/loglens/tls/server.key` 后重启容器。

**可配置项**（在项目根目录创建 `.env`）：

```env
TMLENS_PORT=20443           # Web 控制台 HTTPS 端口
TMLENS_SYSLOG_PORT=514      # syslog UDP/TCP 宿主机端口（飞牛版为 5514）
POSTGRES_PASSWORD=loglens   # 请改成强密码
TZ=Asia/Shanghai
```

**默认端口与数据卷：**

| 项目 | 默认值 | 说明 |
| --- | --- | --- |
| Web 控制台 | `20443/tcp` | 宿主机 20443 → 容器 8443（HTTPS） |
| syslog | `514/udp`、`514/tcp` | 可用 `TMLENS_SYSLOG_PORT` 修改（例如 5514）；不需要时移除 compose 中对应端口映射 |
| `pgdata` | 数据卷 | PostgreSQL：配置、规则、资产、监控元数据 |
| `lldata` | 数据卷 | 平台数据：TLS 证书、归档、授权文件 |
| `chdata` | 数据卷 | ClickHouse 日志明细（仅 `docker-compose.ch.yml`） |

容器内已包含服务端、Web 前端和六平台 Agent 安装包，平台“下载 Agent / 主机升级”在容器环境中可直接使用。升级时更换镜像 tag 并重建容器即可，数据卷保留；`docker compose down` 不会删除数据卷，彻底清空需自行删除 `pgdata` / `chdata` / `lldata`。

### 方式二：飞牛 fnOS 应用包

`deploy/fnos/tmlens/` 是飞牛 fnOS 应用模板工程，打包流程见 [`docs/DOCKER.md`](docs/DOCKER.md)。

```bash
cd deploy/fnos && bash build_fpk.sh
```

打包前需要把三个镜像包放到 `deploy/fnos/tmlens/app/docker/`：`tmlens-image.tar.gz`、`postgres-image.tar.gz`、`clickhouse-image.tar.gz`（本地 `docker save` 导出即可）。生成的 `.fpk` 为未签名调试包，在飞牛应用中心选择“手动安装”即可。

飞牛版使用约定：

- Web 入口：`https://<NAS_IP>:20443`（HTTPS），syslog 接入端口：**5514**（UDP/TCP）。
- 默认管理员 `admin` / `Admin@123.`，首次登录强制改密。
- 复用飞牛系统 HTTPS 证书（挂载 `/usr/trim/nginx/conf`），避免自签证书导致飞牛内嵌窗口无法打开。
- 飞牛版隐藏网络、时间与 SSH 设置，这些由飞牛系统统一管理；系统设置中只读展示访问入口。
- **卸载应用会清空所有数据**（数据库、日志、归档与配置），重新安装为全新状态，请提前备份。

### 方式三：离线安装包（Ubuntu 24.04 x86_64）

适合无外网环境。先在联网的 Ubuntu 24.04 x86_64 构建机生成安装包（`deploy/build_offline_package.sh` 会一并下载所需系统 deb 依赖）：

```bash
VERSION=1.9.28 OUT_DIR=/data/tmlens-packages bash deploy/build_offline_package.sh
# 生成 /data/tmlens-packages/tmlens_install_x86_v1.9.28.tar.gz（约 295 MB）
```

拷贝到目标机后安装：

```bash
tar -xzf tmlens_install_x86_v1.9.28.tar.gz
cd tmlens_install_x86_v1.9.28
sudo bash install.sh -y --iface eth0 --ip 192.168.1.10/24 --https-port 20443
```

- 安装包内置 PostgreSQL、ClickHouse、Nginx 及全部系统依赖，全程无需联网。
- Web 默认监听 HTTPS 443，可用 `--https-port 20443` 指定其他端口。
- syslog 监听 `514/udp` 与 `514/tcp`（可在 `/etc/loglens/server.env` 中改 `SYSLOG_UDP`、`SYSLOG_TCP`）。
- 原地升级：`sudo bash update.sh <新安装包.tar.gz>`（保留数据库与配置）。
- 卸载：`sudo bash uninstall.sh`（默认保留数据；`--purge` 同时删除数据）。

### 方式四：源码构建（裸机）

环境要求：Go 1.22+、Node.js 20+、PostgreSQL 16。

```bash
# 1. 构建前端（产物会通过 go:embed 打进服务端）
cd web && npm ci && npm run build && cd ..

# 2. 构建服务端与 Agent
go build -trimpath -ldflags "-s -w" -o bin/loglens-server ./cmd/loglens-server
go build -trimpath -ldflags "-s -w" -o bin/loglens-agent  ./cmd/loglens-agent

# 3. 启动服务端（需先准备 PostgreSQL 库，表结构首次启动自动创建）
export LOGLENS_DB_DSN="postgres://loglens:你的密码@127.0.0.1:5432/loglens?sslmode=disable"
export LOGLENS_DATA_DIR=/data/loglens
./bin/loglens-server
```

服务端基础参数（也可用环境变量）：`-listen`（默认 `0.0.0.0:8080`）、`-tls-listen`（例如 `0.0.0.0:8443`，启用内置 HTTPS）、`-log-backend`（`postgres` / `clickhouse`）、`-syslog-udp`、`-syslog-tcp`。systemd 单元与服务初始化脚本见 [`deploy/`](deploy/)。

### 接入主机

登录平台后进入「资产管理 / 主机监控」，按向导下载对应平台 Agent 并复制一键安装命令即可；Agent 支持 Linux / Windows / macOS（amd64、arm64）。Agent 默认每 10 秒上报一次主机指标并持续采集日志。syslog 设备可直接把日志发到 `<主机IP>:5514`（Docker 默认 `514`）。

---

## 项目结构

```
TmLens/
├── cmd/
│   ├── loglens-server/   服务端（HTTP API、采集、解析、告警、Web 嵌入）
│   ├── loglens-agent/    Agent（指标采集、日志 tail/journald/winevent）
│   └── licensegen/       授权签发工具（私钥不入库）
├── internal/             api / auth / store / logparse / alert / scan / license / notify / agent / syslogd
├── web/                  React + Ant Design + ECharts 控制台
├── deploy/               systemd、Nginx、离线安装脚本、飞牛应用模板
├── docs/                 设计文档、接口协议、部署说明
├── docker-compose.yml    轻量版（PostgreSQL）
├── docker-compose.ch.yml 完整版（ClickHouse）
└── Dockerfile
```

---

## 常见问题

- **访问 20443 提示证书错误**：首次启动使用自签证书，确认继续即可；生产环境建议替换为可信证书。
- **端口冲突**：Docker 修改 `.env` 中的 `TMLENS_PORT` 或 `TMLENS_SYSLOG_PORT`；离线安装使用 `--https-port`。
- **忘了管理员密码**：在服务端执行 `tmlens config` 可查看配置与重置入口；容器环境可进入容器执行 `/app/loglens-server` 对应命令。
- **升级**：Docker 替换镜像并重建容器；飞牛版安装新 `.fpk`；离线版执行 `update.sh`。
- **卸载**：Docker 删除容器与数据卷；飞牛版在应用中心卸载会自动清空全部数据；离线版执行 `uninstall.sh --purge`。

---

## 联系与商业授权

- 作者：敬亭（Jingting）
- GitHub：[@Jingting-Tomato](https://github.com/Jingting-Tomato)
- 商业授权 / 合作：**wenkee@foxmail.com**（仅作者本人受理）

TmLens 社区版可免费使用；商业版授权、二次开发商业化许可均需联系作者购买。未经授权不得转售、分发或二次开发后商业化。
