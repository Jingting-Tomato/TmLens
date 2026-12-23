package logparse

import (
	"strings"
	"testing"

	"github.com/loglens/loglens/internal/store"
)

// 字段驱动的解析链路：识别字段 → 按字段判事件 → 按模板出摘要。
// 断言重点不是「正则能匹配」，而是「换一种写法，事件与摘要仍然一致」。
func TestFieldDrivenSSH(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		event   string
		summary string
		fields  map[string]string
	}{
		{
			name:    "密码登录成功",
			line:    "Accepted password for jingting from 10.0.0.201 port 49278 ssh2",
			event:   "ssh.login_success",
			summary: "SSH 登录成功，用户 jingting，源地址 10.0.0.201，源端口 49278",
			fields:  map[string]string{"user": "jingting", "src_ip": "10.0.0.201", "src_port": "49278", "auth_method": "password", "action": "accepted"},
		},
		{
			name:    "公钥登录成功（措辞不同、无端口也应认出）",
			line:    "Accepted publickey for root from 10.0.0.9 port 22 ssh2",
			event:   "ssh.login_success",
			summary: "SSH 登录成功，用户 root，源地址 10.0.0.9，源端口 22",
			fields:  map[string]string{"auth_method": "publickey", "action": "accepted"},
		},
		{
			name:    "无效用户登录失败",
			line:    "Failed password for invalid user admin from 10.0.0.9 port 33445 ssh2",
			event:   "ssh.login_failed",
			summary: "SSH 登录失败，用户 admin，源地址 10.0.0.9，源端口 33445",
			fields:  map[string]string{"user": "admin", "action": "failed"},
		},
		{
			name:    "只报无效用户",
			line:    "Invalid user test from 10.0.0.9",
			event:   "ssh.invalid_user",
			summary: "SSH 尝试使用无效用户，用户 test，源地址 10.0.0.9",
			fields:  map[string]string{"action": "invalid_user"},
		},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "srv-01", "/var/log/auth.log")
		if e.Event != c.event {
			t.Errorf("%s: event=%q，应为 %q", c.name, e.Event, c.event)
		}
		if e.Summary != c.summary {
			t.Errorf("%s: summary=%q，应为 %q", c.name, e.Summary, c.summary)
		}
		if got, _ := e.Fields["parser"].(string); !strings.HasPrefix(got, "field:") {
			t.Errorf("%s: 应走字段规则，parser=%q", c.name, got)
		}
		for k, want := range c.fields {
			if got := fieldText(e.Fields, k); got != want {
				t.Errorf("%s: 字段 %s=%q，应为 %q", c.name, k, got, want)
			}
		}
	}
}

// 无效用户标记：匹配「invalid user」时应留档，便于按账号维度查撞库。
func TestFieldInvalidUserFlag(t *testing.T) {
	e := ParseLine("Failed password for invalid user admin from 10.0.0.9 port 33445 ssh2", "srv-01", "/var/log/auth.log")
	if e.Fields["invalid_user"] != true {
		t.Errorf("应标记 invalid_user，fields=%v", e.Fields)
	}
}

// 不同 web 服务器的访问日志写法不同，但字段一致 ⇒ 事件与摘要应一致。
func TestFieldDrivenHTTP(t *testing.T) {
	nginx := ParseLine(`10.0.0.9 - - [08/Dec/2026:14:40:11 +0800] "GET /index.html HTTP/1.1" 200 1532`, "web-01", "/var/log/nginx/access.log")
	asgi := ParseLine(`INFO:     10.10.10.100:60715 - "GET /api/scans/2/progress HTTP/1.1" 200 OK`, "app-01", "/var/log/app.log")

	for name, e := range map[string]*store.LogEntry{"nginx": nginx, "uvicorn": asgi} {
		if e.Event != "http.access" {
			t.Errorf("%s: event=%q", name, e.Event)
		}
		if !strings.Contains(e.Summary, "HTTP 访问") || !strings.Contains(e.Summary, "状态码 200") {
			t.Errorf("%s: summary=%q", name, e.Summary)
		}
		if fieldText(e.Fields, "src_ip") == "" || fieldText(e.Fields, "method") == "" || fieldText(e.Fields, "path") == "" {
			t.Errorf("%s: 字段缺失 fields=%v", name, e.Fields)
		}
	}
	if got := fieldText(asgi.Fields, "src_port"); got != "60715" {
		t.Errorf("uvicorn 的端口应从 ip:port 里拆出来，实际 %q", got)
	}
	if !strings.Contains(nginx.Summary, "源地址 10.0.0.9") {
		t.Errorf("nginx 摘要应带来源地址，实际 %q", nginx.Summary)
	}
}

