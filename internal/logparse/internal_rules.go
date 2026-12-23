package logparse

import (
	"fmt"

	"github.com/loglens/loglens/internal/store"
)

// 程序内置解析器的登记目录。
//
// 这些解析器由代码实现，不是规则库里那种「一条正则一套模板」：
//   - field 族：先由识别器认出字段，再由字段条件判事件（parse.go / field_rules.go）
//   - builtin 族：写死的整行正则（parse.go 的 rules）
//   - 程序化族：systemd 动词、Windows 事件号这类要查表/映射的归类
//
// 它们登记进规则库时，**和自定义规则一样是全字段可编辑的**：正则可以改写
// （写进 parse_rules.pattern_override，改写后在解析期优先命中，见 library.go 的
// applyOverrides），字段映射、摘要模板、事件名、归类、等级、标签都能改。
// 不再有「程序内置、只读」这种说法——规则库里没有不可改的条目。
//
// 命名约定：`厂商 系统/平台 · 组件/型号 · 事件（原文关键字）`。
// 名字要能单独看懂「这条规则认谁的哪种日志」，所以厂商、系统版本、组件都写进
// Name；同时拆到 vendor / device / model 三列，供规则库按厂商文件夹分组。
//
// 其余约定：
//   - key 用事件名（与日志 fields.parser 去掉 field:/builtin: 前缀后一致），
//     前端按 key 找得到这条规则，历史日志也能追溯。
//   - pattern 必须是单行、可编译的正则：它是「默认正则」，也是编辑弹窗里
//     点「恢复默认」拿回来的那份口径。
//   - priority 从 900 起：这些条目排在规则库末尾。
type internalRule struct {
	Key    string
	Vendor string
	// Device 是系统/平台（Ubuntu 20.04、Comware V7、Windows Server 2019），
	// Model 是组件/型号（OpenSSH sshd、SESSION 模块、事件号 4624）。
	Device   string
	Model    string
	Name     string
	Category string
	Severity string
	Event    string
	Tags     []string
	Pattern  string
	Note     string
	// Sample 真实日志样例：规则库里最常被问的是「这条规则认哪种日志」，
	// 一行样例比一段说明更有说服力，也方便现场对照。
	Sample   string
	Priority int
}

