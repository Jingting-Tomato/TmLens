package store

import "time"

// AssetDevice 资产台账里的设备类型：一级类型（服务器/网络设备…）与子项（交换机/防火墙…）。
// 日志详情用它标注「这条日志来自什么设备」，不随日志入库，按 host_id 现取。
type AssetDevice struct {
	Type string `json:"type"`
	Node string `json:"node"`
}

// Host 注册到平台的一台主机。
type Host struct {
	ID           string            `json:"id"`
	AssetCode    string            `json:"asset_code"`
	Hostname     string            `json:"hostname"`
	IP           string            `json:"ip"`
	OS           string            `json:"os"`
	OSName       string            `json:"os_name"`
	Arch         string            `json:"arch"`
	Kernel       string            `json:"kernel"`
	AgentVersion string            `json:"agent_version"`
	Mode         string            `json:"mode"`
	Labels       map[string]string `json:"labels"`
	Status       string            `json:"status"`
	FirstSeen    time.Time         `json:"first_seen"`
	LastSeen     *time.Time        `json:"last_seen"`
	CPU          float64           `json:"cpu_pct"`
	Mem          float64           `json:"mem_pct"`
	Disk         float64           `json:"disk_pct"`
	NetRx        float64           `json:"net_rx_bps"`
	NetTx        float64           `json:"net_tx_bps"`
	UptimeSec    float64           `json:"uptime_s"`
	CPUCount     int               `json:"cpu_count"`
	MemTotal     uint64            `json:"mem_total"`
	BootTime     int64             `json:"boot_time"`
	// MonitorDefaults 保存当前生效的默认磁盘分区与网口（含自识别结果）。
	MonitorDefaults MonitorDefaults `json:"monitor_defaults"`
	// AgentState 是 Agent 最近一次心跳上报的运行状态（目前用于熔断保护）。
	AgentState map[string]interface{} `json:"agent_state,omitempty"`
	// AgentEnabled 是 Agent 采集开关：关闭后服务端不再接收该主机的日志与指标。
	AgentEnabled bool `json:"agent_enabled"`
	// 设备类型取自资产台账（syslog_sources），只在接口返回时填充，不落 hosts 表。
	DeviceType string `json:"device_type,omitempty"`
	DeviceNode string `json:"device_node,omitempty"`
}

// MonitorDefaults 默认监控项。DiskMount / IfaceName 为空表示还没有采集明细可识别；
// Manual 为 true 表示用户手动指定，否则为系统自识别。
type MonitorDefaults struct {
	DiskMount   string `json:"disk_mount"`
	IfaceName   string `json:"iface_name"`
	DiskManual  bool   `json:"disk_manual"`
	IfaceManual bool   `json:"iface_manual"`
}

// Metric 一条主机采样点。
type Metric struct {
	HostID   string    `json:"host_id"`
	TS       time.Time `json:"ts"`
	CPUPct   float64   `json:"cpu_pct"`
	MemPct   float64   `json:"mem_pct"`
	SwapPct  float64   `json:"swap_pct"`
	Load1    float64   `json:"load1"`
	Load5    float64   `json:"load5"`
	Load15   float64   `json:"load15"`
	DiskPct  float64   `json:"disk_pct"`
	NetRxBps float64   `json:"net_rx_bps"`
	NetTxBps float64   `json:"net_tx_bps"`
	ProcNum  int       `json:"proc_count"`
	Details  *Details  `json:"details,omitempty"`
}

