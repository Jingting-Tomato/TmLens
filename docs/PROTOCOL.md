# TmLens 接口协议

所有业务接口前缀 `/api`，JSON 交互。除登录、`/api/meta`、`/install-agent.*`、`/download/*` 外均需 `Authorization: Bearer <JWT>`。

## 1. 标准日志模型

所有来源解析后统一为：

```json
{
  "id": 1024,
  "ts": "2026-12-03T07:06:38.664Z",
  "host_id": "0348a5af-...",
  "hostname": "ubtodoo",
  "source": "/var/log/auth.log",
  "category": "security",
  "severity": "warning",
  "level": 4,
  "facility": "auth",
  "app": "sshd",
  "event": "ssh.login_failed",
  "message": "Failed password for root from 10.0.0.9 port 51234 ssh2",
  "fields": { "user": "root", "src_ip": "10.0.0.9", "src_port": "51234", "auth_method": "password" },
  "raw": "<38>Dec  3 07:06:38 ubtodoo sshd[2153]: Failed password for root from 10.0.0.9 port 51234 ssh2"
}
```

字段约定：

| 字段 | 取值 |
| --- | --- |
| `category` | `security` / `system` / `audit` / `app` / `network` / `unknown` |
| `severity` | `emergency` `alert` `critical` `error` `warning` `notice` `info` `debug`（对应 `level` 0–7） |
| `event` | 归一化事件名，见下表 |
| `fields` | 解析出的结构化键值（`src_ip`、`user`、`command`、`event_id` 等） |

内置事件：`ssh.login_failed`、`ssh.login_success`、`ssh.invalid_user`、`ssh.auth_exceeded`、`ssh.connection_closed`、
`sudo.command`、`auth.failure`、`user.created`、`user.password_changed`、`http.access`、`http.error`、
`kernel.oom_kill`、`kernel.segfault`、`service.started`、`service.stopped`、`service.failed`、`selinux.denied`、`cron.job`、
`win.login_success`(4624)、`win.login_failed`(4625)、`win.logoff`(4634)、`win.explicit_logon`(4648)、`win.special_privileges`(4672)、
`win.process_created`(4688)、`win.user_created`(4720)、`win.user_deleted`(4726)、`win.group_member_added`(4728)、
`win.account_locked`(4740)、`win.audit_log_cleared`(1102)、`win.service_installed`(7045)、`win.service_state`(7036)。

## 2. Agent 协议

### 2.1 注册

```http
POST /api/agent/enroll
X-Enroll-Token: <平台注册令牌>
Content-Type: application/json

{ "hostname": "web-01", "os": "linux", "os_name": "Ubuntu 24.04", "arch": "x86_64",
  "kernel": "6.8.0-151-generic", "agent_version": "1.0.0" }
```

成功：

```json
{ "host_id": "0348a5af-...", "hostname": "web-01", "agent_token": "25210572...", "server_time": "..." }
```

失败：

| HTTP | body | 含义 |
| --- | --- | --- |
| 401 | `{"error":"注册令牌不正确"}` | 令牌错误/已轮换 |
| 403 | `{"error":"LICENSE_LIMIT: 社区版 最多支持 5 台主机（当前 5 台）..."}` | 授权超限 |

同名主机重复注册是幂等的（返回原 Token），不额外占用授权名额。

### 2.2 心跳

```http
POST /api/agent/heartbeat
X-Agent-Token: <agent_token>
```

服务端以 `offline_after`（默认 120s）判定离线。

### 2.3 指标上报