// iptables / ufw 这类 k=v 报文：字段能被识别成标准名，下游按字段筛。
func TestFieldKeyValues(t *testing.T) {
	e := ParseLine("kernel: [12345.678] IN=eth0 OUT= SRC=10.0.0.5 DST=10.0.0.28 LEN=60 PROTO=TCP SPT=44321 DPT=443", "fw-01", "/var/log/kern.log")
	want := map[string]string{"src_ip": "10.0.0.5", "dst_ip": "10.0.0.28", "src_port": "44321", "dst_port": "443", "proto": "TCP"}
	for k, v := range want {
		if got := fieldText(e.Fields, k); got != v {
			t.Errorf("字段 %s=%q，应为 %q（fields=%v）", k, got, v, e.Fields)
		}
	}
}

// 摘要模板的缺字段处理：没有 IP 时不能留下孤零零的「源端口」。
func TestRenderFieldSummary(t *testing.T) {
	cases := []struct {
		tpl    string
		fields map[string]interface{}
		want   string
	}{
		{"SSH 登录成功，用户 {user}，{from}", map[string]interface{}{"user": "root", "src_ip": "1.2.3.4", "src_port": "22"}, "SSH 登录成功，用户 root，源地址 1.2.3.4，源端口 22"},
		{"SSH 登录成功，用户 {user}，{from}", map[string]interface{}{"src_ip": "1.2.3.4"}, "SSH 登录成功，源地址 1.2.3.4"},
		{"SSH 登录成功，用户 {user}，{from}", map[string]interface{}{"user": "root"}, "SSH 登录成功，用户 root"},
		{"HTTP 访问，{method}，{path}，状态码 {status}，{from}", map[string]interface{}{"method": "GET", "path": "/x", "status": "200"}, "HTTP 访问，GET，/x，状态码 200"},
	}
	for _, c := range cases {
		if got := renderFieldSummary(c.tpl, c.fields); got != c.want {
			t.Errorf("render(%q) = %q，应为 %q", c.tpl, got, c.want)
		}
	}
}

