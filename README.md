# TmLens · 日志分析与主机监控平台

**Go 语言写的自托管日志平台**：单二进制服务端 + 单二进制 Agent，**PostgreSQL + ClickHouse 双库设计**，内置 **180+ 解析规则、63 个解析器**，把日志采集、中文事件归类、检索审计、主机监控与安全告警装进一套开箱即用的系统。

面向运维、安全与中小企业内网：服务端和 Agent 都是 Go 静态编译的单文件，没有 JVM / Python / Node 运行时依赖，启动快、内存省、并发强；配置类数据与海量日志明细分库存放，既能保证资产/告警/权限强一致，又能扛住高吞吐写入与快速检索；规则库覆盖主流网络/安全设备与操作系统日志，支持可视化编辑、字段映射与按需扩展。

- **默认管理员**：`admin` / `Admin@123.`（首次登录强制修改密码）
- **Web 控制台（HTTPS）**：标准版默认 `https://<主机IP>`（端口 443，可改 `20443`）；Docker / 飞牛版 `https://<主机IP>:20443`
- **syslog 接入端口**：默认 `514`（UDP/TCP，标准版与 Docker）；飞牛定制版 `5514`（UDP/TCP）
- **当前版本**：`1.9.28`（标准版离线安装为主力交付形态）

> 社区版永久免费，默认提供 50 个资产授权。商业授权仅由作者本人签发，联系邮箱：**wenkee@foxmail.com**。

---

## 产品优势

| 优势 | 说明 |
| --- | --- |
| **Go 单二进制，性能与资源占用优** | 服务端、Agent 均为 Go 静态编译单文件，无 JVM / Python / Node 运行时依赖；goroutine 高并发处理 syslog 入库、解析与 API 请求，常驻内存低、启动秒级；Agent 提供 Linux 版（x86_64 / ARM64），单文件静态编译 |
| **PostgreSQL + ClickHouse 双库设计** | PostgreSQL 存配置、资产、规则、告警、账号等强一致元数据；ClickHouse 存海量日志明细，列式压缩 + 向量化查询，高吞吐写入与快速检索兼得；NAS / 低内存主机可选纯 PostgreSQL 轻量模式 |
| **灵活强大的解析规则引擎** | 内置 180+ 条规则、63 个解析器，覆盖大华、海康、华为、深信服、锐捷、思科、Palo Alto、Synology 等主流厂商设备与操作系统日志；支持 syslog RFC3164/RFC5424、JSON、journald、Windows 事件等格式；规则可视化编辑、优先级匹配、字段映射、规则试跑、导入导出与模板、中文事件归类，新设备类型也能快速接入 |
| **全链路采集，热生效** | syslog（UDP/TCP）、文件尾随（轮转安全）、systemd journal、Windows 事件日志、HTTP 直推、Kafka、API 拉取；采集接口在界面增删改即时生效，无需重启 |
| **监控 + 告警 + 事件一体** | CPU、内存/交换、负载、磁盘、网卡、进程 Top5、TCP 连接、运行时长等主机指标曲线；日志滑动窗口、指标持续阈值、主机离线、资产新增端口等告警；冷却去重、认领处置、企微 / 钉钉 / 飞书 / Webhook 通知，事件自动归类与订阅 |
| **自托管、开箱即用、离线友好** | 标准离线安装包 / 飞牛应用包内置 PostgreSQL 16、ClickHouse、Nginx、服务端与 Linux Agent，无外网也能一键部署；数据全部留在自己内网；支持高可用 HTTPS、角色权限、配置备份与自动备份、数据保留与归档 |

---

## 界面预览

| 总览：日志趋势、主机健康与 TOP 排行 | 日志分析：中文事件归类与多维检索 |
| --- | --- |
| ![总览](docs/screenshots/01-overview.jpg) | ![日志分析](docs/screenshots/02-logs.jpg) |

