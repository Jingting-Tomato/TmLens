package logparse

import (
	"regexp"
	"strings"
	"testing"
)

// 网络设备规则库的回归测试。
//
// 每个用例都是一条**厂商文档里的真实报文格式**（规则库条目的 Sample 也用它），
// 断言：事件判定对不对、五元组 / 接口名有没有落到标准字段。
// 这些断言比「正则能编译」有价值得多 —— 设备日志真正的坑是字段位置和措辞差异。
func TestNetworkDeviceSamples(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		event   string
		srcIP   string
		dstIP   string
		iface   string
		action  string
		user    string
		proto   string
	}{
		{
			name:  "Cisco ASA 建连",
			line:  `%ASA-6-302013: Built outbound TCP connection 12345 for outside:203.0.113.10/52100 (203.0.113.10/52100) to inside:10.0.0.50/443 (10.0.0.50/443)`,
			event: "fw.session", srcIP: "203.0.113.10", dstIP: "10.0.0.50", proto: "TCP",
		},
		{
			name:  "Cisco ASA ACL 拒绝",
			line:  `%ASA-4-106023: Deny tcp src outside:203.0.113.10/52100 dst inside:10.0.0.50/22 by access-group "outside_access_in"`,
			event: "fw.policy", srcIP: "203.0.113.10", dstIP: "10.0.0.50", action: "deny",
		},
		{
			name:  "Cisco ASA AnyConnect",
			line:  `%ASA-6-113039: Group <vpn-group> User <alice> IP <198.51.100.20> AnyConnect parent session started.`,
			event: "vpn.session", srcIP: "198.51.100.20", user: "alice",
		},
		{
			name:  "Cisco IOS 接口 down",
			line:  `%LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to down`,
			event: "net.link_down", iface: "GigabitEthernet1/0/1",
		},
		{
			name:  "Cisco IOS 接口 up",
			line:  `%LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to up`,
			event: "net.link_up", iface: "GigabitEthernet1/0/1",
		},
		{
			name:  "Cisco IOS ACL 日志",
			line:  `%SEC-6-IPACCESSLOGP: list ACL-IN denied tcp 203.0.113.5(54321) -> 198.51.100.10(22), 1 packet`,
			event: "fw.policy", srcIP: "203.0.113.5", dstIP: "198.51.100.10", action: "deny",
		},
		{
			name:  "Cisco IOS 登录成功",
			line:  `%SEC_LOGIN-5-LOGIN_SUCCESS: Login Success [user: admin] [Source: 10.1.1.5] [localport: 22] at 09:00:00 UTC Mon Dec 8 2026`,
			event: "net.login_success", srcIP: "10.1.1.5", user: "admin",
		},
		{
			name:  "Cisco IOS 配置变更",
			line:  `%SYS-5-CONFIG_I: Configured from console by vty0 (10.1.1.5)`,
			event: "net.config",
		},
		{
			name:  "Cisco IOS OSPF 邻居",
			line:  `%OSPF-5-ADJCHG: Process 1, Nbr 10.0.0.2 on GigabitEthernet0/1 from LOADING to FULL, Loading Done`,
			event: "net.routing", iface: "GigabitEthernet0/1",
		},
		{
			name:  "锐捷登录成功",
			line:  `%LOGIN-5-LOGIN_SUCCESS: User (admin) login from vty0(172.25.0.191) OK.`,
			event: "net.login_success", srcIP: "172.25.0.191", user: "admin",
		},
		{
			name:  "锐捷环路检测",
			line:  `%RLDP-3-LINK_DETECT_ERROR: loop detection error detect on interface GigabitEthernet 0/7,set this interface errordisable!`,
			event: "net.loop", iface: "GigabitEthernet 0/7",
		},
		{
			name:  "H3C 接口 down（带定位信息）",
			line:  `<134>Dec 08 2026 10:00:00 H3C %%10IFNET/3/LINK_UPDOWN: -Slot=2; Interface GigabitEthernet2/0/1 has turned into DOWN state.`,
			event: "net.link_down", iface: "GigabitEthernet2/0/1",
		},
		{
			name:  "H3C SHELL 登录",
			line:  `<190>Dec 08 2026 10:00:00 H3C %%10SHELL/5/SHELL_LOGIN: -DevIP=1.1.1.1; VTY logged in from 192.168.1.26`,
			event: "net.login_success", srcIP: "192.168.1.26",
		},
		{
			name:  "华为策略放行",
			line:  `<190>Dec 08 2026 10:00:00 USG6000 %%01SEC/5/POLICYPERMIT(l):vsys=public, protocol=6, source-ip=192.168.1.10, source-port=52341, destination-ip=203.0.113.5, destination-port=443, time=2026-12-08 10:00:00, source-zone=trust, destination-zone=untrust, rule-name=allow-web`,
			event: "fw.policy", srcIP: "192.168.1.10", dstIP: "203.0.113.5", action: "permit", proto: "TCP",
		},
		{
			name:  "华为会话拒绝（标签式）",
			line:  `<190>Dec 08 2026 10:00:00 USG6000 %%01SESSION/5/SESSION_POLICY_DENY(l): [2026-12-08 10:00:00] POLICY NAME: default; SRC IP: 192.168.1.100; DST IP: 203.0.113.5; SRC PORT: 52341; DST PORT: 443; PROTOCOL: 6( TCP ); ACTION: DENY; DIRECTION: Inbound;`,
			event: "fw.policy", srcIP: "192.168.1.100", dstIP: "203.0.113.5", action: "deny", proto: "TCP",
		},
		{
			name:  "华为 IPS 告警",
			line:  `<190>Dec 08 2026 10:00:00 USG6000 %%01IPS/4/DETECT(l): An intrusion was detected. (SyslogId=1, SrcIp=192.168.1.10, DstIp=192.168.1.20, SrcPort=52341, DstPort=80, SignName=Apache Struts2 RCE, Severity=high, Action=deny)`,
			event: "ids.alert", srcIP: "192.168.1.10", dstIP: "192.168.1.20",
		},
		{
			name:  "FortiGate traffic 拒绝",
			line:  `date=2026-12-08 time=10:00:00 logid="0000000013" type="traffic" subtype="forward" level="notice" vd="root" srcip=10.100.91.100 srcport=52937 srcintf="port3" dstip=10.100.88.201 dstport=443 dstintf="port2" sessionid=2113273 proto=6 action="deny" policyid=29 policyname="DENY-IP-Threat" service="HTTPS"`,
			event: "fw.policy", srcIP: "10.100.91.100", dstIP: "10.100.88.201", action: "deny",
		},
		{
			name:  "FortiGate UTM 病毒",
			line:  `date=2026-12-08 time=10:00:10 logid="0211008192" type="utm" subtype="virus" level="warning" srcip=10.1.1.10 dstip=8.8.8.8 action="blocked" virus="EICAR_TEST_FILE" service="HTTP"`,
			event: "ids.alert", srcIP: "10.1.1.10", dstIP: "8.8.8.8",
		},
		{
			name:  "Palo Alto traffic 会话开始",
			line:  `1,2026/12/08 10:00:00,001801000123,traffic,start,0,2026/12/08 10:00:00,10.0.0.5,8.8.8.8,10.0.0.5,8.8.8.8,allow-web,alice,,dns-base,vsys1,trust,untrust,ethernet1/1,ethernet1/2,logprofile,0,12345,1,54321,53,54321,53,0x400000,17,allow,1200,600,600,10`,
			event: "fw.session", srcIP: "10.0.0.5", dstIP: "8.8.8.8", action: "session_created",
		},
		{
			name:  "Palo Alto threat",
			line:  `1,2026/12/08 10:01:00,001801000123,threat,vulnerability,0,2026/12/08 10:01:00,203.0.113.9,10.0.0.5,0.0.0.0,0.0.0.0,block-threat,,,web-browsing,vsys1,untrust,trust,ethernet1/1,ethernet1/2,logprofile,0,99887,1,51515,80,0,0,0x0,tcp,drop,"Apache Struts2 RCE",vulnerability,medium,client-to-server`,
			event: "ids.alert", srcIP: "203.0.113.9", dstIP: "10.0.0.5",
		},
		{
			name:  "Juniper SRX 结构化建连",
			line:  `<14>1 2026-12-08T10:00:00.366 SRX340 RT_FLOW - RT_FLOW_SESSION_CREATE [junos@2636.1.1.1.2.34 source-address="10.10.10.100" source-port="4206" destination-address="10.20.20.15" destination-port="22" service-name="junos-ssh" policy-name="allow-ssh" session-id-32="14285714"]`,
			event: "fw.session", srcIP: "10.10.10.100", dstIP: "10.20.20.15",
		},
		{
			name:  "Juniper SRX 非结构化建连",
			line:  `RT_FLOW: RT_FLOW_SESSION_CREATE: session created 10.254.152.70/138->10.254.152.255/138,17: default-permit`,
			event: "fw.session", srcIP: "10.254.152.70", dstIP: "10.254.152.255", proto: "UDP",
		},
		{
			name:  "深信服 AF DoS 日志",
			line:  `Aug 27 23:35:57 sfos-x86_64 fwlog: 所属系统:public, 日志类型:DOS攻击日志, 策略名称:, 源IP:114.114.114.114, 目的IP:10.10.7.2, 攻击方向:本机, 攻击类型:访问本机非开放端口, 严重等级:中, 系统动作:拒绝`,
			event: "ids.alert", srcIP: "114.114.114.114", dstIP: "10.10.7.2",
		},
		{
			name:  "天融信访问控制日志",
			line:  `2026-12-08 10:00:00 TopsecFirewall: PRIORITY=3; PROTOCOL=TCP; SRC_IP=203.0.113.10; DST_IP=192.168.1.100; SRC_PORT=54321; DST_PORT=3389; ACTION=DENY; POLICY_ID=1024; THREAT_TYPE="Port Scan"`,
			event: "ids.alert", srcIP: "203.0.113.10", dstIP: "192.168.1.100",
		},
		{
			name:  "山石 StoneOS 登录",
			line:  `2026-12-08 10:00:00, WARNING@LOGIN: Admin user "admin" logged in through console from localhost.`,
			event: "net.login_success", user: "admin",
		},
		{
			name:  "山石 StoneOS 接口 down",
			line:  `2026-12-08 10:27:56, CRIT@NET: interface ethernet0/0 turn to physical down`,
			event: "net.link_down", iface: "ethernet0/0",
		},
		{
			name:  "SonicWall 连接关闭",
			line:  `id=firewall sn=0006B1000000 time="2026-12-08 10:00:00" fw=1.1.1.1 pri=6 c=1024 m=537 msg="Connection Closed" n=12345 src=10.0.0.5:5432:X1 dst=8.8.8.8:443:X0 proto=tcp`,
			event: "fw.session", srcIP: "10.0.0.5", dstIP: "8.8.8.8", action: "session_deleted",
		},
		{
			name:  "MikroTik 防火墙日志",
			line:  `firewall,info forward: in:ether1 out:ether2, proto TCP (SYN), 10.0.0.5:1234->8.8.8.8:443, len 60`,
			srcIP: "10.0.0.5", dstIP: "8.8.8.8",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := ParseLine(c.line, "dev-01", "syslog")
			if e == nil {
				t.Fatal("ParseLine 返回 nil")
			}
			if c.event != "" && e.Event != c.event {
				t.Errorf("event=%q，应为 %q（summary=%q fields=%v）", e.Event, c.event, e.Summary, e.Fields)
			}
			if got := fieldText(e.Fields, "src_ip"); c.srcIP != "" && got != c.srcIP {
				t.Errorf("src_ip=%q，应为 %q", got, c.srcIP)
			}
			if got := fieldText(e.Fields, "dst_ip"); c.dstIP != "" && got != c.dstIP {
				t.Errorf("dst_ip=%q，应为 %q", got, c.dstIP)
			}
			if got := fieldText(e.Fields, "iface"); c.iface != "" && got != c.iface {
				t.Errorf("iface=%q，应为 %q", got, c.iface)
			}
			if got := fieldText(e.Fields, "action"); c.action != "" && got != c.action {
				t.Errorf("action=%q，应为 %q", got, c.action)
			}
			if got := fieldText(e.Fields, "user"); c.user != "" && got != c.user {
				t.Errorf("user=%q，应为 %q", got, c.user)
			}
			if got := fieldText(e.Fields, "proto"); c.proto != "" && got != c.proto {
				t.Errorf("proto=%q，应为 %q", got, c.proto)
			}
		})
	}
}