```http
POST /api/agent/metrics
X-Agent-Token: ...
Content-Encoding: gzip          # 可选

{ "samples": [ {
    "ts": 1764745000.123,
    "cpu_pct": 12.5, "mem_pct": 43.1, "swap_pct": 0, "load1": 0.4, "load5": 0.3, "load15": 0.2,
    "disk_pct": 61.2, "net_rx_bps": 12345.6, "net_tx_bps": 2345.6, "proc_count": 210,
    "details": {
      "mem_total": 8300000000, "mem_used": 3500000000, "swap_total": 0,
      "uptime_s": 864000, "boot_time": 1763800000,
      "core_pct": [12.0, 8.5, 20.1, 9.9],
      "disks":   [ {"device":"/dev/sda1","mount":"/","fstype":"ext4","total":98000000000,"used":60000000000,"used_pct":61.2} ],
      "interfaces": [ {"name":"eth0","mac":"52:54:00:12:34:56","mtu":1500,"state":"up",
                       "addrs":["192.168.1.10/24"],"rx_bytes":123456789,"tx_bytes":98765432,
                       "rx_bps":10240,"tx_bps":2048} ],
      "top_procs": [ {"pid":1,"name":"systemd","cpu":0.1,"rss":12000000,"user":"root"} ],
      "tcp_conns": 42
    } } ] }
```

`details` 整体落库（JSONB），用于主机详情页展示网卡接口、磁盘与进程。

### 2.4 日志上报

```http
POST /api/agent/logs
X-Agent-Token: ...
Content-Type: application/json
Content-Encoding: gzip          # 可选

{ "lines": [
    { "source": "/var/log/auth.log", "line": "<38>Dec  3 07:06:38 host sshd[1]: Failed password ...", "ts": 1764745000.1 },
    { "source": "journald:all", "line": "{\"__REALTIME_TIMESTAMP\":\"1764745000123456\",\"MESSAGE\":\"...\"}" },
    { "source": "winevent:Security", "line": "{\"EventID\":4625,\"ProviderName\":\"Microsoft-Windows-Security-Auditing\",...}" }
 ] }
```

单次最多 5000 行；服务端解析失败的行会用纯文本兜底入库，不会丢弃。

## 2.5 syslog 接收（无 Agent 设备）

服务端内置 syslog 接收器，**不是**独立进程，随 `loglens-server` 一起启动。

| 项 | 值 |
| --- | --- |
| 端口 | 514/UDP + 514/TCP（可用 `SYSLOG_UDP` / `SYSLOG_TCP` 覆盖，`off` 关闭） |
| 分帧 | RFC6587 两种都支持：octet-counting（`123 <34>1 ...`）与换行分隔 |
| 解析 | RFC5424（含 SD 剥离、报文套报文递归一层）、RFC3164、ISO 高精度时间戳 |
| 落库 `source` | `syslog/udp` 或 `syslog/tcp` |
| 附加字段 | `fields.src_ip`（源 IP，不可伪造）、`fields.structured_data`、`fields.nested`、必要时 `fields.reported_hostname` / `fields.reported_ts` / `fields.clock_skew_s` |

设备归属规则（与 Agent 上报的关键差异）：

1. 报文带 hostname → **只按 hostname 匹配**已登记主机，不回落源 IP；
2. hostname 缺失 / `-` / `localhost` → 按源 IP 匹配；
3. 仍未匹配 → 自动登记为 `mode='syslog'` 的主机（受授权上限约束）；
4. 授权已满 → **日志照常入库**，`host_id` 为 NULL，用报文 hostname 或源 IP 标识。

接收状态接口：

```
GET /api/syslog/status        （需登录）
{
  "syslog": { "enabled": true, "udp_addr": "0.0.0.0:514", "tcp_addr": "0.0.0.0:514",
              "received": 1240, "inserted": 1240, "failed": 0, "dropped": 0,
              "queue_depth": 0, "pending": 0, "last_message_at": "...", "last_source_ip": "10.0.0.1" },
  "modes": { "agent": 3, "syslog": 12 },
  "host_limit": 5,
  "edition": "community"
}
```

## 3. 业务接口