var internalRuleList = []internalRule{
	// ---------- 字段规则：SSH ----------
	{
		Key: "ssh.login_success",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/auth.log）", Model: "OpenSSH sshd 8.2+",
		Name: "Linux Ubuntu/Debian · OpenSSH sshd · SSH 登录成功（Accepted password/publickey）",
		Category: "audit", Severity: "info", Event: "ssh.login_success",
		Tags:     []string{TagAudit, TagSecurity},
		Pattern:  `^Accepted (?P<auth_method>\S+) for (?P<user>\S+) from (?P<src_ip>\S+) port (?P<src_port>\d+)`,
		Note:     "识别器认出 auth_method / user / src_ip / src_port 后，字段条件判为登录成功（action=accepted，且 user、src_ip 非空）。",
		Priority: 900,
	},
	{
		Key: "ssh.login_failed",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/auth.log）", Model: "OpenSSH sshd 8.2+",
		Name: "Linux Ubuntu/Debian · OpenSSH sshd · SSH 登录失败（Failed password）",
		Category: "security", Severity: "warning", Event: "ssh.login_failed",
		Tags:     []string{TagSecurity},
		Pattern:  `^Failed (?P<auth_method>\S+) for (?:invalid user )?(?P<user>\S+) from (?P<src_ip>\S+) port (?P<src_port>\d+)`,
		Note:     "字段条件 action=failed 且 user 非空；带 invalid user 的会额外写 invalid_user 标记。",
		Priority: 901,
	},
	{
		Key: "ssh.invalid_user",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/auth.log）", Model: "OpenSSH sshd 8.2+",
		Name: "Linux Ubuntu/Debian · OpenSSH sshd · SSH 非法用户名尝试（Invalid user）",
		Category: "security", Severity: "warning", Event: "ssh.invalid_user",
		Tags:     []string{TagSecurity},
		Pattern:  `^Invalid user (?P<user>\S+) from (?P<src_ip>\S+)`,
		Note:     "字段条件 action=invalid_user；常见于暴力破解扫描的第一波试探。",
		Priority: 902,
	},
	{
		Key: "ssh.auth_exceeded",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/auth.log）", Model: "OpenSSH sshd 8.2+",
		Name: "Linux Ubuntu/Debian · OpenSSH sshd · SSH 认证次数超限（maximum authentication attempts）",
		Category: "security", Severity: "warning", Event: "ssh.auth_exceeded",
		Tags:     []string{TagSecurity},
		Pattern:  `maximum authentication attempts exceeded for (?P<user>\S+) from (?P<src_ip>\S+)`,
		Note:     "字段条件 action=auth_exceeded；同源连续出现要按暴力破解处理。",
		Priority: 903,
	},
	{
		Key: "ssh.connection_closed",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/auth.log）", Model: "OpenSSH sshd 8.2+",
		Name: "Linux Ubuntu/Debian · OpenSSH sshd · SSH 连接被对端关闭（Connection closed by）",
		Category: "audit", Severity: "notice", Event: "ssh.connection_closed",
		Pattern:  `^Connection closed by (?:authenticating user (?P<user>\S+) )?(?P<src_ip>\S+) port (?P<src_port>\d+)`,
		Note:     "字段条件 action=connection_closed；对端先断开，与「被踢掉」分开统计。",
		Priority: 904,
	},
	{
		Key: "ssh.disconnected",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/auth.log）", Model: "OpenSSH sshd 8.2+",
		Name: "Linux Ubuntu/Debian · OpenSSH sshd · SSH 主动断开（Disconnected from）",
		Category: "audit", Severity: "notice", Event: "ssh.disconnected",
		Pattern:  `^(?:Disconnected from|Received disconnect from) (?:(?:invalid user|authenticating user|user) (?P<user>\S+) )?(?P<src_ip>\S+) port (?P<src_port>\d+)`,
		Note:     "字段条件 action=disconnected；兼容 user / invalid user / authenticating user 前缀，正文带 [preauth] 时额外写 preauth 标记。",
		Priority: 905,
	},

	// ---------- 字段规则：HTTP ----------
	{
		Key: "http.access",
		Vendor: "Nginx", Device: "Nginx 1.18+ / Apache 2.4 / uvicorn", Model: "access_log（combined 格式）",
		Name: "Nginx/Apache · access_log · HTTP 访问日志（combined）",
		Category: "app", Severity: "info", Event: "http.access",
		Pattern:  `^(?P<src_ip>\S+) \S+ \S+ \[(?P<time_local>[^\]]+)\] "(?P<method>[A-Z]+) (?P<path>\S+)[^"]*" (?P<status>\d{3}) (?P<bytes>\d+)`,
		Note:     "组合格式日志与 uvicorn/ASGI 写法都走字段判定（method、path、status 齐了就是访问日志）；5xx 额外写 server_error 标记。",
		Priority: 920,
	},
	{
		Key: "http.error",
		Vendor: "Nginx", Device: "Nginx 1.18+（error_log）", Model: "error_log",
		Name: "Nginx · error_log · HTTP 服务错误（[error]/[crit]）",
		Category: "app", Severity: "error", Event: "http.error",
		Pattern:  `^\[(?P<level_raw>error|crit|alert|emerg)\] \d+#\d+: (?:\*?\d+ )?(?P<detail>.*)$`,
		Note:     "字段条件 action=http_error；error.log 的等级词写进 level_raw，正文写进 detail。",
		Priority: 921,
	},

	// ---------- 字段规则：网络设备会话 / 策略 / 链接 ----------
	{
		Key: "fw.session",
		Vendor: "H3C", Device: "Comware V5/V7（兼容 Cisco ASA 302013、华为 USG、Juniper SRX、FortiGate）", Model: "session/6/SESSION_IPV4_FLOW",
		Name: "H3C Comware · SESSION 模块 · 会话建立/结束（兼容 Cisco ASA / 华为 / Juniper / FortiGate）",
		Category: "security", Severity: "notice", Event: "fw.session",
		Tags:     []string{TagSecurity},
		Pattern:  `(?:SESSION_IPV4_FLOW|SESSION_IPV6_FLOW|SrcIPAddr\(\d+\)=|%ASA-\d-(?:302013|302014)|RT_FLOW_SESSION_(?:CREATE|CLOSE)|type="traffic")`,
		Note:     "会话建立（session_created）/ 会话结束（session_deleted）/ SESSION·NAT 报文头兜底三条字段条件，共用这一个事件；NAT 前源目地址与转换结果分别写进字段。",
		Sample:   "<134>Dec 08 2026 10:00:00 H3C %%10 VsysId:1 session/6/SESSION_IPV4_FLOW: Protocol(1001)=TCP;SrcIPAddr(1003)=10.208.223.103;SrcPort(1004)=53148;NatSrcIPAddr(1005)=202.102.152.3;NatSrcPort(1006)=40001;DstIPAddr(1007)=202.102.152.3;DstPort(1008)=53;Event(1048)=(8)Session created;",
		Priority: 940,
	},
	{
		Key: "fw.policy",
		Vendor: "Cisco", Device: "ASA 9.x / IOS（兼容华为 POLICYDENY、天融信、深信服、Juniper、FortiGate、Palo Alto）", Model: "%ASA-*-106023 / IPACCESSLOG",
		Name: "Cisco ASA · 106023 访问控制 · 策略拒绝/放行（兼容华为 / 深信服 / Juniper / Palo Alto）",
		Category: "security", Severity: "warning", Event: "fw.policy",
		Tags:     []string{TagSecurity},
		Pattern:  `(?:%ASA-\d-106023|%SEC-\d-IPACCESSLOG[DP]|POLICY(?:PERMIT|DENY)|ACTION=(?:DENY|PERMIT)|action="(?:deny|allow|drop)")`,
		Note:     "按字段判：action=deny 且有源目地址 → 拒绝；action=permit → 放行。Cisco ASA 106023/106100、Cisco IOS ACL、华为 POLICYDENY、天融信、深信服、Juniper DENY、FortiGate、Palo Alto 共用。",
		Sample:   "%ASA-4-106023: Deny tcp src outside:203.0.113.10/52100 dst inside:10.0.0.50/22 by access-group \"outside_access_in\"",
		Priority: 941,
	},
	{
		Key: "ids.alert",
		Vendor: "Huawei", Device: "USG / IPS（兼容 H3C IPS、FortiGate 病毒、Palo Alto threat、WAF）", Model: "IPS/4/DETECT",
		Name: "华为 USG · IPS 模块 · 入侵与威胁检测告警（IPS/AV/WAF）",
		Category: "security", Severity: "warning", Event: "ids.alert",
		Tags:     []string{TagSecurity},
		Pattern:  `(?:%%\d*(?:IPS|AV|WAF)/\d/[A-Z_]+|攻击类型|漏洞名称|threat_type=|SignName=|subtype="(?:virus|ips|webfilter)")`,
		Note:     "识别器把攻击类型 / 漏洞名称 / 签名名统一写进 threat，等级写进 severity_raw；字段条件「有 threat、有源地址」即判为威胁告警。",
		Sample:   "%%01IPS/4/DETECT(l): An intrusion was detected. (SyslogId=1, SrcIp=192.168.1.10, DstIp=192.168.1.20, SrcPort=52341, DstPort=80, SignName=Apache Struts2 RCE, Severity=high, Action=deny)",
		Priority: 942,
	},
	{
		Key: "net.link_down",
		Vendor: "Cisco", Device: "IOS / NX-OS（兼容锐捷、H3C、华为、山石）", Model: "%LINK-3-UPDOWN",
		Name: "Cisco IOS · LINK 模块 · 接口 down（%LINK-3-UPDOWN）",
		Category: "network", Severity: "warning", Event: "net.link_down",
		Pattern:  `(?:%LINK-\d-UPDOWN: Interface .*changed state to down|IFNET/\d/LINK_UPDOWN|link status is DOWN|turn to (?:physical )?down)`,
		Note:     "识别器把接口名写进 iface、状态写进 link_state；字段条件 link_state=down。Cisco / 锐捷 / H3C / 华为 / Hillstone 共用。",
		Sample:   "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to down",
		Priority: 943,
	},
	{
		Key: "net.link_up",
		Vendor: "Cisco", Device: "IOS / NX-OS（兼容锐捷、H3C、华为、山石）", Model: "%LINK-3-UPDOWN",
		Name: "Cisco IOS · LINK 模块 · 接口 up（%LINK-3-UPDOWN）",
		Category: "network", Severity: "info", Event: "net.link_up",
		Pattern:  `(?:%LINK-\d-UPDOWN: Interface .*changed state to up|IFNET/\d/LINK_UPDOWN|link status is UP|turn to (?:physical )?up)`,
		Note:     "与 net.link_down 同一套字段，状态为 up 时归到这里；用于对比「掉了多久、恢复没有」。",
		Sample:   "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to up",
		Priority: 944,
	},
	{
		Key: "net.login_success",
		Vendor: "Cisco", Device: "ASA / IOS（兼容 H3C SHELL_LOGIN、锐捷 LOGIN_SUCCESS、山石 LOGIN）", Model: "%SEC_LOGIN-5-LOGIN_SUCCESS",
		Name: "Cisco ASA · SEC_LOGIN 模块 · 设备登录成功（%SEC_LOGIN-5-LOGIN_SUCCESS）",
		Category: "security", Severity: "info", Event: "net.login_success",
		Tags:     []string{TagAudit, TagSecurity},
		Pattern:  `(?:%SEC_LOGIN-\d-LOGIN_SUCCESS|%LOGIN-\d-LOGIN_SUCCESS|SHELL_LOGIN|SSH_LOGIN|logged in from)`,
		Note:     "Cisco SEC_LOGIN、锐捷 LOGIN_SUCCESS、H3C SHELL/SSH_LOGIN、Hillstone LOGIN 共用；用户名写 user、来源写 src_ip。",
		Sample:   "%SEC_LOGIN-5-LOGIN_SUCCESS: Login Success [user: admin] [Source: 10.1.1.5] [localport: 22] at 09:00:00 UTC Mon Dec 8 2026",
		Priority: 945,
	},
	{
		Key: "net.login_failed",
		Vendor: "Cisco", Device: "ASA / IOS（兼容锐捷、H3C、山石的登录失败）", Model: "%SEC_LOGIN-4-LOGIN_FAILED",
		Name: "Cisco ASA · SEC_LOGIN 模块 · 设备登录失败（%SEC_LOGIN-4-LOGIN_FAILED）",
		Category: "security", Severity: "warning", Event: "net.login_failed",
		Tags:     []string{TagSecurity},
		Pattern:  `(?:%SEC_LOGIN-\d-LOGIN_FAILED|%LOGIN-\d-LOGIN_FAILED|login failed|authentication failed)`,
		Note:     "与登录成功相对；同一来源短时间内多次失败要按暴力破解看。",
		Sample:   "%SEC_LOGIN-4-LOGIN_FAILED: Login failed [user: admin] [Source: 10.1.1.5] [localport: 22] at 09:00:12 UTC Mon Dec 8 2026",
		Priority: 946,
	},
	{
		Key: "net.logout",
		Vendor: "Ruijie", Device: "RGOS 11.x（兼容山石 Hillstone LOGIN）", Model: "%LOGIN-5-LOGOUT",
		Name: "锐捷 RGOS · LOGIN 模块 · 设备登出（%LOGIN-5-LOGOUT）",
		Category: "security", Severity: "info", Event: "net.logout",
		Pattern:  `(?:%LOGIN-\d-LOGOUT|logged out from)`,
		Note:     "锐捷 / Hillstone 的登出日志；与登录成功成对，用于算会话时长与在线管理员。",
		Sample:   "%LOGIN-5-LOGOUT: User (admin) logout from vty0(172.25.0.191).",
		Priority: 947,
	},
	{
		Key: "net.config",
		Vendor: "Cisco", Device: "IOS / NX-OS（兼容锐捷 EXEC_CMD）", Model: "%SYS-5-CONFIG_I",
		Name: "Cisco IOS · SYS 模块 · 设备配置变更（%SYS-5-CONFIG_I）",
		Category: "network", Severity: "notice", Event: "net.config",
		Tags:     []string{TagAudit},
		Pattern:  `(?:%SYS-\d-CONFIG_I|%CLI-\d-EXEC_CMD|Configured from console)`,
		Note:     "Cisco CONFIG_I、锐捷 EXEC_CMD 等；审计留痕的主干事件。",
		Sample:   "%SYS-5-CONFIG_I: Configured from console by vty0 (10.1.1.5)",
		Priority: 948,
	},
	{
		Key: "net.attack",
		Vendor: "Ruijie", Device: "RGOS（兼容 H3C ATTACK 模块）", Model: "%EF_RNFP-5-ATTACK",
		Name: "锐捷 RGOS · EF_RNFP 模块 · 设备自身被攻击（%EF_RNFP-*-ATTACK）",
		Category: "security", Severity: "warning", Event: "net.attack",
		Tags:     []string{TagSecurity},
		Pattern:  `(?:%EF_RNFP-\d-ATTACK|ATTACK/\d/)`,
		Note:     "锐捷 EF_RNFP-ATTACK、H3C ATTACK 模块等设备自检告警；来源 IP 与报文数写进字段。",
		Sample:   "%EF_RNFP-5-ATTACK: System attack record at 2026-12-08 09:35:27, System was attacked for 9s. Total 3664 pkts, 234496 bytes. TOP1 ip.192.168.1.1: 3664 pkts, 234496 bytes, from Gi0/0.",
		Priority: 949,
	},
	{
		Key: "net.loop",
		Vendor: "Ruijie", Device: "RGOS 11.x", Model: "%RLDP-3-LINK_DETECT_ERROR",
		Name: "锐捷 RGOS · RLDP 模块 · 网络环路检测（%RLDP-3-LINK_DETECT_ERROR）",
		Category: "network", Severity: "warning", Event: "net.loop",
		Pattern:  `(?:%RLDP-\d-LINK_DETECT_ERROR|loop detection error)`,
		Note:     "锐捷 RLDP 检测到环路会直接 errordisable 端口；接口名写 iface。",
		Sample:   "%RLDP-3-LINK_DETECT_ERROR: loop detection error detect on interface GigabitEthernet 0/7,set this interface errordisable!",
		Priority: 950,
	},
	{
		Key: "net.routing",
		Vendor: "Cisco", Device: "IOS / NX-OS（兼容华为、H3C 的 OSPF/BGP）", Model: "%OSPF-5-ADJCHG / %BGP-4-ADJCHANGE",
		Name: "Cisco IOS · OSPF/BGP 模块 · 路由邻居状态变化（%OSPF-5-ADJCHG）",
		Category: "network", Severity: "notice", Event: "net.routing",
		Pattern:  `(?:%OSPF-\d-ADJCHG|BGP-\d-ADJCHANGE|Nbr \S+ on \S+ from \S+ to \S+)`,
		Note:     "OSPF ADJCHG / BGP 邻居状态迁移；邻居地址与前后状态写进字段。",
		Sample:   "%OSPF-5-ADJCHG: Process 1, Nbr 10.0.0.2 on GigabitEthernet0/1 from LOADING to FULL, Loading Done",
		Priority: 951,
	},
	{
		Key: "net.module",
		Vendor: "H3C", Device: "Comware V5/V7（华为 VRP 同格式）", Model: "%%模块/级别/类型 报文头",
		Name: "H3C Comware · %% 报文头 · 网络设备模块日志兜底（模块/级别/类型）",
		Category: "network", Severity: "notice", Event: "net.module",
		Pattern:  `%%\d*(?:VsysId:\d+\s+)?[A-Za-z][A-Za-z0-9_]*/\d/[A-Za-z][A-Za-z0-9_]*`,
		Note:     "认得出 %% 报文头（模块 + 类型）但没有更具体的字段条件命中时归到这里；比落到「未知」可读。",
		Sample:   "%%10IFNET/3/LINK_UPDOWN: -Slot=2; Interface GigabitEthernet2/0/1 has turned into DOWN state.",
		Priority: 952,
	},

	// ---------- 内置整行正则 ----------
	{
		Key: "sudo.command",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（auth.log）", Model: "sudo 1.8+",
		Name: "Linux Ubuntu/Debian · sudo · 提权执行命令（USER=/COMMAND=）",
		Category: "system", Severity: "notice", Event: "sudo.command",
		Tags:     []string{TagAudit},
		Pattern:  `^\s*(?P<user>\S+) : .*USER=(?P<target_user>\S+) ; COMMAND=(?P<command>.*)$`,
		Note:     "提取执行用户、目标用户与完整命令；这是审计视图的主干事件。",
		Priority: 960,
	},
	{
		Key: "auth.failure",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（auth.log）", Model: "pam_unix / su / login",
		Name: "Linux Ubuntu/Debian · PAM · 认证失败（authentication failure）",
		Category: "security", Severity: "warning", Event: "auth.failure",
		Tags:     []string{TagSecurity},
		Pattern:  `authentication failure;.*user=(?P<user>\S+)`,
		Note:     "su / login / sshd 共用，只提用户名；来源地址常在另一行，需要按时间关联。",
		Priority: 961,
	},
	{
		Key: "user.created",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（auth.log）", Model: "useradd",
		Name: "Linux Ubuntu/Debian · useradd · 新建系统用户（new user: name=）",
		Category: "security", Severity: "warning", Event: "user.created",
		Tags:     []string{TagAudit, TagSecurity},
		Pattern:  `new user: name=(?P<user>\S+?),`,
		Note:     "useradd 添加账号；现场敏感度高，建议按资产设告警。",
		Priority: 962,
	},
	{
		Key: "user.password_changed",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（auth.log）", Model: "passwd",
		Name: "Linux Ubuntu/Debian · passwd · 用户密码被修改（password changed）",
		Category: "security", Severity: "notice", Event: "user.password_changed",
		Tags:     []string{TagAudit, TagSecurity},
		Pattern:  `user '?(?P<user>\S+?)'? (?:password changed|changed password)`,
		Note:     "passwd 修改密码；本人改密与管理员重置在原文里同样写法，靠执行上下文区分。",
		Priority: 963,
	},
	{
		Key: "net.link_state",
		Vendor: "Linux", Device: "Ubuntu 20.04（NetworkManager 1.36）", Model: "NetworkManager",
		Name: "Linux NetworkManager · 网卡 · 链路状态迁移（state change）",
		Category: "network", Severity: "info", Event: "net.link_state",
		Pattern:  `device \((?P<iface>\S+)\): state change: (?P<from_state>\S+) -> (?P<to_state>\S+)`,
		Note:     "迁移到 failed/deactivating 的单独提为 warning 并写 link_down 标记；网卡掉线的主要线索。",
		Priority: 964,
	},
	{
		Key: "kernel.oom_kill",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（kern.log）", Model: "kernel OOM Killer",
		Name: "Linux kernel · OOM Killer · 内存耗尽杀进程（Killed process）",
		Category: "system", Severity: "critical", Event: "kernel.oom_kill",
		Pattern:  `Out of memory: Killed process (?P<pid>\d+) \((?P<process>\S+)\)`,
		Note:     "内存耗尽触发 OOM Killer；被杀的进程名与 PID 都写进字段。",
		Priority: 965,
	},
	{
		Key: "kernel.segfault",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（kern.log）", Model: "kernel",
		Name: "Linux kernel · 段错误 · 进程崩溃（segfault at）",
		Category: "system", Severity: "error", Event: "kernel.segfault",
		Pattern:  `segfault at .* (?:in )?(?P<process>\S+)`,
		Note:     "进程段错误；同一进程反复出现说明二进制或内存有问题。",
		Priority: 966,
	},
	{
		Key: "service.failed",
		Vendor: "Linux", Device: "systemd 245+（Ubuntu 20.04 起）", Model: "systemd 服务单元",
		Name: "Linux systemd · 服务单元 · 启动/停止失败（Failed to start）",
		Category: "system", Severity: "error", Event: "service.failed",
		Pattern:  `(?:Failed|failed) to (?:start|stop) (?P<service>\S+)`,
		Note:     "覆盖 Failed to start/stop、Job failed、xxx.service: Failed 三种写法；失败的服务名写进 service。",
		Priority: 967,
	},
	{
		Key: "service.started",
		Vendor: "Linux", Device: "systemd 245+（Ubuntu 20.04 起）", Model: "systemd 服务单元",
		Name: "Linux systemd · 服务单元 · 服务已启动（Started）",
		Category: "system", Severity: "notice", Event: "service.started",
		Pattern:  `(?:Started|Starting) (?P<service>\S+)`,
		Note:     "只在来源是 systemd 系或正文带单元名时才认，避免把应用的「Started server process」当成服务启停。",
		Priority: 968,
	},
	{
		Key: "service.stopped",
		Vendor: "Linux", Device: "systemd 245+（Ubuntu 20.04 起）", Model: "systemd 服务单元",
		Name: "Linux systemd · 服务单元 · 服务已停止（Stopped/Deactivated）",
		Category: "system", Severity: "notice", Event: "service.stopped",
		Pattern:  `(?:Stopped|Stopping|Finished) (?P<service>\S+)|(?P<service2>\S+): Deactivated`,
		Note:     "覆盖 Stopped / Stopping / Finished 与「单元名: Deactivated」；判定前同样校验来源与单元名。",
		Priority: 969,
	},
	{
		Key: "service.scope_consumed",
		Vendor: "Linux", Device: "systemd 245+（Ubuntu 20.04 起）", Model: "session-*.scope",
		Name: "Linux systemd · session scope · 会话资源消耗（Consumed）",
		Category: "system", Severity: "info", Event: "service.scope_consumed",
		Pattern:  `^(?P<scope>\S+\.scope): Consumed (?P<usage>.+?) (?:CPU time|memory)`,
		Note:     "session-xxx.scope 的 CPU / 内存汇总，用于排查「谁把机器拖慢了」。",
		Priority: 970,
	},
	{
		Key: "selinux.denied",
		Vendor: "Linux", Device: "RHEL / CentOS 7+（SELinux 强制模式）", Model: "SELinux AVC",
		Name: "Linux SELinux · AVC · 策略拒绝访问（type=AVC denied）",
		Category: "security", Severity: "warning", Event: "selinux.denied",
		Tags:     []string{TagSecurity},
		Pattern:  `type=AVC .*denied`,
		Note:     "AVC denied；策略拦下来的访问，与防火墙拒绝分开归类。",
		Priority: 971,
	},
	{
		Key: "auth.session",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（auth.log）", Model: "pam_unix(sshd:session) / systemd-logind",
		Name: "Linux pam_unix · session 模块 · 用户会话打开/关闭（session opened/closed）",
		Category: "system", Severity: "info", Event: "auth.session",
		Pattern:  `pam_unix\([^)]*:session\): session (opened|closed) for user ([^ (]+)`,
		Note:     "pam_unix、systemd-logind 的 New session / Session logged out / Removed session 都归到这里；机制心跳量大，默认不打审计标签。",
		Priority: 972,
	},
	{
		Key: "cron.job",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（syslog）", Model: "cron / CRON",
		Name: "Linux cron · CRON 模块 · 定时任务执行（CMD）",
		Category: "system", Severity: "info", Event: "cron.job",
		Pattern:  `(?:CRON\[\d+\]:\s*)?\((?P<user>[^)]*)\)\s+CMD\s+\((?P<command>.*)\)`,
		Note:     "兼容 syslog 的 CRON[...] 前缀与 journald 的裸写法；用户与命令行都写进字段。",
		Priority: 973,
	},

	// ---------- 程序化归类：systemd 单元族 ----------
	{
		Key: "systemd.socket_listen",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 套接字开始监听（Listening on）",
		Category: "system", Severity: "info", Event: "systemd.socket_listen",
		Pattern:  `^Listening on (?P<unit>\S+\.socket)`, Priority: 1100,
		Note: "systemd 的动词族按表映射到事件名，单元名写进 unit 字段。",
	},
	{
		Key: "systemd.socket_close",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 套接字关闭（Closed *.socket）",
		Category: "system", Severity: "info", Event: "systemd.socket_close",
		Pattern:  `^Closed (?P<unit>\S+\.socket)`, Priority: 1101,
		Note: "只认 .socket 结尾，避免把应用的「Closed connection」吞成套接字事件。",
	},
	{
		Key: "systemd.target_reached",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 启动目标达成（Reached target）",
		Category: "system", Severity: "info", Event: "systemd.target_reached",
		Pattern:  `^Reached target (?P<unit>\S+)`, Priority: 1102,
		Note: "开机/切换运行级别的例行日志。",
	},
	{
		Key: "systemd.slice_created",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 创建资源切片（Created slice）",
		Category: "system", Severity: "info", Event: "systemd.slice_created",
		Pattern:  `^Created slice (?P<unit>\S+)`, Priority: 1103,
		Note: "user-1000.slice 这类用户会话切片。",
	},
	{
		Key: "systemd.slice_removed",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 移除资源切片（Removed slice）",
		Category: "system", Severity: "info", Event: "systemd.slice_removed",
		Pattern:  `^Removed slice (?P<unit>\S+)`, Priority: 1104,
		Note: "会话结束后回收切片。",
	},
	{
		Key: "systemd.job_queued",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 启动任务入队（Queued start job）",
		Category: "system", Severity: "info", Event: "systemd.job_queued",
		Pattern:  `^Queued start job for (?P<unit>\S+)`, Priority: 1105,
		Note: "启动流程中的排队动作。",
	},
	{
		Key: "systemd.unit_activating",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 单元正在启动（Activating）",
		Category: "system", Severity: "info", Event: "systemd.unit_activating",
		Pattern:  `^Activating (?P<unit>\S+)`, Priority: 1106,
		Note: "与 service.started 分开：这里只有启动意图，还没成功。",
	},
	{
		Key: "systemd.unit_deactivating",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 单元正在停止（Deactivating）",
		Category: "system", Severity: "info", Event: "systemd.unit_deactivating",
		Pattern:  `^Deactivating (?P<unit>\S+)`, Priority: 1107,
		Note: "停止中；真正的结果是 Deactivated 或 Failed。",
	},
	{
		Key: "systemd.unit_reloading",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 单元正在重载（Reloading）",
		Category: "system", Severity: "info", Event: "systemd.unit_reloading",
		Pattern:  `^Reloading (?P<unit>\S+)`, Priority: 1108,
		Note: "配置重载中。",
	},
	{
		Key: "systemd.unit_reloaded",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 单元重载完成（Reloaded）",
		Category: "system", Severity: "info", Event: "systemd.unit_reloaded",
		Pattern:  `^Reloaded (?P<unit>\S+)`, Priority: 1109,
		Note: "配置重载完成。",
	},
	{
		Key: "systemd.mount",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 挂载文件系统（Mounting/Mounted）",
		Category: "system", Severity: "info", Event: "systemd.mount",
		Pattern:  `^Mount(?:ing|ed) (?P<unit>\S+)`, Priority: 1110,
		Note: "挂载点变化，含 fstab 自动挂载失败前后的线索。",
	},
	{
		Key: "systemd.unmount",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 卸载文件系统（Unmounting/Unmounted）",
		Category: "system", Severity: "info", Event: "systemd.unmount",
		Pattern:  `^Unmount(?:ing|ed) (?P<unit>\S+)`, Priority: 1111,
		Note: "卸载动作。",
	},
	{
		Key: "systemd.boot",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · 启动流程 · 系统启动完成（Startup finished in）",
		Category: "system", Severity: "info", Event: "systemd.boot",
		Pattern:  `^Startup finished in (?P<duration>.+)$`, Priority: 1112,
		Note: "开机耗时（kernel + userspace）写进 duration，用于对比重启前后。",
	},
	{
		Key: "systemd.unit_state",
		Vendor: "Linux", Device: "systemd 245+", Model: "systemd unit 生命周期",
		Name: "Linux systemd · unit 生命周期 · 单元状态兜底（单元名: 状态）",
		Category: "system", Severity: "info", Event: "systemd.unit_state",
		Pattern:  `^(?P<unit>\S+\.(?:service|socket|target|timer|mount|scope|slice|swap|path|device)): (?P<state>.+)$`,
		Priority: 1113,
		Note: "兜底形态：`单元名: Succeeded / Failed with result 'exit-code'`；带 Failed 时提为 error。",
	},
	{
		Key: "motd.banner",
		Vendor: "Linux", Device: "Ubuntu 20.04 / Debian 11（/var/log/syslog）", Model: "50-motd-news",
		Name: "Linux Ubuntu · 登录欢迎信息（50-motd-news 公告横幅）",
		Category: "system", Severity: "info", Event: "motd.banner",
		Pattern:  `^.+$`, Priority: 1300,
		Sample:   " * Canonical Workshop gives developers fast, composable, reproducible, and",
		Note:     "Ubuntu 登录时由 50-motd-news 打印的公告横幅（按行被 syslog 采回），不是业务事件；按应用名归类。",
	},
}