// Details 主机详情快照：每块磁盘、每张网卡、内存明细、Top 进程。
type Details struct {
	CPUCount   int        `json:"cpu_count"`
	MemTotal   uint64     `json:"mem_total"`
	MemUsed    uint64     `json:"mem_used"`
	SwapTotal  uint64     `json:"swap_total"`
	UptimeSec  uint64     `json:"uptime_s"`
	BootTime   int64      `json:"boot_time"`
	CorePct    []float64  `json:"core_pct"`
	// 下面几项不在 Agent 上报的 details JSON 里，由 LatestDetails 从采样行补齐。
	ProcNum int     `json:"proc_count"`
	SwapPct float64 `json:"swap_pct"`
	Load1   float64 `json:"load1"`
	Load5   float64 `json:"load5"`
	Load15  float64 `json:"load15"`
	Disks   []DiskInfo `json:"disks"`
	Interfaces []IfaceInfo `json:"interfaces"`
	TopProcs   []ProcInfo `json:"top_procs"`
	TCPConns   int        `json:"tcp_conns"`
}

type DiskInfo struct {
	Device  string  `json:"device"`
	Mount   string  `json:"mount"`
	FSType  string  `json:"fstype"`
	Total   uint64  `json:"total"`
	Used    uint64  `json:"used"`
	UsedPct float64 `json:"used_pct"`
}

type IfaceInfo struct {
	Name    string   `json:"name"`
	MAC     string   `json:"mac"`
	MTU     int      `json:"mtu"`
	State   string   `json:"state"`
	Addrs   []string `json:"addrs"`
	RxBytes uint64   `json:"rx_bytes"`
	TxBytes uint64   `json:"tx_bytes"`
	RxBps   float64  `json:"rx_bps"`
	TxBps   float64  `json:"tx_bps"`
}

type ProcInfo struct {
	PID    int32   `json:"pid"`
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	RSS    uint64  `json:"rss"`
	User   string  `json:"user"`
}

// LogEntry 标准日志模型，所有来源解析后都落到这个结构。
type LogEntry struct {
	// ID 用字符串输出：ClickHouse/PG 的行 ID 是 64 位整数，超过 JS 的
	// Number.MAX_SAFE_INTEGER，直接给数字会被前端舍入成同一个值，
	// 导致表格 rowKey 重复、勾选一行等于全选。
	ID int64 `json:"id,string,omitempty"`
	// LogID 是对外展示的日志号（如 LOG-0003K9），由主键派生。库里不存这一列，
	// 换存储后端、老数据都不需要回填，也不会和主键不一致。
	LogID      string                 `json:"log_id,omitempty"`
	TS         time.Time              `json:"ts"`
	HostID     string                 `json:"host_id,omitempty"`
	Hostname   string                 `json:"hostname,omitempty"`
	// HostIP 不入库：日志行里只固化 hostname，IP 在查询时按 host_id 从资产台账回填。
	// 资产换了网段/改了地址之后，历史日志跟着台账走，不会一直显示当时那个旧地址。
	HostIP     string                 `json:"host_ip,omitempty"`
	// DeviceType / DeviceNode 同样不入库：按 host_id 从资产台账取一级设备类型与子项，
	// 台账里改了设备类型，历史日志的展示也跟着变，不用回写 ClickHouse。
	DeviceType string                 `json:"device_type,omitempty"`
	DeviceNode string                 `json:"device_node,omitempty"`
	Source     string                 `json:"source"`
	Category   string                 `json:"category"`
	Severity   string                 `json:"severity"`
	Level      int                    `json:"level"`
	// Risk 是业务侧的风险等级（0-7），和 severity/level（设备上报的 syslog 级别）
	// 是两回事：syslog 说「这条日志有多急」，risk 说「按处置优先级该排第几」。
	// 0 流水 / 1 调试 / 2 审计 / 3 异常 / 4 低危 / 5 中危 / 6 高危 / 7 灾难。
	Risk       int                    `json:"risk"`
	Facility   string                 `json:"facility,omitempty"`
	App        string                 `json:"app,omitempty"`
	Event      string                 `json:"event,omitempty"`
	Message    string                 `json:"message"`
	Summary    string                 `json:"summary,omitempty"` // 解析后生成的中文摘要
	Fields     map[string]interface{} `json:"fields,omitempty"`
	Raw        string                 `json:"raw,omitempty"`
	// IngestedAt 用指针：ClickHouse 后端没有入库时间列，取不到就是 nil，
	// 序列化后整字段消失；用值类型会输出 0001-01-01 这种假数据。
	IngestedAt *time.Time             `json:"ingested_at,omitempty"`
}