// 规则库里的每条 Pattern 都必须能编译：种子写进库后是给现场改的，
// 一条坏正则会让「克隆 / 编辑」按钮点下去就报错。
func TestBuiltinRulePatternsCompile(t *testing.T) {
	for _, r := range BuiltinRules() {
		if r.Pattern == "" {
			t.Errorf("%s 没有正则", r.Key)
			continue
		}
		if _, err := regexp.Compile(r.Pattern); err != nil {
			t.Errorf("%s 正则无法编译: %v\n%s", r.Key, err, r.Pattern)
		}
	}
}

// 每条规则自带的 Sample 至少要能被自己的正则命中；否则规则库页面上
// 「示例日志」和「匹配正则」互相打脸，现场照着改也改不对。
func TestBuiltinRuleSamplesMatchOwnPattern(t *testing.T) {
	for _, r := range BuiltinRules() {
		if r.Sample == "" {
			continue
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			t.Errorf("%s 正则无法编译: %v", r.Key, err)
			continue
		}
		if !re.MatchString(r.Sample) {
			t.Errorf("%s 的样例与自己的正则不匹配\n样例: %s\n正则: %s", r.Key, r.Sample, r.Pattern)
		}
	}
}

// 内置解析器登记条目的 pattern 也要能编译（规则库「克隆」用）。
func TestInternalRulePatternsCompile(t *testing.T) {
	for _, r := range internalRuleList {
		if r.Pattern == "" {
			continue
		}
		if _, err := regexp.Compile(r.Pattern); err != nil {
			t.Errorf("%s 正则无法编译: %v\n%s", r.Key, err, r.Pattern)
		}
	}
}