| 主机监控：CPU / 内存 / 网络 / 磁盘实时曲线 | 规则库管理：180+ 内置规则按厂商归类 |
| --- | --- |
| ![主机监控](docs/screenshots/03-host-monitor.jpg) | ![规则库管理](docs/screenshots/04-parsers.jpg) |

| 收发管理：syslog 514、API 与 Kafka 采集 | 资产管理：台账、设备类型与功能开关 |
| --- | --- |
| ![收发管理](docs/screenshots/05-ingest.jpg) | ![资产管理](docs/screenshots/06-assets.jpg) |

---

## 下载安装（推荐标准版离线安装）

所有安装包都发布在 **[Releases](https://github.com/Jingting-Tomato/TmLens/releases/latest)** 页面，无需自己构建。

**推荐部署方式：标准版离线安装**（`tmlens_install_x86_v1.9.28.tar.gz`）—— 单机 Ubuntu 24.04 全新安装，所有组件（PostgreSQL 16、ClickHouse、Nginx、服务端、前端、Linux Agent）全部随包，全程不联网，适合生产使用。

| 安装包（v1.9.28） | 适用环境 | 大小 | 说明 |
| --- | --- | --- | --- |
| ⭐ [`tmlens_install_x86_v1.9.28.tar.gz`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_install_x86_v1.9.28.tar.gz) | Ubuntu 24.04 LTS x86_64 | 268 MB | **标准版离线安装（推荐）**：一键装完所有组件，含全部系统依赖、数据库与 Agent |
| [`tmlens_upgrade_x86_v1.9.28.tar.gz`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_upgrade_x86_v1.9.28.tar.gz) | 标准离线安装版 | 17 MB | 原地升级包（保留数据），也可在平台「版本更新」中上传 |
| [`tmlens_docker_full_x86_v1.9.28.tar.gz`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_docker_full_x86_v1.9.28.tar.gz) | 已装 Docker 的 Linux x86_64 | 318 MB | Docker 离线全套：TmLens + PostgreSQL + ClickHouse 镜像、compose 文件与一键启动脚本 |
| [`tmlens_docker_image_x86_v1.9.28.tar.gz`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_docker_image_x86_v1.9.28.tar.gz) | 已有数据库的 Docker 环境 | 64 MB | 仅 TmLens 镜像（`docker load` 后配合自己的 compose 使用） |
| [`tmlens_docker_compose_x86_v1.9.28.tar.gz`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_docker_compose_x86_v1.9.28.tar.gz) | 联网 Docker 环境 | 6 KB | compose 文件、Dockerfile 与部署文档（在线拉镜像 / 自建镜像） |
| [`tmlens_fnos_x86_v1.9.28.fpk`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_fnos_x86_v1.9.28.fpk) | 飞牛 fnOS（x86_64） | 318 MB | 飞牛应用中心「手动安装」直接装，内置全部镜像 |
| [`tmlens_1.9.28_checksums.txt`](https://github.com/Jingting-Tomato/TmLens/releases/download/v1.9.28/tmlens_1.9.28_checksums.txt) | 全部 | 1 KB | SHA-256 校验文件，下载后 `sha256sum -c` 核对 |

### 运行环境要求（请先核对）

**标准版离线安装（推荐）**

| 项目 | 最低要求 | 推荐配置 | 说明 |
| --- | --- | --- | --- |
| 操作系统 | Ubuntu 24.04 LTS Server x86_64 | 同左（全新最小化安装） | 需 systemd + netplan；仅适配 Ubuntu 24.04，其他发行版/版本未做适配 |
| CPU | 2 核 | 4 核及以上 | 含日志解析、ClickHouse 写入与 nmap 扫描 |
| 内存 | 4 GB | 8 GB 及以上 | 日志量大或主机多时建议 16 GB |
| 磁盘 | 系统盘 20 GB + 数据盘 50 GB | 数据盘 100 GB 以上 | 程序约 2–3 GB；数据含 PostgreSQL、ClickHouse 明细、归档与备份，按日志量增长；数据目录可用空间低于 5 GiB 时安装脚本会告警 |
| 网络 | 安装过程无需外网 | 固定内网 IP | 安装时自动配置网口（可设静态 IP 或 DHCP）；`install.sh` 会把网卡名规整为 `eth0`（`--no-rename` 可关闭） |
| 权限 | root 或 sudo | — | 安装、升级、卸载均需 root |
| 防火墙 | 放行 Web HTTPS 端口与 syslog 端口 | — | 默认 Web `443/tcp`（可用 `--https-port 20443`），syslog `514/udp`、`514/tcp`（可在 `/etc/loglens/server.env` 修改） |
| 依赖 | 无 | — | PostgreSQL 16、ClickHouse 24.8、Nginx、ethtool、nmap 等全部随包，无需预装 |
| 浏览器 | Chrome / Edge / Firefox 近两年版本 | — | 首次访问为自签 HTTPS 证书，需手动确认继续 |

**Docker 离线全套 / 在线部署**

| 项目 | 要求 |
| --- | --- |
| 操作系统 | Linux x86_64（Ubuntu 22.04/24.04、Debian 12 等） |
| Docker | Docker Engine 20.10+ 且已安装 Compose v2（`docker compose version` 可用） |
| CPU / 内存 | 2 核 4 GB 起；推荐 4 核 8 GB（轻量版 `lite` 可 2 核 4 GB） |
| 磁盘 | 40 GB 以上（三个镜像约 1 GB，其余为数据与日志） |
| 端口 | Web `20443/tcp`、syslog `514/udp` + `514/tcp`（可在 `.env` 改 `TMLENS_PORT`、`TMLENS_SYSLOG_PORT`） |
| 外网 | 离线全套包不需要；在线 `--build` 方式需要能访问 Docker 镜像源与 npm/Go 模块代理 |

**飞牛 fnOS**

| 项目 | 要求 |
| --- | --- |
| 系统 | fnOS x86_64，已启用 Docker |
| CPU / 内存 | 2 核 4 GB 起，推荐 8 GB 及以上 |
| 磁盘 | 20 GB 以上可用空间（镜像约 1.2 GB） |
| 端口 | Web `20443/tcp`（HTTPS）、syslog `5514/udp` + `5514/tcp` |
| 其他 | 需与访问端同一局域网；应用会复用飞牛系统 HTTPS 证书 |

**被监控主机（可选，安装 Agent 时）**

| 项目 | 要求 |
| --- | --- |
| 支持系统 | Linux（x86_64 / ARM64）；仅提供 Linux 版 Agent |
| 网络 | 能访问 TmLens 服务端的 Web HTTPS 端口即可（Agent 默认 10 秒上报一次指标并采集日志） |
| 权限 | 一键远程安装需目标机 SSH 账号（root 或具备 sudo 权限的普通用户） |

**装完后的统一访问方式**：账号 `admin`，密码 `Admin@123.`，首次登录强制改密；安装包内已包含 Agent 安装包，主机接入在控制台「收发管理 → Agent 管理 → 客户端下载」一键远程安装，或下载离线包手动安装。

---

## 功能概览

| 模块 | 说明 |
| --- | --- |
| 日志采集 | syslog（UDP/TCP）、文件尾随（轮转安全）、systemd journal、Windows 事件日志、HTTP 直推、Kafka、API 拉取 |
| 日志解析 | syslog RFC3164/RFC5424、JSON、journald、Windows 事件等；内置 180+ 规则库与 63 个解析器，按厂商归类，支持字段映射、中文事件归类、规则试跑、导入导出、在线检索/导出 |
| 主机监控 | CPU、内存/交换、负载、磁盘、网卡、进程 Top5、TCP 连接、运行时长，实时/历史曲线 |
| 安全告警 | 日志滑动窗口、指标持续阈值、主机离线、资产新增端口；冷却去重、认领处置、Webhook 通知（企微/钉钉/飞书/通用 JSON） |
| 事件中心 | 内置事件归类与订阅，事件聚合、统计与溯源 |
| 资产管理 | 资产台账、设备类型/编号、启用/停用与授权额度联动、nmap 存活与端口扫描 |
| 平台能力 | 配置备份与自动备份、数据保留与清理、日志归档、Linux Agent 一键远程安装与升级、HTTPS 访问、角色权限 |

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

## 部署方式

### 方式一：标准版离线安装（推荐，Ubuntu 24.04 x86_64）

适合生产环境、无外网服务器。一台全新的 Ubuntu 24.04 LTS Server x86_64 机器（物理机或虚拟机，2 核 4 GB 起，推荐 4 核 8 GB、数据盘 100 GB+），全程无需联网。

```bash
# 1. 下载并解压安装包（在 Releases 页面下载后拷贝到目标机）
tar -xzf tmlens_install_x86_v1.9.28.tar.gz
cd tmlens_install_x86_v1.9.28

# 2. 交互安装（推荐，按提示回车即可）
sudo bash install.sh

# 或非交互安装
sudo bash install.sh -y --iface eth0 --ip 192.168.1.10/24 --https-port 443
```

安装脚本会依次完成：校验系统并离线安装全部 deb 依赖（PostgreSQL 16、ClickHouse、Nginx、nmap、ethtool 等）→ 规整网卡名并配置网络 → 选择程序目录（默认 `/opt/loglens`）与数据目录（自动推荐空间最大的分区）→ 初始化数据库（随机生成数据库密码）→ 生成自签 HTTPS 证书 → 启动服务并自检。完整参数可用 `sudo bash install.sh --help` 查看：

| 参数 | 说明 |
| --- | --- |
| `-y, --yes` | 全部使用默认值，不再询问 |
| `--iface IFACE` | 默认网口（如 `eth0`） |
| `--ip CIDR\|dhcp` | 默认网口地址（如 `10.0.0.28/24` 或 `dhcp`） |
| `--install-dir DIR` | 程序安装目录（默认 `/opt/loglens`） |
| `--data-dir DIR` | 数据目录（默认自动选可用空间最大的分区） |
| `--https-port PORT` | Web 入口 HTTPS 端口（默认 `443`；443 被占用时用 `20443`） |
| `--skip-network` | 完全跳过网络设置 |
| `--no-rename` | 不立即把网卡改名为 `eth0/eth1`（重启生效） |

- 安装完成后访问 `https://<主机IP>`（或你指定的 `--https-port`），用 `admin` / `Admin@123.` 登录并改密。
- syslog 监听 `514/udp` 与 `514/tcp`（可在 `/etc/loglens/server.env` 改 `SYSLOG_UDP`、`SYSLOG_TCP`）。
- 原地升级：`sudo bash update.sh /path/to/tmlens_install_x86_v<新版本>.tar.gz`（保留数据库与配置），或在平台「版本更新」上传 `tmlens_upgrade_x86_v<版本号>.tar.gz`。
- 卸载：`sudo bash uninstall.sh`（默认保留数据；按提示输入 `dataclear` 清空全部数据）。

> 如需自行构建安装包：在联网的 Ubuntu 24.04 x86_64 构建机执行 `VERSION=1.9.28 OUT_DIR=/data/tmlens-packages bash deploy/build_offline_package.sh`（会一并下载所需 deb 依赖）。

### 方式二：Docker Compose

适合已有 Docker 的 Linux 主机或 NAS。离线场景直接下载 `tmlens_docker_full_x86_v1.9.28.tar.gz`（含三个镜像），解压后：

```bash
tar -xzf tmlens_docker_full_x86_v1.9.28.tar.gz
cd tmlens_docker_full_v1.9.28
sudo bash start.sh          # 完整版（ClickHouse 日志后端，与标准离线版功能一致）
sudo bash start.sh lite     # 轻量版（PostgreSQL 日志后端，适合 NAS / 低内存主机）
```

联网场景可 `git clone` 仓库后直接构建：

```bash
git clone https://github.com/Jingting-Tomato/TmLens.git
cd TmLens
docker compose -f docker-compose.ch.yml up -d --build   # 完整版
docker compose up -d --build                            # 轻量版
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

容器内已包含服务端、Web 前端和 Linux Agent 安装包，平台「客户端下载 / 主机升级」在容器环境中可直接使用。升级时更换镜像 tag 并重建容器即可，数据卷保留；`docker compose down` 不会删除数据卷，彻底清空需自行删除 `pgdata` / `chdata` / `lldata`。

### 方式三：飞牛 fnOS 应用包

直接下载 Releases 中的 `tmlens_fnos_x86_v1.9.28.fpk`，在飞牛「应用中心 → 手动安装」即可。快捷用法：

- Web 入口：飞牛桌面应用图标直接打开（统一网关 HTTPS，路径 `/app/com-jingting-tmlens`，无需额外证书）；也可直连 `https://<NAS_IP>:20443`（应用自签证书）。syslog 接入端口：**5514**（UDP/TCP）。
- 默认管理员 `admin` / `Admin@123.`，首次登录强制改密。
- 桌面入口走**飞牛统一网关**（平台托管 HTTPS 证书，经应用自己的 Unix Socket 转发），不挂载 NAS 系统目录、不读取系统证书与私钥；`20443` 仅用于 Agent 直连与备用访问。
- 飞牛版隐藏网络、时间与 SSH 设置，这些由飞牛系统统一管理；系统设置中只读展示访问入口。
- **卸载应用会清空所有数据**（数据库、日志、归档与配置），重新安装为全新状态，请提前备份。

`deploy/fnos/tmlens/` 是飞牛应用模板工程，如需自行打包（流程见 [`docs/DOCKER.md`](docs/DOCKER.md)）：把三个镜像包 `tmlens-image.tar.gz`、`postgres-image.tar.gz`、`clickhouse-image.tar.gz` 放到 `deploy/fnos/tmlens/app/docker/`，执行 `cd deploy/fnos && bash build_fpk.sh`。生成的 `.fpk` 为未签名调试包，在飞牛应用中心「手动安装」即可。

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

登录平台后进入「收发管理 → Agent 管理 → 客户端下载」，填写目标 Linux 服务器的 IP、SSH 端口与凭据即可一键远程安装；也可下载 x86_64 / ARM64 离线包手动安装。平台自动使用直连地址与宿主机映射端口（`https://<主机IP>:20443`），不要改成统一网关页面地址；syslog 设备可直接把日志发到 `<主机IP>:514`（飞牛版 `5514`，页面按对外端口展示）。Agent 默认每 10 秒上报一次主机指标并持续采集日志。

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

- **访问提示证书错误**：首次启动使用自签证书，确认继续即可；生产环境建议替换为可信证书（系统设置 → 访问与安全）。
- **端口冲突**：标准离线安装使用 `--https-port 20443`；Docker 修改 `.env` 中的 `TMLENS_PORT` 或 `TMLENS_SYSLOG_PORT`；飞牛版固定 `20443`。
- **忘了管理员密码**：在服务端执行 `tmlens config` 可查看配置与重置入口；容器环境可进入容器执行 `/app/loglens-server` 对应命令。
- **升级**：标准离线版执行 `update.sh`（或平台「版本更新」上传 upgrade 包）；Docker 替换镜像并重建容器；飞牛版安装新 `.fpk`。
- **卸载**：标准离线版执行 `uninstall.sh`（按提示输入 `dataclear` 清数据）；Docker 删除容器与数据卷；飞牛版在应用中心卸载会自动清空全部数据。

---

## 联系与商业授权

- 作者：敬亭（Jingting）
- GitHub：[@Jingting-Tomato](https://github.com/Jingting-Tomato)
- 商业授权 / 合作：**wenkee@foxmail.com**（仅作者本人受理）

TmLens 社区版可免费使用；商业版授权、二次开发商业化许可均需联系作者购买。未经授权不得转售、分发或二次开发后商业化。
