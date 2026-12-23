# 设计说明与演进路线

## 1. 关键选型

| 决策 | 选择 | 理由 |
| --- | --- | --- |
| 语言 | Go（服务端 + Agent 同一套） | Agent 需单文件静态二进制分发到 Linux/Windows/macOS，Go 交叉编译零依赖；服务端常年驻留内存占用低 |
| 存储 | PostgreSQL 16（已有环境） | JSONB 存日志字段与主机快照，trgm 索引支持中英文模糊检索，按月分区控制单表规模；无需额外引入 ES/ClickHouse |
| 前端 | React 18 + AntD 5 + ECharts 5 | 表格/表单/图表齐全；构建产物 `go:embed` 进服务端，部署只有一个二进制 |
| 路由 | 标准库 `net/http`（Go 1.22 方法路由） | 减少依赖，路由语义清晰 |
| 认证 | bcrypt + JWT（HS256，12h） | 无状态、易横向扩展；角色 admin/operator/viewer |
| 授权 | Ed25519 签名 license | 私钥离线、公钥内置，无法伪造；社区版硬限制 5 台 |

## 2. 日志标准化设计

解析采用 **优先级链**，越结构化越优先：

1. JSON 且含 `__REALTIME_TIMESTAMP` → journald
2. JSON 且含 `EventID/ProviderName` → Windows 事件（PowerShell `Get-WinEvent` 输出）
3. 其他 JSON → 通用应用日志（`message/level/time` + 剩余字段进 `fields`）
4. `<PRI>1 ...` → RFC5424
5. `2026-12-03T07:06:38.664+00:00 host app[pid]: msg` → rsyslog 高精度格式（Ubuntu 24.04 默认）
6. `Dec  3 07:06:38 host app[pid]: msg` → RFC3164
7. `app[pid]: msg` → 无时间戳的守护进程输出
8. 兜底：整行作为 `message`，`ts=now`

之后统一跑 **识别规则**（正则 + 提取器）补 `category/event/severity/fields`，再做关键词兜底定级与 `src_ip` 提取。
规则集中在 `internal/logparse/parse.go` 的 `rules` 变量，新增日志类型只需加一条规则，**不需要升级 Agent**（解析在服务端做）。

三个容易踩的点：

1. **报文套报文**：外层 RFC5424 + 内层完整 syslog（rsyslog / 汇聚器转发），内层才是设备身份，
   递归一层取内层字段（`absorbNested`）；外层 syslog + 内层自带 `2026/12/05 06:07:40` 时间前缀的
   应用日志（imfile / syslog handler 转发），用内层时间替换接收时刻并剥掉前缀（`absorbInnerTime`）。
   不处理的话，日志时间轴记的是「转发时刻」，内层前缀还会污染正文与规则匹配。
2. **连接地址 ≠ 发起方**：syslog 收上来的地址是设备管理口或汇聚器，报文里的才是真实对端。
   `device_ip` 存连接地址，`src_ip` 优先取规则从报文里解析出的地址，解析不出来才回退连接地址。
   这直接决定告警与事件 «按 src_ip 匹配» 匹配到的是不是该关注的人。
3. **措辞族共用一条正则**：「Listening on / Closed / Reached target / Activating…」这类 systemd
   单元消息按动词分族归到一个函数里细化事件名（`classifySystemdUnit`），而不是在规则表里摊十几条——
   热路径上每条日志多扫十几遍正则不值得，规则表也会被这类例行条目撑满。
4. **分类不是类型，告警不是标签**：解析只产出**固有属性**——采集通道、主体（host/app）、
   内容域 `category`、级别、事件名、字段；「要不要留痕」「算不算安全事件」是**可叠加的用途标签**
   （`fields.tags`），「是否告警」是 `alert_rules` 运行时判定的结果，三者不能压到同一个字段里。
   把「告警/审计」当成日志种类（旧版 `log_type`）会立刻出错：一条 syslog 流里本来就普通、审计、
   安全事件混杂，规则粒度永远对不上日志粒度，最后只能靠「这条规则看起来像审计」来猜。

## 3. 告警引擎

- **日志类**：内存滑动窗口（`map[ruleID|group] -> []timestamp`），每次上报时裁剪窗口外时间戳，达到阈值且冷却已过则触发；同一规则+主机在 open/acked 状态下只保留一条告警并累加命中次数。
- **指标类**：`map[ruleID|hostID] -> breachFrom`，持续超阈达到 `window_s` 才触发，恢复即重置；触发后重新计时，配合冷却避免抖动。
- **离线**：30s 巡检，`last_seen` 超时则批量置 offline 并告警。
- **新增端口**：扫描完成时与 `assets.ports` 差集比对。
- 所有告警在 `record()` 里做了 panic 保护，通知走 goroutine，绝不阻塞入库。

## 4. 容量与性能

- 指标 10s/台 → 单台 8640 行/天；PostgreSQL 单机（4C8G）可承载 50–100 台。
- 日志按行入库，批量 200 行/事务；`logs` 按月分区，查询走 `(ts)`、`(host_id, ts)`、`(category, ts)` 索引，模糊检索走 trgm。
- 日志写入路径不解析归属规则就落库，保证采集不丢；解析与告警在同一请求内完成（毫秒级）。
- 前端单 chunk 约 2.3MB（gzip 后 736KB）；如需优化可用 `manualChunks` 拆分 antd/echarts。

## 5. 社区版 / 商业版的设计边界

限制点集中在 `internal/license`：

```go
lic.MaxHosts      // 主机数上限（注册时校验，403 拒绝）
lic.Features      // 功能开关，供后续按模块 gating
lic.ExpiresAt     // 过期自动降级为社区版
```

**没做**「阉割代码」式的版本分离：同一份二进制，靠授权文件解锁。这样发布、升级、排障只有一条链路。
可继续扩展的商业差异点：SSO/LDAP、多租户、超长日志保留、审计报表、集群化部署、API Token 与开放接口配额。

## 6. 演进路线（建议顺序）

1. **接入更多采集源**：SNMP（交换机/存储）、云厂商 API、Docker/K8s 日志、Windows 性能计数器（`perfstat`）。
2. **检索换引擎**：日志量上到百万/天时把 `logs` 迁到 ClickHouse，PostgreSQL 只存元数据与规则。
3. **告警闭环**：告警聚合/抑制（同源合并）、值班表、工单系统对接、邮件/短信通道。
4. **安全能力**：登录失败溯源图谱、异常基线（时段/来源国家）、资产指纹变更历史。
5. **高可用**：服务端无状态化（JWT + 外部 DB），前置 Nginx 多实例；Agent 支持多服务端地址与本地磁盘缓冲。
6. **合规**：日志防篡改（哈希链）、操作审计导出、等保/密评相关字段。

## 7. 已知技术债

| 项 | 现状 | 建议 |
| --- | --- | --- |
| TLS | Nginx 8088 明文 | 上证书或改 443，Agent 侧 `-server https://` |
| Agent 断网 | 日志直接丢弃 | 本地磁盘队列 + 断点续传 |
| 日志去重 | 文件与 journald 同时开启会重复 | 默认只开文件；纯 systemd 系统再开 journal |
| Windows/macOS 实测 | 已交叉编译，未做真机回归 | 在一台 Windows Server 2019 上跑一遍安装脚本 |
| 授权公钥 | `license.pub` 外部文件 | 生产可写入二进制常量并做签发流程管控 |