// EventHit 是合并记录里的一条命中证据（同一 IP 同事件在窗口内的每一次触发）。
type EventHit struct {
	TS      string                 `json:"ts"`
	Summary string                 `json:"summary,omitempty"`
	Raw     string                 `json:"raw,omitempty"`
	Detail  map[string]interface{} `json:"detail,omitempty"`
}

type AlertRule struct {
	ID        int64                  `json:"id"`
	Name      string                 `json:"name"`
	Enabled   bool                   `json:"enabled"`
	Kind      string                 `json:"kind"`
	Severity  string                 `json:"severity"`
	// AlertLevel 告警级别 0-7（Alert-level），-1 表示沿用 severity。
	AlertLevel int                   `json:"alert_level"`
	WindowS   int                    `json:"window_s"`
	Threshold int                    `json:"threshold"`
	CooldownS int                    `json:"cooldown_s"`
	Target    map[string]interface{} `json:"target"`
	Notify    map[string]interface{} `json:"notify"`
	Builtin   bool                   `json:"builtin"`
}

type Alert struct {
	ID int64 `json:"id"`
	// AlertID 是对外展示的告警号（ALT-20261206-0000000004），由主键与发生时间派生。
	AlertID    string                 `json:"alert_id"`
	RuleID     *int64                 `json:"rule_id"`
	RuleName   string                 `json:"rule_name"`
	Kind       string                 `json:"kind"`
	HostID     *string                `json:"host_id"`
	Hostname   string                 `json:"hostname"`
	Severity   string                 `json:"severity"`
	AlertLevel int                    `json:"alert_level"`
	Title      string                 `json:"title"`
	Detail     map[string]interface{} `json:"detail"`
	Status     string                 `json:"status"`
	HitCount   int                    `json:"hit_count"`
	FirstSeen  time.Time              `json:"first_seen"`
	LastSeen   time.Time              `json:"last_seen"`
	AckedBy    string                 `json:"acked_by"`
	AckedAt    *time.Time             `json:"acked_at"`
	ResolvedAt *time.Time             `json:"resolved_at"`
	// MergeKey 同一规则 + 同一 IP/事件 的归并键；窗口内再次命中会累加到同一条告警。
	MergeKey string     `json:"merge_key,omitempty"`
	Hits     []EventHit `json:"hits,omitempty"`
	// Advice 规则里补充的处置建议，触发时快照进告警，改规则不影响历史记录。
	Advice string `json:"advice,omitempty"`
	// Category 区分安全告警（security）与运维告警（ops：离线/指标/端口/系统日志）。
	// 安全中心只展示 security；运维类在事件中心呈现。空值为历史数据，查询时按 kind 兜底。
	Category string `json:"category,omitempty"`
}

