package logparse

import (
	"regexp"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// 字段判定层：只认字段，不认原文写法。
//
// 一条规则 = 若干字段条件 + 事件名/分类/等级 + 摘要模板。
// 这样「sshd 说 Accepted password for x from y port z」「nginx 打 "GET /x" 200」
// 这类差异全在识别层收敛掉，判定层只写「有 user、有来源、结果是 accepted ⇒ 登录成功」。
// 换设备、加语言、改措辞都不用动判定规则。
//
// 摘要模板用 {字段名} 占位；一段里任一占位取不到值，整段（连同标签）就不输出，
// 所以「源端口」不会在没 IP 时孤零零留下来。{from} / {to} 是地址组的派生占位。

type fieldCond struct {
	key string
	op  string // has（非空）/ eq（等值，忽略大小写）/ prefix / re
	val string
}

type fieldRule struct {
	event    string
	category string
	severity string
	when     []fieldCond
	summary  string
}

var fieldRules = []fieldRule{
	{
		event: "ssh.login_success", category: "audit", severity: "info",
		when: []fieldCond{
			{key: "action", op: "eq", val: "accepted"},
			{key: "user", op: "has"},
			{key: "src_ip", op: "has"},
		},
		summary: "SSH 登录成功，用户 {user}，{from}",
	},
	{
		event: "ssh.login_failed", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "failed"},
			{key: "user", op: "has"},
		},
		summary: "SSH 登录失败，用户 {user}，{from}",
	},
	{
		event: "ssh.invalid_user", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "invalid_user"},
		},
		summary: "SSH 尝试使用无效用户，用户 {user}，{from}",
	},
	{
		event: "ssh.auth_exceeded", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "auth_exceeded"},
		},
		summary: "SSH 认证次数超限，用户 {user}，{from}",
	},
	{
		event: "ssh.connection_closed", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "action", op: "eq", val: "connection_closed"},
		},
		summary: "SSH 连接被关闭，{from}",
	},
	{
		event: "ssh.disconnected", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "action", op: "eq", val: "disconnected"},
		},
		summary: "SSH 连接断开，用户 {user}，{from}",
	},
	{
		// 判定只要求「有方法、有路径、有状态码」，不要求是哪家 web 服务器：
		// nginx、apache、uvicorn、traefik 的访问日志都落在同一组字段上。
		event: "http.access", category: "app", severity: "info",
		when: []fieldCond{
			{key: "action", op: "eq", val: "access"},
			{key: "method", op: "has"},
			{key: "path", op: "has"},
			{key: "status", op: "has"},
		},
		summary: "HTTP 访问，方法 {method}，路径 {path}，状态码 {status}，{from}",
	},
	{
		// 设备的会话表日志（H3C / 华为 Comware session 模块）：
		// 有会话动作 + 有源目地址就够判了，协议、报文计数有就带上，没有不硬凑。
		event: "fw.session", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "session_action", op: "eq", val: "session_created"},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "会话建立，{proto}，{from} → {to}，发起 {init_pkts} 个报文（{init_bytes} 字节），{nat}",
	},
	{
		event: "fw.session", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "session_action", op: "eq", val: "session_deleted"},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "会话结束，{proto}，{from} → {to}，结束时间 {end_time}，{nat}",
	},
	{
		// 会话开始/结束的另一套字段口径：Palo Alto 的 traffic(start/end)、SonicWall 的
		// "Connection Closed"、Juniper 的 CREATE/CLOSE 都把动作放在 action 里（而不是
		// H3C 的 session_action），两条条件并行，谁有值谁命中。
		event: "fw.session", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "action", op: "eq", val: "session_created"},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "会话建立，{proto}，{from} → {to}，{nat}",
	},
	{
		event: "fw.session", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "action", op: "eq", val: "session_deleted"},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "会话结束，{proto}，{from} → {to}，{nat}",
	},
	{
		// 威胁日志：IPS / WAF / 病毒 / DoS 共用。厂商给的威胁名（攻击类型、漏洞名称、
		// 签名名）都归一进 threat，等级归一进 severity_raw。
		event: "ids.alert", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "threat", op: "has"},
			{key: "src_ip", op: "has"},
		},
		summary: "威胁检测 {threat}，{proto}，{from} → {to}，等级 {severity_raw}",
	},
	{
		// Palo Alto 的 threat 日志：类型列已经写明 threat，即使威胁名解析不到也该算威胁告警。
		// 必须排在「策略拒绝」之前 —— threat 日志的 action 常是 drop/deny，
		// 否则会被当成普通策略拒绝，威胁事件就漏统计了。
		event: "ids.alert", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "log_type", op: "eq", val: "threat"},
			{key: "src_ip", op: "has"},
		},
		summary: "威胁检测 {threat}，{from} → {to}",
	},
	{
		// 策略拒绝：Cisco ASA 106023 / Cisco IOS IPACCESSLOG / 华为 POLICYDENY /
		// 深信服「系统动作:拒绝」/ 天融信 ACTION=DENY / Juniper SESSION_DENY /
		// Palo Alto action=deny / FortiGate action=deny，最终都落在同一组字段上。
		event: "fw.policy", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "deny"},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "策略拒绝，{proto}，{from} → {to}，命中策略 {policy}",
	},
	{
		// 策略放行：action=permit/allow/accept。会话建立有自己的事件，这里只接「策略命中」，
		// 避免把每一条建连日志都算成策略放行（流量统计口径会翻倍）。
		event: "fw.policy", category: "security", severity: "info",
		when: []fieldCond{
			{key: "action", op: "eq", val: "permit"},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "策略放行，{proto}，{from} → {to}，命中策略 {policy}",
	},
	{
		// 接口 down：交换机 / 防火墙最常查的一类。Cisco LINK_UPDOWN、H3C IFNET、
		// Hillstone「interface ethernet0/0 turn to physical down」都写同一个字段。
		event: "net.link_down", category: "network", severity: "warning",
		when: []fieldCond{
			{key: "link_state", op: "eq", val: "down"},
			{key: "iface", op: "has"},
		},
		summary: "接口 {iface} 状态变为 down",
	},
	{
		event: "net.link_up", category: "network", severity: "info",
		when: []fieldCond{
			{key: "link_state", op: "eq", val: "up"},
			{key: "iface", op: "has"},
		},
		summary: "接口 {iface} 状态恢复 up",
	},
	{
		// 设备登录：Cisco SEC_LOGIN、锐捷 LOGIN_SUCCESS、H3C SHELL/SSH_LOGIN、
		// Hillstone LOGIN、华为 SHELL。和 Linux sshd 的 ssh.login_success 分开，
		// 因为设备登录的来源字段常常只有 IP、没有 auth_method。
		event: "net.login_success", category: "security", severity: "info",
		when: []fieldCond{
			{key: "action", op: "eq", val: "login_success"},
		},
		summary: "设备登录成功，用户 {user}，{from}",
	},
	{
		event: "net.login_failed", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "login_failed"},
		},
		summary: "设备登录失败，用户 {user}，{from}",
	},
	{
		event: "net.logout", category: "security", severity: "info",
		when: []fieldCond{
			{key: "action", op: "eq", val: "logout"},
		},
		summary: "设备登出，用户 {user}，{from}",
	},
	{
		// VPN 会话：Cisco ASA AnyConnect 建立/断开。
		event: "vpn.session", category: "security", severity: "info",
		when: []fieldCond{
			{key: "action", op: "eq", val: "vpn_start"},
			{key: "user", op: "has"},
		},
		summary: "VPN 会话建立，用户 {user}，{from}",
	},
	{
		// 配置变更：Cisco CONFIG_I、锐捷 EXEC_CMD、H3C SYSLOG。审计的第一现场。
		event: "net.config", category: "network", severity: "notice",
		when: []fieldCond{
			{key: "action", op: "eq", val: "config"},
		},
		summary: "设备配置变更，{detail}",
	},
	{
		// 设备自身被攻击：锐捷 EF_RNFP-ATTACK、H3C ATTACK 模块。
		event: "net.attack", category: "security", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "attack"},
		},
		summary: "设备检测到攻击，来源 {src_ip}，{packets} 个报文",
	},
	{
		// 环路：锐捷 RLDP、STP 阻塞类日志。
		event: "net.loop", category: "network", severity: "warning",
		when: []fieldCond{
			{key: "action", op: "eq", val: "loop"},
		},
		summary: "检测到环路，接口 {iface}",
	},
	{
		// 路由邻居：OSPF ADJCHG、BGP 邻居状态。
		event: "net.routing", category: "network", severity: "notice",
		when: []fieldCond{
			{key: "action", op: "eq", val: "adjchange"},
		},
		summary: "路由邻居状态变化，{nbr_ip}：{from_state} → {to_state}",
	},
	{
		// 兜底：报文头是 SESSION / NAT 族、又有源目地址，即使 Event 字段没给
		// （不同版本 Comware 有的模块不带 Event）也按会话记录归类，别退回“未知”。
		event: "fw.session", category: "security", severity: "notice",
		when: []fieldCond{
			{key: "log_type", op: "re", val: `^(SESSION|NAT)`},
			{key: "src_ip", op: "has"},
			{key: "dst_ip", op: "has"},
		},
		summary: "会话记录，{proto}，{from} → {to}，{nat}",
	},
	{
		event: "http.error", category: "app", severity: "error",
		when: []fieldCond{
			{key: "action", op: "eq", val: "http_error"},
		},
		summary: "HTTP 服务错误，{detail}",
	},
	{
		// 兜底：认得出是网络设备（%% 报文头给出的模块与类型），但没有更具体的字段条件命中。
		// 至少写清「哪个模块的哪类日志」，不要落到「未知类型」。
		// 必须排在最后：前面的会话 / 策略 / 链接规则都更具体。
		event: "net.module", category: "network", severity: "notice",
		when: []fieldCond{
			{key: "module", op: "has"},
			{key: "log_type", op: "has"},
		},
		summary: "网络设备日志，模块 {module}，类型 {log_type}",
	},
}