// H3C / 华为 Comware 的会话日志：字段写成「名字(编号)=值」，还有 "VsysId:1"
// 和年份在末尾的时间戳。之前这类日志只靠「正文第一个 IP」当来源，其余全丢。
func TestFieldDrivenH3CSession(t *testing.T) {
	line := "Dec 08 16:11:29 2026 H3C %%10 VsysId:1 session/6/SESSION_IPV4_FLOW: " +
		"Protocol(1001)=UDP;Application(1002)=general_udp;Category(1174)=Other_Service;" +
		"SrcIPAddr(1003)=10.208.223.103;SrcPort(1004)=53148;" +
		"NatSrcIPAddr(1005)=10.208.223.103;NatSrcPort(1006)=53148;" +
		"DstIPAddr(1007)=202.102.152.3;DstPort(1008)=53;" +
		"NatDstIPAddr(1009)=202.102.152.3;NatDstPort(1010)=53;" +
		"InitPktCount(1044)=1;InitByteCount(1046)=84;RplyPktCount(1045)=0;RplyByteCount(1047)=0;" +
		"RcvVPNInstance(1042)=;SndVPNInstance(1043)=;" +
		"BeginTime_e(1013)=12082026161130;EndTime_e(1014)=;" +
		"Event(1048)=(8)Session created; VlanID(1175)=65535; VNI(1213)=--;"

	e := ParseLine(line, "H3C", "syslog", "8.8.8.6")
	if e.Event != "fw.session" || e.Category != "security" {
		t.Errorf("event=%q category=%q", e.Event, e.Category)
	}
	if e.Hostname != "H3C" {
		t.Errorf("主机名应为报文里的 H3C，实际 %q", e.Hostname)
	}
	want := map[string]string{
		"src_ip": "10.208.223.103", "src_port": "53148",
		"dst_ip": "202.102.152.3", "dst_port": "53",
		"nat_src_ip": "10.208.223.103", "nat_src_port": "53148",
		"nat_dst_ip": "202.102.152.3", "nat_dst_port": "53",
		"proto": "UDP", "app_proto": "general_udp", "app_category": "Other_Service",
		"init_pkts": "1", "init_bytes": "84", "reply_pkts": "0", "reply_bytes": "0",
		"session_action": "session_created", "begin_time": "2026-12-08 16:11:30",
		"module": "session", "log_type": "SESSION_IPV4_FLOW", "vsys": "1", "vlan": "65535",
		// 报文里的来源要盖掉 syslog 连接地址，连接地址仍留在 device_ip
		"device_ip": "8.8.8.6",
	}
	for k, v := range want {
		if got := fieldText(e.Fields, k); got != v {
			t.Errorf("字段 %s=%q，应为 %q", k, got, v)
		}
	}
	// 设备带 NatSrc/NatDst 但没做转换：要说「一致」，不能把原地址念成 NAT 结果
	if got := fieldText(e.Fields, "nat"); got != "NAT 前后地址一致（未转换）" {
		t.Errorf("nat=%q，应为「NAT 前后地址一致（未转换）」", got)
	}
	wantSummary := "会话建立，UDP，源地址 10.208.223.103，源端口 53148 → 目的地址 202.102.152.3，目的端口 53，发起 1 个报文（84 字节），NAT 前后地址一致（未转换）"
	if e.Summary != wantSummary {
		t.Errorf("summary=%q\n应为 %q", e.Summary, wantSummary)
	}

	// NAT 真发生转换时要写出前后对照：私网 10.208.223.103:53148 出去变成 202.102.152.3:40001
	natLine := strings.Replace(line, "NatSrcIPAddr(1005)=10.208.223.103;NatSrcPort(1006)=53148;",
		"NatSrcIPAddr(1005)=202.102.152.3;NatSrcPort(1006)=40001;", 1)
	nat := ParseLine(natLine, "H3C", "syslog")
	wantNAT := "NAT 前源地址 10.208.223.103，源端口 53148 → NAT 后源地址 202.102.152.3，源端口 40001"
	if got := fieldText(nat.Fields, "nat"); got != wantNAT {
		t.Errorf("nat=%q，应为 %q", got, wantNAT)
	}
	if !strings.Contains(nat.Summary, wantNAT) {
		t.Errorf("summary 应带 NAT 前后对照，实际 %q", nat.Summary)
	}

	// 会话结束 + 有结束时间
	endLine := strings.Replace(line, "Event(1048)=(8)Session created;", "Event(1048)=(9)Session deleted;", 1)
	endLine = strings.Replace(endLine, "EndTime_e(1014)=;", "EndTime_e(1014)=12082026161530;", 1)
	end := ParseLine(endLine, "H3C", "syslog")
	if want := "会话结束，UDP，源地址 10.208.223.103，源端口 53148 → 目的地址 202.102.152.3，目的端口 53，结束时间 2026-12-08 16:15:30，NAT 前后地址一致（未转换）"; end.Summary != want {
		t.Errorf("summary=%q\n应为 %q", end.Summary, want)
	}

	// 精简报文（设备只给源目地址）：报文计数段整段丢掉，不留空壳
	short := ParseLine("Dec 08 16:11:29 2026 H3C %%10 VsysId:1 session/6/SESSION_IPV4_FLOW: "+
		"Protocol(1001)=6;SrcIPAddr(1003)=10.1.1.1;SrcPort(1004)=1000;"+
		"DstIPAddr(1007)=10.2.2.2;DstPort(1008)=443;Event(1048)=(8)Session created;", "H3C", "syslog")
	if want := "会话建立，TCP，源地址 10.1.1.1，源端口 1000 → 目的地址 10.2.2.2，目的端口 443"; short.Summary != want {
		t.Errorf("summary=%q\n应为 %q", short.Summary, want)
	}

	// 有的版本 Event 字段缺失，只能靠报文头 SESSION 族 + 源目地址兜底
	noEvt := ParseLine("Dec 08 16:11:29 2026 H3C %%10 session/6/SESSION_IPV4_FLOW: "+
		"SrcIPAddr(1003)=10.1.1.1;DstIPAddr(1007)=10.2.2.2;", "H3C", "syslog")
	if noEvt.Event != "fw.session" {
		t.Errorf("缺 Event 的 SESSION 报文应兜底成 fw.session，实际 %q", noEvt.Event)
	}
	if want := "会话记录，源地址 10.1.1.1 → 目的地址 10.2.2.2"; noEvt.Summary != want {
		t.Errorf("summary=%q\n应为 %q", noEvt.Summary, want)
	}

	// 关掉年份显示的设备（标准 RFC3164 + %% 报文头）也要能认出字段
	noYear := ParseLine("Dec 08 16:11:29 H3C %%10 VsysId:1 session/6/SESSION_IPV4_FLOW: "+
		"Protocol(1001)=UDP;SrcIPAddr(1003)=10.1.1.1;SrcPort(1004)=1000;"+
		"DstIPAddr(1007)=10.2.2.2;DstPort(1008)=53;Event(1048)=(8)Session created;", "H3C", "syslog")
	if noYear.Event != "fw.session" || fieldText(noYear.Fields, "module") != "session" {
		t.Errorf("无年份写法：event=%q module=%q message=%q", noYear.Event, fieldText(noYear.Fields, "module"), noYear.Message)
	}

	// 年份在末尾的时间戳：2025 不会被「未来时间」修正干扰，可验年月日与时分秒
	ts := ParseLine("Dec 08 16:11:29 2025 H3C %%10 session/6/SESSION_IPV4_FLOW: SrcIPAddr(1003)=10.1.1.1;", "H3C", "syslog")
	if got := ts.TS.Format("2006-01-02 15:04:05"); got != "2025-12-08 16:11:29" {
		t.Errorf("ts=%q，应为 2025-12-08 16:11:29", got)
	}
}