// windowsInternalRules Windows 安全/系统日志按事件号归类，事件号是唯一口径，
// 这里按事件号生成条目，避免十几条重复样板。
var windowsInternalRules = []struct {
	ID       string
	Key      string
	Name     string
	Category string
	Severity string
	Tags     []string
}{
	{"4624", "win.login_success", "交互式登录成功", "audit", "info", []string{TagAudit, TagSecurity}},
	{"4625", "win.login_failed", "登录失败", "security", "warning", []string{TagSecurity}},
	{"4634", "win.logoff", "注销", "audit", "info", []string{TagAudit}},
	{"4648", "win.explicit_logon", "显式凭据登录", "audit", "notice", []string{TagAudit, TagSecurity}},
	{"4672", "win.special_privileges", "分配特殊权限", "audit", "notice", []string{TagAudit, TagSecurity}},
	{"4688", "win.process_created", "进程创建", "system", "info", []string{TagAudit}},
	{"4720", "win.user_created", "创建用户账户", "security", "warning", []string{TagAudit, TagSecurity}},
	{"4726", "win.user_deleted", "删除用户账户", "security", "warning", []string{TagAudit, TagSecurity}},
	{"4728", "win.group_member_added", "加入全局组", "security", "warning", []string{TagAudit, TagSecurity}},
	{"4740", "win.account_locked", "账户被锁定", "security", "warning", []string{TagAudit, TagSecurity}},
	{"1102", "win.audit_log_cleared", "审计日志被清除", "security", "critical", []string{TagAudit, TagSecurity}},
	{"7045", "win.service_installed", "安装新服务", "system", "warning", []string{TagAudit}},
	{"7036", "win.service_state", "服务状态变更", "system", "info", nil},
}
func init() {
	for _, w := range windowsInternalRules {
		internalRuleList = append(internalRuleList, internalRule{
			Key: w.Key, Name: "Microsoft Windows · 安全审计 " + w.ID + " · " + w.Name,
			Vendor: "Microsoft", Device: "Windows Server 2016 / 2019 / 2022（安全审计日志）",
			Model: "事件号 " + w.ID,
			Category: w.Category, Severity: w.Severity, Event: w.Key, Tags: w.Tags,
			Pattern:  fmt.Sprintf(`EventID\D{0,2}%s\b`, w.ID),
			Note:     "按 Windows 事件号 " + w.ID + " 归类；事件号是唯一口径，标题写进 event_title。",
			Priority: 1200,
		})
	}
}

// InternalRules 返回程序内置解析器的登记种子，启动时写入规则库。
func InternalRules() []store.ParseRuleSeed {
	out := make([]store.ParseRuleSeed, 0, len(internalRuleList))
	for _, r := range internalRuleList {
		out = append(out, store.ParseRuleSeed{
			Key: r.Key, Name: r.Name, Vendor: r.Vendor, Device: r.Device, Model: r.Model,
			Tags: r.Tags, Category: r.Category, Severity: r.Severity, Risk: -1,
			Event: r.Event, Pattern: r.Pattern, Note: r.Note, Sample: r.Sample, Priority: r.Priority,
			SecEnabled: r.Category == "security",
		})
	}
	return out
}