// applyFieldRules 用字段条件判定事件与摘要；已由结构化来源定过事件的日志不抢。
func applyFieldRules(e *store.LogEntry) bool {
	if e == nil || e.Event != "" {
		return false
	}
	for _, r := range fieldRules {
		// 规则库里对这条内置解析器停用后就不再判定，让后面的规则接手；
		// 没登记过的（老事件）internalAllows 返回 true，行为不变。
		if !internalAllows(r.event) {
			continue
		}
		if !matchFieldConds(r.when, e.Fields) {
			continue
		}
		e.Event = r.event
		if e.Category == "" || e.Category == "unknown" || (e.Category == "app" && r.category != "app") {
			e.Category = r.category
		}
		// 只有默认 info 才提升：设备 PRI / JSON level 给的等级更贴近原文。
		if e.Severity == "" || (e.Severity == "info" && r.severity != "info") {
			e.Severity = r.severity
		}
		if r.summary != "" {
			e.Summary = renderFieldSummary(r.summary, e.Fields)
		}
		e.Fields["parser"] = "field:" + r.event
		e.Fields["parser_rule"] = "字段规则 · " + r.event
		// 条目上可调的归类/等级/标签/显示名在这一步统一落上去。
		applyInternal(e, r.event)
		return true
	}
	return false
}