| 方法 | 路径 | 权限 | 说明 |
| --- | --- | --- | --- |
| POST | `/api/auth/login` | - | `{username,password}` → `{token,expires_at,user}` |
| GET | `/api/auth/me` | 登录 | 当前用户、版本、授权摘要 |
| POST | `/api/auth/password` | 登录 | `{old_password,new_password}` |
| GET | `/api/overview` | 登录 | 总览：主机、日志、告警、资产、授权 |
| GET | `/api/hosts` | 登录 | 主机列表 |
| GET | `/api/hosts/{id}` | 登录 | 主机 + 明细快照 + 最近告警 |
| PATCH | `/api/hosts/{id}` | operator | 更新 `labels` |
| DELETE | `/api/hosts/{id}` | admin | 删除主机（释放授权名额） |
| GET | `/api/hosts/{id}/metrics?from=6h` | 登录 | `series[{ts,cpu_pct,...}]` + `details` |
| GET | `/api/logs` | 登录 | 参数 `from,to,host_id,category,severity,event,q,limit,offset` |
| GET | `/api/logs/stats` | 登录 | 分类/级别/主机/趋势/Top 事件 |
| GET | `/api/alerts?status=open` | 登录 | 告警列表 + 计数 |
| POST | `/api/alerts/{id}/ack` | operator | 认领 |
| POST | `/api/alerts/{id}/resolve` | operator | 处置 |
| GET/POST | `/api/rules` | admin 写 | 规则列表/新建 |
| PUT/DELETE | `/api/rules/{id}` | admin | 修改/删除（内置规则不可删） |
| POST | `/api/scans` | operator | `{target,ports,args}` 异步扫描 |
| GET | `/api/scans` | 登录 | 任务列表 + nmap 版本 |
| GET | `/api/assets` | 登录 | 资产清单（含端口） |
| GET/PUT | `/api/settings` | admin 写 | 保留天数、Webhook、离线阈值、轮换注册令牌 |
| GET/POST | `/api/license` | admin 写 | 查看/导入授权 |
| GET/POST/PUT/DELETE | `/api/users` | admin | 用户管理 |
| GET | `/install-agent.sh`、`/install-agent.ps1` | 公开 | 生成带当前注册令牌的安装脚本 |
| GET | `/download/loglens-agent-{os}-{arch}[.exe]` | 公开 | Agent 二进制 |

时间参数 `from`/`to` 支持：Unix 秒、毫秒、RFC3339、`2006-01-02 15:04:05`、Go duration（`1h`、`24h`、`168h`）。

## 4. 告警规则结构

```json
{
  "name": "SSH 暴力破解",
  "kind": "log",
  "severity": "critical",
  "window_s": 300,
  "threshold": 5,
  "cooldown_s": 600,
  "target": { "category": "security", "event": "ssh.login_failed", "group_by": "src_ip" },
  "notify": {}
}
```

- `kind=log`：`target` 支持 `category`、`event`、`app`、`severity`（字符串或数组）、`pattern`（正则）、`group_by`（`src_ip`/`user`/`hostname`）
- `kind=metric`：`target` 支持 `metric`（`cpu_pct`/`mem_pct`/`swap_pct`/`disk_pct`/`load1`/`net_rx_bps`/`net_tx_bps`）、`op`（`>` `>=` `<` `<=`）、`value`；`window_s` 表示需持续超阈的秒数
- `kind=offline`：`threshold` 为心跳超时秒数
- `kind=new_port`：每次扫描与历史资产比对，出现新端口即告警

## 5. 授权文件

```json
{
  "edition": "enterprise",
  "customer": "某某科技有限公司",
  "max_hosts": 200,
  "features": ["*"],
  "issued_at": "2026-12-03",
  "expires_at": "2027-12-03",
  "license_id": "LL-ENT-2026-0001",
  "signature": "base64(ed25519.sign(payload))"
}
```

`payload` 为除 `signature` 外字段按固定顺序序列化的 JSON（见 `internal/license`）。服务端用 `/etc/loglens/license.pub` 验签，
校验失败或过期自动回落到社区版（5 台）。
