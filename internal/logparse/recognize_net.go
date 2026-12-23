package logparse

// 网络设备 / 安全设备的字段识别层。
//
// 交换机和防火墙的 syslog 有一个共同点：同一条日志里一定有「谁访问谁」，
// 但各家的写法完全不同 ——
//
//	Cisco IOS   %SEC-6-IPACCESSLOGP: list ACL denied tcp 1.1.1.1(1234) -> 2.2.2.2(80), 1 packet
//	Cisco ASA   %ASA-6-302013: Built outbound TCP connection 1 for outside:1.1.1.1/1234 (…) to inside:…
//	华为 USG    %%01SEC/5/POLICYPERMIT(l):vsys=public, source-ip=1.1.1.1, destination-ip=2.2.2.2, …
//	H3C         %%10SHELL/5/SHELL_LOGIN: -DevIP=1.1.1.1; admin logged in from 2.2.2.2
//	锐捷        %LOGIN-5-LOGIN_SUCCESS: User (admin) login from vty0(2.2.2.2) OK.
//	深信服      fwlog: 日志类型:WAF应用防护日志, 源IP:1.1.1.1, 目的IP:2.2.2.2, 系统动作:拒绝
//
// 这里只做一件事：把这些写法收敛成 src_ip / dst_ip / src_port / dst_port / proto /
// action / iface / policy / threat 这些标准字段。**事件由 field_rules.go 按字段判定**，
// 所以新增一家设备通常只要在这里补一条正则，判定规则与摘要模板都能复用。
//
// 参考的厂商文档（规则库条目的 note 里也写了出处）：
//   - Cisco ASA 系列 syslog messages 302003-342008（302013/302014 建连与断连、106023 ACL 拒绝）
//   - Cisco IOS/IOS-XE system message 指南（%FACILITY-SEVERITY-MNEMONIC 结构与 LINK/ACL/LOGIN 事件）
//   - 华为 USG 产品文档《日志参考》POLICY/IPS 模块（POLICYPERMIT / POLICYDENY / DETECT）
//   - 华为企业技术支持 EDOC1100250970：Logbuffer 策略命中日志格式
//   - H3C Comware 信息中心配置指导（%%vvModule/Level/Mnemonic: location; content）
//   - 锐捷 RGOS 常见日志（%LINK/%LOGIN/%CLI/%RLDP/%EF_RNFP）
//   - Hillstone StoneOS log_intro（date, SEVERITY@MODULE: description）
//   - Juniper SRX RT_FLOW 结构化与非结构化两种写法
//   - Palo Alto PAN-OS Syslog Integration Tech Note（CSV 字段顺序）
//   - FortiOS Log Message Reference、深信服 AF syslog 字段说明、天融信 syslog 字段

import (
	"regexp"
	"strings"
)

func init() {
	recognizers = append(recognizers, netRecognizers...)
}