// 非会话的 Comware 报文（%%01SEC/4/POLICY_DENY）只补模块/报文类型字段，
// 不能被会话规则认成 fw.session。
func TestComwareHeaderWithoutSession(t *testing.T) {
	e := ParseLine("Dec 08 16:11:29 2026 H3C %%01SEC/4/POLICY_DENY(l): "+
		"SrcIPAddr(1003)=10.1.1.1;DstIPAddr(1007)=10.2.2.2;", "H3C", "syslog")
	if e.Event == "fw.session" {
		t.Errorf("没有会话动作的报文不该判成 fw.session")
	}
	if got := fieldText(e.Fields, "module"); got != "SEC" {
		t.Errorf("module=%q，应为 SEC", got)
	}
	if got := fieldText(e.Fields, "log_type"); got != "POLICY_DENY" {
		t.Errorf("log_type=%q，应为 POLICY_DENY", got)
	}
}

// 采集端导出/导入的原文带 device_ip / src_msg 外壳：壳要脱掉，
// 里面的设备地址写进 device_ip（而不是当成正文的一部分）。
func TestCollectorDumpEnvelope(t *testing.T) {
	// 采集器落盘时两段之间可能是 0x1e（记录分隔符）而不是空格，两种都要脱掉
	line := "device_ip=8.8.8.6\x1esrc_msg=<6> Dec 08 16:11:29 2026 H3C %%" + `10 VsysId:1 session/6/SESSION_IPV4_FLOW: ` +
		`Protocol(1001)=UDP;SrcIPAddr(1003)=10.208.223.103;SrcPort(1004)=53148;` +
		`DstIPAddr(1007)=202.102.152.3;DstPort(1008)=53;Event(1048)=(8)Session created;`
	e := ParseLine(line, "10.0.0.201", "import")
	if e.Event != "fw.session" {
		t.Errorf("event=%q，应能从外壳里解析出 fw.session（message=%q）", e.Event, e.Message)
	}
	if got := fieldText(e.Fields, "device_ip"); got != "8.8.8.6" {
		t.Errorf("device_ip=%q，应为 8.8.8.6", got)
	}
	if got := fieldText(e.Fields, "src_ip"); got != "10.208.223.103" {
		t.Errorf("src_ip=%q，应为 10.208.223.103", got)
	}
	if strings.Contains(e.Message, "device_ip=") || strings.Contains(e.Message, "src_msg=") {
		t.Errorf("正文不该还带外壳：%q", e.Message)
	}
}