// EventSubscription 事件订阅：定义"关心什么"，命中后由事件引擎生成 Event。
// Conditions 按 kind 解释：
//   log          -> keyword / severity[] / category[] / event[] / hostname / source / field{key,value}
//   host_online  -> hostname（可选，精确）；host_offline 同
//   asset_found  -> ip_prefix / hostname（可选）
//   agent_task   -> task_type（可选：config|restart|upgrade|uninstall）
type EventSubscription struct {
	ID         int64                  `json:"id"`
	Name       string                 `json:"name"`
	Kind       string                 `json:"kind"`
	Enabled    bool                   `json:"enabled"`
	Severity   string                 `json:"severity"`
	EventLevel int                    `json:"event_level"`
	Conditions map[string]interface{} `json:"conditions"`
	CooldownS  int                    `json:"cooldown_s"`
	Notify     bool                   `json:"notify"`
	Builtin    bool                   `json:"builtin"`
	CreatedAt  time.Time              `json:"created_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
	Hits       int64                  `json:"hits,omitempty"`
	LastHit    *time.Time             `json:"last_hit,omitempty"`
}

// Event 一条已发生的订阅事件。
type Event struct {
	ID int64 `json:"id"`
	// EventID 是对外展示的事件号（EVT-20261206-0000000010），由主键与发生时间派生。
	EventID   string                 `json:"event_id"`
	SubID     *int64                 `json:"sub_id"`
	SubName   string                 `json:"sub_name"`
	Kind      string                 `json:"kind"`
	Severity  string                 `json:"severity"`
	EventLevel int                    `json:"event_level"`
	Title     string                 `json:"title"`
	// Summary 事件的正文（日志摘要 / 消息），与 Title（订阅名 + 摘要）分开返回，
	// 前端「事件」列只放订阅名，「内容」列单独展示 Summary。
	Summary   string                 `json:"summary"`
	// Source 事件对应的原始日志采集通道（/var/log/auth.log、syslog/udp、journald…），
	// 主机上下线/资产发现这类事件为空，前端按 kind 显示。
	Source    string                 `json:"source"`
	Detail    map[string]interface{} `json:"detail"`
	HostID    *string                `json:"host_id"`
	Hostname  string                 `json:"hostname"`
	Status    string                 `json:"status"`
	CreatedAt time.Time              `json:"created_at"`
	AckedBy   string                 `json:"acked_by"`
	AckedAt   *time.Time             `json:"acked_at"`
	// MergeKey / Hits / Advice 同 Alert：同 IP 同事件在窗口内合并成一条，内部可看多条命中。
	MergeKey  string     `json:"merge_key,omitempty"`
	Hits      []EventHit `json:"hits,omitempty"`
	Advice    string     `json:"advice,omitempty"`
	HitCount  int        `json:"hit_count"`
	FirstSeen time.Time  `json:"first_seen"`
	LastSeen  time.Time  `json:"last_seen"`
}

type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Role        string     `json:"role"`
	Email       string     `json:"email"`
	Phone       string     `json:"phone"`
	Avatar      string     `json:"avatar"`
	Disabled    bool       `json:"disabled"`
	LastLoginAt *time.Time `json:"last_login_at"`
	CreatedAt   time.Time  `json:"created_at"`
	// 认证相关字段只对本人/管理员可见，且 secret 永不出接口（JSON 用 "-"）。
	FailedAttempts     int        `json:"failed_attempts"`
	LockedUntil        *time.Time `json:"locked_until"`
	TOTPEnabled        bool       `json:"totp_enabled"`
	// MustChangePassword 为 true 时登录接口会要求先改密码再放行（出厂默认密码场景）。
	MustChangePassword bool      `json:"-"`
	PasswordChangedAt  time.Time  `json:"password_changed_at"`
	TOTPSecret         string     `json:"-"`
}

// Role 角色：permissions 是权限点字符串数组，如 ["logs.view","logs.operate"]。
// admin 内置角色的 permissions 为 ["*"]，表示全权限。
type Role struct {
	ID          int64     `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions"`
	Builtin     bool      `json:"builtin"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Asset struct {
	IP        string      `json:"ip"`
	Hostname  string      `json:"hostname"`
	MAC       string      `json:"mac"`
	Vendor    string      `json:"vendor"`
	OSGuess   string      `json:"os_guess"`
	Ports     []PortInfo  `json:"ports"`
	OpenCount int         `json:"open_count"`
	FirstSeen time.Time   `json:"first_seen"`
	LastSeen  time.Time   `json:"last_seen"`
}

type PortInfo struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`
	State   string `json:"state"`
	Service string `json:"service"`
	Product string `json:"product"`
	Version string `json:"version"`
}

type ScanJob struct {
	ID         string     `json:"id"`
	Target     string     `json:"target"`
	Ports      string     `json:"ports"`
	Args       string     `json:"args"`
	Status     string     `json:"status"`
	HostsFound int        `json:"hosts_found"`
	PortsFound int        `json:"ports_found"`
	Error      string     `json:"error"`
	CreatedBy  string     `json:"created_by"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}