var netRecognizers = []recognizer{
	// ---------- Cisco ASA / FTD ----------
	{
		// %ASA-6-302013: Built outbound TCP connection 12345 for outside:1.2.3.4/52100 (1.2.3.4/52100) to inside:10.0.0.50/443
		key: "asa.built",
		re: regexp.MustCompile(`^%ASA-(?P<device_level>\d)-(?P<asa_code>30201[357]|302020): Built (?P<direction>\w+) (?P<proto>[A-Z]+) connection (?P<session_id>\d+) for (?P<src_intf>[^:\s]+):(?P<src_ip>[0-9a-fA-F.:]+)/(?P<src_port>\d+) \([^)]*\) to (?P<dst_intf>[^:\s]+):(?P<dst_ip>[0-9a-fA-F.:]+)/(?P<dst_port>\d+)`),
		fixed: map[string]string{"action": "session_created"},
	},
	{
		// %ASA-6-302014: Teardown TCP connection 12345 for outside:1.2.3.4/52100 to inside:10.0.0.50/443 duration 0:00:05 bytes 4521
		key: "asa.teardown",
		re: regexp.MustCompile(`^%ASA-(?P<device_level>\d)-(?P<asa_code>30201[468]|302021): Teardown (?P<proto>[A-Z]+) connection (?P<session_id>\d+) for (?P<src_intf>[^:\s]+):(?P<src_ip>[0-9a-fA-F.:]+)/(?P<src_port>\d+)(?: \([^)]*\))? to (?P<dst_intf>[^:\s]+):(?P<dst_ip>[0-9a-fA-F.:]+)/(?P<dst_port>\d+)(?: \([^)]*\))? duration (?P<dur>[0-9:]+) bytes (?P<bytes>\d+)`),
		fixed: map[string]string{"action": "session_deleted"},
	},
	{
		// %ASA-4-106023: Deny tcp src outside:1.2.3.4/5555 dst inside:10.0.0.5/22 by access-group "outside_access_in" [0x0, 0x0]
		key: "asa.deny",
		re: regexp.MustCompile(`^%ASA-(?P<device_level>\d)-106023: Deny (?P<proto>\w+) src (?P<src_intf>[^:\s]+):(?P<src_ip>[0-9a-fA-F.:]+)/(?P<src_port>\d+) dst (?P<dst_intf>[^:\s]+):(?P<dst_ip>[0-9a-fA-F.:]+)/(?P<dst_port>\d+)(?: by access-group "(?P<acl>[^"]*)")?`),
		fixed: map[string]string{"action": "deny"},
	},
	{
		// %ASA-5-106100: access-list outside_access_in denied tcp outside/1.2.3.4(5555) -> inside/10.0.0.5(22) hit-cnt 1 first hit
		key: "asa.acl",
		re: regexp.MustCompile(`^%ASA-(?P<device_level>\d)-106100: access-list (?P<acl>\S+) (?P<asa_result>denied|permitted) (?P<proto>\w+) (?P<src_intf>[^/\s]+)/(?P<src_ip>[0-9a-fA-F.:]+)\((?P<src_port>\d+)\) -> (?P<dst_intf>[^/\s]+)/(?P<dst_ip>[0-9a-fA-F.:]+)\((?P<dst_port>\d+)\)`),
		post: func(f map[string]interface{}, m []string) {
			setField(f, "action", map[string]string{"denied": "deny", "permitted": "permit"}[strings.ToLower(fieldText(f, "asa_result"))])
		},
	},
	{
		// %ASA-2-106001: Inbound TCP connection denied from 1.2.3.4/5555 to 10.0.0.5/22 flags SYN on interface outside
		key: "asa.deny_basic",
		re: regexp.MustCompile(`^%ASA-(?P<device_level>\d)-106001: (?:Inbound|Outbound) (?P<proto>\w+) connection denied from (?P<src_ip>[0-9.]+)/(?P<src_port>\d+) to (?P<dst_ip>[0-9.]+)/(?P<dst_port>\d+)`),
		fixed: map[string]string{"action": "deny"},
	},
	{
		// %ASA-6-113039: Group <vpn-group> User <alice> IP <1.2.3.4> AnyConnect parent session started.
		key: "asa.vpn_session",
		re: regexp.MustCompile(`^%ASA-(?P<device_level>\d)-113039: Group <(?P<group>[^>]*)> User <(?P<user>[^>]*)> IP <(?P<src_ip>[^>]*)>`),
		fixed: map[string]string{"action": "vpn_start"},
	},

	// ---------- Cisco IOS / IOS-XE / NX-OS ----------
	{
		// %LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to down
		// 锐捷的 %LINK-3-UPDOWN: Interface GigabitEthernet 0/0, changed state to up. 也落这里
		key: "ios.link",
		re: regexp.MustCompile(`^%(?P<facility>[A-Z0-9_]+)-(?P<device_level>\d)-UPDOWN: Interface (?P<iface>[^,]+), changed state to (?P<link_state>up|down|administratively down)`),
	},
	{
		// %LINEPROTO-5-UPDOWN: Line protocol on Interface GigabitEthernet1/0/1, changed state to up
		key: "ios.lineproto",
		re: regexp.MustCompile(`^%LINEPROTO-(?P<device_level>\d)-UPDOWN: Line protocol on Interface (?P<iface>[^,]+), changed state to (?P<link_state>up|down)`),
	},
	{
		// %SEC-6-IPACCESSLOGP: list ACL-IN denied tcp 203.0.113.5(54321) -> 198.51.100.10(22), 1 packet
		key: "ios.acl",
		re: regexp.MustCompile(`^%SEC-(?P<device_level>\d)-(?:IPACCESSLOG[DP]|IPACCESSLOGS): list (?P<acl>\S+) (?P<acl_result>denied|permitted) (?P<proto>\w+) (?P<src_ip>[0-9a-fA-F.:]+)\((?P<src_port>\d+)\)(?: \(.*?\))? -> (?P<dst_ip>[0-9a-fA-F.:]+)\((?P<dst_port>\d+)\)`),
		post: func(f map[string]interface{}, m []string) {
			setField(f, "action", map[string]string{"denied": "deny", "permitted": "permit"}[strings.ToLower(fieldText(f, "acl_result"))])
		},
	},
	{
		// %SEC_LOGIN-5-LOGIN_SUCCESS: Login Success [user: admin] [Source: 10.1.1.5] [localport: 22] at 09:00:00 UTC Mon Dec 8 2026
		key: "ios.login",
		re: regexp.MustCompile(`^%SEC_LOGIN-(?P<device_level>\d)-(?P<login_result>LOGIN_SUCCESS|LOGIN_FAILED|LOGIN_DENIED): Login (?:Success|failed|denied) \[user: (?P<user>[^\]]*)\] \[Source: (?P<src_ip>[^\]]*)\](?: \[localport: (?P<dst_port>\d+)\])?`),
		post: func(f map[string]interface{}, m []string) {
			switch strings.ToUpper(fieldText(f, "login_result")) {
			case "LOGIN_SUCCESS":
				setField(f, "action", "login_success")
			default:
				setField(f, "action", "login_failed")
			}
		},
	},
	{
		// %SYS-5-CONFIG_I: Configured from console by vty0 (10.1.1.5)
		key: "ios.config",
		re: regexp.MustCompile(`^%SYS-(?P<device_level>\d)-CONFIG_I: Configured from (?P<config_source>[^\n]+?)(?: by (?P<user>\S+?)(?: \((?P<src_ip>[0-9.]+)\))?)?\s*$`),
		fixed: map[string]string{"action": "config"},
	},
	{
		// %OSPF-5-ADJCHG: Process 1, Nbr 10.0.0.2 on GigabitEthernet0/1 from LOADING to FULL, Loading Done
		key: "ios.ospf",
		re: regexp.MustCompile(`^%OSPF-(?P<device_level>\d)-ADJCHG: Process (?P<process>\d+), Nbr (?P<nbr_ip>[0-9.]+) on (?P<iface>\S+) from (?P<from_state>\S+) to (?P<to_state>\S+)`),
		fixed: map[string]string{"action": "adjchange"},
	},

	// ---------- 锐捷 RGOS ----------
	{
		// %LOGIN-5-LOGIN_SUCCESS: User (admin) login from vty0(172.25.0.191) OK.
		// 也兼容 %LOGIN-5-LOGIN_SUCCESS: User login from vty0(192.168.51.64) OK.（不开 userinfo 时没有用户名）
		key: "ruijie.login",
		re: regexp.MustCompile(`^%LOGIN-(?P<device_level>\d)-(?P<login_result>LOGIN_SUCCESS|LOGIN_FAILED|LOGOUT): User(?: \((?P<user>[^)]*)\))? (?:login|logout) from (?P<vty>[A-Za-z0-9]+)\((?P<src_ip>[0-9.]+)\)`),
		post: func(f map[string]interface{}, m []string) {
			switch strings.ToUpper(fieldText(f, "login_result")) {
			case "LOGIN_SUCCESS":
				setField(f, "action", "login_success")
			case "LOGOUT":
				setField(f, "action", "logout")
			default:
				setField(f, "action", "login_failed")
			}
		},
	},
	{
		// %CLI-5-EXEC_CMD: Configured from console command: router ospf 1
		key: "ruijie.exec",
		re: regexp.MustCompile(`^%CLI-(?P<device_level>\d)-EXEC_CMD: (?:Configured from .*?)?command: (?P<command>.+?)\s*$`),
		fixed: map[string]string{"action": "config"},
	},
	{
		// %RLDP-3-LINK_DETECT_ERROR: loop detection error detect on interface GigabitEthernet 0/7,set this interface errordisable!
		key: "ruijie.rldp",
		re: regexp.MustCompile(`^%RLDP-(?P<device_level>\d)-LINK_DETECT_ERROR: loop detection error detect on interface (?P<iface>[^,]+)`),
		fixed: map[string]string{"action": "loop"},
	},
	{
		// %EF_RNFP-5-ATTACK: System attack record at ..., TOP1 ip.192.168.1.1: 3664 pkts, ...
		key: "ruijie.attack",
		re: regexp.MustCompile(`^%EF_RNFP-(?P<device_level>\d)-ATTACK: .*?TOP1 ip\.(?P<src_ip>[0-9.]+): (?P<packets>\d+) pkts`),
		fixed: map[string]string{"action": "attack"},
	},

	// ---------- Juniper SRX ----------
	{
		// RT_FLOW_SESSION_CREATE: session created 10.254.152.70/138->10.254.152.255/138,17: default-permit
		// （非结构化写法；SRX 老版本默认就是这种）
		key: "junos.flow_text",
		re: regexp.MustCompile(`RT_FLOW_SESSION_(?P<junos_action>CREATE|CLOSE|DENY): .*?(?P<src_ip>\d{1,3}(?:\.\d{1,3}){3})/(?P<src_port>\d+)->(?P<dst_ip>\d{1,3}(?:\.\d{1,3}){3})/(?P<dst_port>\d+)(?:,(?P<proto_num>\d+))?: (?P<policy>\S+)`),
		post: func(f map[string]interface{}, m []string) {
			setField(f, "action", junosAction(fieldText(f, "junos_action")))
			if v := fieldText(f, "proto_num"); v != "" {
				setField(f, "proto", protoName(v))
			}
		},
	},
	{
		// 结构化写法：RT_FLOW_SESSION_CREATE [junos@2636.1.1.1.2.34 source-address="…" …]
		// 地址由后面的键值提取填；这里只定动作。
		key: "junos.flow_sd",
		re:  regexp.MustCompile(`RT_FLOW_SESSION_(?P<junos_action>CREATE|CLOSE|DENY)`),
		post: func(f map[string]interface{}, m []string) {
			setField(f, "action", junosAction(fieldText(f, "junos_action")))
		},
	},

	// ---------- 通用 Cisco 风格 %FACILITY-SEVERITY-MNEMONIC ----------
	{
		// 放在最后：只认结构，不认事件；具体的链接 / ACL / 登录已在上面认领。
		key: "ios.generic",
		re: regexp.MustCompile(`^%(?P<facility>[A-Z0-9_]+)-(?P<device_level>\d)-(?P<mnemonic>[A-Z0-9_]+):\s*(?P<detail>.+)$`),
	},

	// ---------- H3C Comware ----------
	{
		// %%10IFNET/3/LINK_UPDOWN: -Slot=2; Interface GigabitEthernet2/0/1 has turned into DOWN state.
		// 也兼容 %%10 IFNET/3/LINK_UPDOWN(l): Ethernet0/6 link status is DOWN.
		key: "h3c.link",
		re: regexp.MustCompile(`Interface (?P<iface>\S+) (?:has turned into|link status is) (?P<link_state>UP|DOWN|up|down)`),
	},
	{
		// %%10SHELL/5/SHELL_LOGIN: -DevIP=1.1.1.1; VTY logged in from 192.168.1.26
		// SSH/6/SSH_LOGIN: User admin logged in from 10.1.1.100.
		key: "h3c.login",
		re: regexp.MustCompile(`(?:User (?P<user>\S+) )?(?:VTY |admin |operator )?logged in from (?P<src_ip>[0-9a-fA-F.:]+)`),
		post: func(f map[string]interface{}, m []string) {
			setField(f, "action", "login_success")
		},
	},

	// ---------- 华为 USG / VRP ----------
	{
		// %%01SEC/5/POLICYPERMIT(l):vsys=public, protocol=6, source-ip=…, rule-name=allow-web
		// %%01SEC/4/POLICYDENY(l):vsys=public, ...
		key: "huawei.policy",
		re: regexp.MustCompile(`%%\d*(?:SEC|POLICY)/(?P<device_level>\d)/(?P<hw_event>POLICY(?:PERMIT|DENY))\(l\):`),
		post: func(f map[string]interface{}, m []string) {
			if strings.HasSuffix(strings.ToUpper(fieldText(f, "hw_event")), "DENY") {
				setField(f, "action", "deny")
			} else {
				setField(f, "action", "permit")
			}
		},
	},
	{
		// %%01SESSION/5/SESSION_POLICY_DENY(l): [2024-10-09 14:23:45] POLICY NAME: default; SRC IP: …
		key: "huawei.session",
		re: regexp.MustCompile(`%%\d*SESSION/(?P<device_level>\d)/(?P<hw_event>SESSION_[A-Z_]+)\(l\):`),
		post: func(f map[string]interface{}, m []string) {
			switch {
			case strings.Contains(strings.ToUpper(fieldText(f, "hw_event")), "DENY"):
				setField(f, "action", "deny")
			case strings.Contains(strings.ToUpper(fieldText(f, "hw_event")), "CREATE"):
				setField(f, "action", "session_created")
			}
		},
	},
	{
		// %%01IPS/4/DETECT(l): An intrusion was detected. (SyslogId=…, SignName=…, Action=…)
		key: "huawei.ips",
		re: regexp.MustCompile(`%%\d*(?:IPS|AV|URL|WAF)/(?P<device_level>\d)/(?P<hw_event>[A-Z_]+)\(l\):`),
		post: func(f map[string]interface{}, m []string) {
			setField(f, "action", "alert")
		},
	},

	// ---------- Hillstone StoneOS ----------
	{
		// 2020-02-05 01:51:21, WARNING@LOGIN: Admin user "admin" logged in through console from localhost.
		// 2012-06-01 10:27:56, CRIT@NET: interface ethernet0/0 turn to physical up
		key: "hillstone.event",
		re: regexp.MustCompile(`^(?P<hs_time>\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}), (?P<severity_raw>[A-Z]+)@(?P<module>[A-Z]+): (?P<detail>.+)$`),
		post: func(f map[string]interface{}, m []string) { hillstoneDetail(f, fieldText(f, "detail")) },
	},

	// ---------- MikroTik RouterOS ----------
	{
		// firewall,info forward: in:ether1 out:ether2, proto TCP (SYN), 10.0.0.5:1234->8.8.8.8:443, len 60
		key: "mikrotik.firewall",
		re: regexp.MustCompile(`(?P<src_ip>\d{1,3}(?:\.\d{1,3}){3}):(?P<src_port>\d+)->(?P<dst_ip>\d{1,3}(?:\.\d{1,3}){3}):(?P<dst_port>\d+)`),
	},
}