func matchFieldConds(conds []fieldCond, f map[string]interface{}) bool {
	for _, c := range conds {
		v := strings.TrimSpace(fieldText(f, c.key))
		switch c.op {
		case "has":
			if v == "" {
				return false
			}
		case "eq":
			if !strings.EqualFold(v, c.val) {
				return false
			}
		case "prefix":
			if !strings.HasPrefix(strings.ToLower(v), strings.ToLower(c.val)) {
				return false
			}
		case "re":
			re, err := regexp.Compile(c.val)
			if err != nil || !re.MatchString(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func fieldText(f map[string]interface{}, key string) string {
	if f == nil {
		return ""
	}
	v, ok := f[key]
	if !ok || v == nil {
		return ""
	}
	s := toStr(v)
	if s == "<nil>" {
		return ""
	}
	return s
}

// renderFieldSummary 渲染摘要模板；取不到值的段整段丢掉（标签和占位一起）。
func renderFieldSummary(tpl string, f map[string]interface{}) string {
	from := fromIP(fieldText(f, "src_ip"), fieldText(f, "src_port"))
	to := toAddr(fieldText(f, "dst_ip"), fieldText(f, "dst_port"))
	derived := map[string]string{"from": from, "to": to, "user": fieldText(f, "user")}

	segs := strings.Split(tpl, "，")
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		empty := false
		rendered := summaryPlaceholder.ReplaceAllStringFunc(seg, func(p string) string {
			key := p[1 : len(p)-1]
			v, ok := derived[key]
			if !ok {
				v = fieldText(f, key)
			}
			if v == "" {
				empty = true
			}
			return v
		})
		if empty {
			continue
		}
		out = append(out, strings.TrimSpace(rendered))
	}
	return strings.Join(out, "，")
}

var summaryPlaceholder = regexp.MustCompile(`\{([a-z_]+)\}`)