// 规则库里每条内置条目都要有微信/样例之外的必备信息，避免出现「空白规则」。
func TestBuiltinRuleMetadata(t *testing.T) {
	for _, r := range BuiltinRules() {
		if r.Key == "" || r.Name == "" || r.Vendor == "" {
			t.Errorf("规则缺必填信息: %+v", r)
		}
		if r.Priority <= 0 {
			t.Errorf("%s 优先级未设置", r.Key)
		}
	}
}

// 设备把 syslog tag 写成 "%ASA-4-106023" 时（Cisco / 锐捷都这样），
// RFC3164 的 tag 切分会把它当应用名吃掉，正文只剩 "Deny tcp …"，
// 厂商识别器与规则库全部失效。这里锁定「报文头必须还原回正文」。
func TestCiscoMnemonicTagSurvivesSyslogHeader(t *testing.T) {
	cases := []struct {
		line string
		evt  string
		app  string
		src  string
	}{
		{
			"Dec 08 20:30:00 fw-test-01 %ASA-4-106023: Deny tcp src outside:203.0.113.10/52100 dst inside:10.0.0.50/22 by access-group \"outside_access_in\"",
			"fw.policy", "", "203.0.113.10",
		},
		{
			"Dec 08 20:30:01 sw-01 %LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to down",
			"net.link_down", "", "",
		},
		{
			"Dec 08 20:30:02 sw-01 %SEC_LOGIN-5-LOGIN_SUCCESS: Login Success [user: admin] [Source: 10.0.0.201] [localport: 22]",
			"net.login_success", "", "",
		},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "fw-test-01", "syslog")
		if e == nil {
			t.Fatalf("ParseLine 返回 nil: %s", c.line)
		}
		if e.Event != c.evt {
			t.Errorf("event=%q，应为 %q（message=%q）", e.Event, c.evt, e.Message)
		}
		if strings.HasPrefix(e.App, "%") {
			t.Errorf("app=%q，厂商报文头被当成应用名了", e.App)
		}
		if !strings.HasPrefix(strings.TrimSpace(e.Message), "%") {
			t.Errorf("message=%q，报文头没有还原回正文", e.Message)
		}
		if c.src != "" && toStr(e.Fields["src_ip"]) != c.src {
			t.Errorf("src_ip=%q，应为 %q", toStr(e.Fields["src_ip"]), c.src)
		}
	}
}