// hillstoneDetail 把 StoneOS 的正文再拆一层：登录、接口状态、策略命中都在 detail 里。
func hillstoneDetail(f map[string]interface{}, detail string) {
	low := strings.ToLower(detail)
	switch {
	case strings.Contains(low, "logged in") || strings.Contains(low, "login succeeded"):
		setField(f, "action", "login_success")
	case strings.Contains(low, "login failed") || strings.Contains(low, "authentication failed"):
		setField(f, "action", "login_failed")
	case strings.Contains(low, "logged out") || strings.Contains(low, "logout"):
		setField(f, "action", "logout")
	}
	if m := reHSUser.FindStringSubmatch(detail); m != nil {
		setField(f, "user", m[1])
	}
	if m := reHSIface.FindStringSubmatch(detail); m != nil {
		setField(f, "iface", m[1])
		state := strings.ToLower(m[2])
		if state == "up" {
			setField(f, "link_state", "up")
		} else {
			setField(f, "link_state", "down")
		}
	}
}

var (
	reHSUser  = regexp.MustCompile(`(?i)(?:user|admin) "?([^"\s]+)"? (?:logged in|logged out|login)`)
	reHSIface = regexp.MustCompile(`(?i)interface (\S+) turn to (?:physical )?(up|down)`)
)

// junosAction 把 RT_FLOW 的三种动作归一：CREATE/CLOSE/DENY。
func junosAction(v string) string {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "CREATE":
		return "session_created"
	case "CLOSE":
		return "session_deleted"
	case "DENY":
		return "deny"
	}
	return ""
}
