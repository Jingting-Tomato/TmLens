package logparse

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// rsyslog / 汇聚器转发时的典型形态：外层 RFC5424 + 内含 SD + 内层再套一条完整报文。
// 之前的实现会把这整串塞进 message，用户看到的是 [timeQuality ...] 噪音。
func TestRFC5424WithStructuredDataAndNested(t *testing.T) {
	line := `<134>1 - - - - - [timeQuality tzKnown="1" isSynced="1" syncAccuracy="410500"] ` +
		`<134>1 - fw-henan-01 tmtest - - - 检测到端口扫描`
	e := ParseLine(line, "", "syslog/udp")
	if e == nil {
		t.Fatal("解析返回 nil")
	}
	if e.Hostname != "fw-henan-01" {
		t.Errorf("主机名应取内层设备名，实际 %q", e.Hostname)
	}
	if e.App != "tmtest" {
		t.Errorf("应用应取内层，实际 %q", e.App)
	}
	if strings.Contains(e.Message, "timeQuality") {
		t.Errorf("结构化数据未剥离，message=%q", e.Message)
	}
	if !strings.Contains(e.Message, "检测到端口扫描") {
		t.Errorf("message 应保留正文，实际 %q", e.Message)
	}
	if e.Fields["nested"] != true {
		t.Error("应标记为嵌套报文")
	}
}

func TestRFC5424PlainWithSD(t *testing.T) {
	line := `<165>1 2003-10-11T22:14:15.003Z mymachine.example.com evntslog 88 ID47 ` +
		`[exampleSDID@32473 iut="3" eventSource="Application"] An application event log entry`
	e := ParseLine(line, "", "syslog/tcp")
	if e.Hostname != "mymachine.example.com" {
		t.Errorf("hostname=%q", e.Hostname)
	}
	if e.App != "evntslog" {
		t.Errorf("app=%q", e.App)
	}
	if e.Message != "An application event log entry" {
		t.Errorf("message=%q", e.Message)
	}
	if e.Facility != "local4" {
		t.Errorf("facility 应为 local4（165 / 8 = 20），实际 %q", e.Facility)
	}
	if sd, _ := e.Fields["structured_data"].(string); !strings.Contains(sd, "exampleSDID@32473") {
		t.Errorf("SD 未留档: %v", e.Fields["structured_data"])
	}
}

// 一个报文里连续两个 SD 段，且引号内含 ]，不能提前截断。
func TestRFC5424MultiSDWithBracketInQuote(t *testing.T) {
	line := `<34>1 2003-10-11T22:14:15.003Z host1 app1 - - [a@1 x="1"][b@2 y="]"] the message`
	e := ParseLine(line, "", "syslog/udp")
	if e.Message != "the message" {
		t.Errorf("message=%q", e.Message)
	}
	sd, _ := e.Fields["structured_data"].(string)
	if !strings.Contains(sd, `b@2`) || !strings.HasSuffix(sd, "]") {
		t.Errorf("两个 SD 段应完整保留，实际 %q", sd)
	}
}

func TestRFC3164(t *testing.T) {
	line := `<34>Oct 11 22:14:15 mymachine su: 'su root' failed for lonvick on /dev/pts/8`
	e := ParseLine(line, "", "syslog/udp")
	if e.Hostname != "mymachine" {
		t.Errorf("hostname=%q", e.Hostname)
	}
	if e.App != "su" {
		t.Errorf("app=%q", e.App)
	}
	if e.Severity != "critical" {
		t.Errorf("severity 应为 critical（34 mod 8 = 2），实际 %q", e.Severity)
	}
	if e.Facility != "auth" {
		t.Errorf("facility 应为 auth（34 / 8 = 4），实际 %q", e.Facility)
	}
}

// 设备在 +08:00、服务器在 UTC 时，RFC3164 的本地时间会被解析成"未来"，
// 这类日志会一直落在查询窗口之外，必须拉回接收时刻。
func TestFutureTimestampCorrected(t *testing.T) {
	future := time.Now().Add(8 * time.Hour).Format(time.RFC3339)
	e := ParseLine("<134>1 "+future+" dev-01 tmapp - - - hello", "", "syslog/udp")
	if e.TS.After(time.Now().Add(time.Minute)) {
		t.Errorf("未来时间未修正: %v", e.TS)
	}
	if e.Fields["reported_ts"] == nil {
		t.Error("原始时间应留档在 reported_ts")
	}
	if _, ok := e.Fields["clock_skew_s"]; !ok {
		t.Error("应记录时钟偏差 clock_skew_s")
	}
}

func TestSplitStructuredData(t *testing.T) {
	cases := []struct {
		in, sd, msg string
	}{
		{"- hello", "-", "hello"},
		{"-", "-", ""},
		{`[a b="1"] hi`, `[a b="1"]`, "hi"},
		{`[a][b] tail`, `[a][b]`, "tail"},
	}
	for _, c := range cases {
		sd, msg, ok := splitStructuredData(c.in)
		if !ok || sd != c.sd || msg != c.msg {
			t.Errorf("splitStructuredData(%q) = %q,%q,%v；期望 %q,%q", c.in, sd, msg, ok, c.sd, c.msg)
		}
	}
}

// ---------- systemd 单元生命周期 ----------
//
// 这族消息在系统日志里占三成以上，且措辞规律（动词 + 单元名 - 描述）。
// 之前每条都落到 fallback、event 为空，检索页只能靠肉眼在原文里找。

func TestSystemdUnitFamily(t *testing.T) {
	cases := []struct {
		line   string
		event  string
		unit   string
		action string
	}{
		{"Listening on dirmngr.socket - GnuPG network certificate management daemon.", "systemd.socket_listen", "dirmngr.socket", "listen"},
		{"Closed dbus.socket - D-Bus User Message Bus Socket.", "systemd.socket_close", "dbus.socket", "close"},
		{"Reached target timers.target - Timers.", "systemd.target_reached", "timers.target", "reach"},
		{"Created slice user-1000.slice - User Slice of UID 1000.", "systemd.slice_created", "user-1000.slice", "create"},
		{"Removed slice app.slice - User Application Slice.", "systemd.slice_removed", "app.slice", "remove"},
		{"Queued start job for default.target.", "systemd.job_queued", "default.target", "queue"},
		{"Activating swapfile.swap - /swapfile.", "systemd.unit_activating", "swapfile.swap", "activating"},
		{"Reloading nginx.service - A high performance web server.", "systemd.unit_reloading", "nginx.service", "reloading"},
		{"Mounting /data - Data Disk.", "systemd.mount", "/data", "mount"},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "dev-01", "/var/log/syslog")
		if e.Event != c.event {
			t.Errorf("%q 事件应为 %q，实际 %q", c.line, c.event, e.Event)
		}
		if e.Category != "system" {
			t.Errorf("%q 分类应为 system，实际 %q", c.line, e.Category)
		}
		if got, _ := e.Fields["unit"].(string); got != c.unit {
			t.Errorf("%q unit 应为 %q，实际 %q", c.line, c.unit, got)
		}
		if got, _ := e.Fields["action"].(string); got != c.action {
			t.Errorf("%q action 应为 %q，实际 %q", c.line, c.action, got)
		}
		if e.Severity != "info" {
			t.Errorf("%q 不应提级，实际 %q", c.line, e.Severity)
		}
		if p, _ := e.Fields["parser"].(string); p != "builtin:"+c.event {
			t.Errorf("%q 解析依据应为 builtin:%s，实际 %q", c.line, c.event, p)
		}
	}
}

// 开机耗时没有单元名，别把整句当 unit。
func TestSystemdBootDuration(t *testing.T) {
	e := ParseLine("Startup finished in 2.154s (kernel) + 4.312s (userspace) = 6.467s.", "dev-01", "/var/log/syslog")
	if e.Event != "systemd.boot" {
		t.Errorf("event=%q", e.Event)
	}
	if _, ok := e.Fields["unit"]; ok {
		t.Errorf("开机耗时不该有 unit 字段: %v", e.Fields["unit"])
	}
	if d, _ := e.Fields["duration"].(string); !strings.Contains(d, "6.467s") {
		t.Errorf("duration=%q", d)
	}
	if !strings.Contains(e.Summary, "系统启动完成") {
		t.Errorf("摘要应说明开机耗时，实际 %q", e.Summary)
	}
}

// "Closed" 太常见，非套接字不能算 socket 事件，否则应用的 "Closed connection" 会被吞。
func TestSystemdClosedNonSocketIgnored(t *testing.T) {
	e := ParseLine("Closed connection from 10.0.0.9", "dev-01", "/var/log/syslog")
	if e.Event == "systemd.socket_close" {
		t.Errorf("非套接字的 Closed 不应算 socket 关闭: %v", e.Fields)
	}
	if e.Category != "system" && e.Category != "app" {
		t.Errorf("分类被误改: %q", e.Category)
	}
}

// ---------- Go 标准库 log 前缀 ----------

func TestGoLogPrefix(t *testing.T) {
	ts := time.Now().Add(-90 * time.Minute).Truncate(time.Second)
	line := ts.Format("2006/01/02 15:04:05") + " [metrics] 上报失败: 服务端返回 502"
	e := ParseLine(line, "dev-01", "/var/log/app.log")
	if !e.TS.Equal(ts) {
		t.Errorf("时间戳应取自行首前缀 %v，实际 %v（落成接收时刻说明前缀没解析）", ts, e.TS)
	}
	if e.Message != "[metrics] 上报失败: 服务端返回 502" {
		t.Errorf("message 应剥掉时间前缀，实际 %q", e.Message)
	}
	if e.Severity != "error" {
		t.Errorf("含「失败」「502」应为 error，实际 %q", e.Severity)
	}
}

// ---------- Python ASGI 访问日志 ----------

// loadBuiltinLibrary 把内置规则库装进内存快照，模拟服务端启动后的状态。
func loadBuiltinLibrary(t *testing.T) {
	t.Helper()
	rules := make([]*store.ParseRule, 0, len(builtinRules))
	for i, b := range builtinRules {
		rules = append(rules, &store.ParseRule{
			ID: int64(i + 1), Key: b.Key, Name: b.Name, Event: b.Event,
			Category: b.Category, Severity: b.Severity, Tags: b.Tags,
			Pattern: b.Pattern, SummaryOverride: b.SummaryTpl, Priority: b.Priority,
			// 线上 seed 给内置规则传 -1（自动推导），测试要和库里的真实值一致；
			// 用零值 0 会写进 fields.risk_rule，把日志压成流水级。
			Risk: -1, LogLevel: -1, SecLevel: -1,
			// Load 现在按 enabled 过滤（传进来越来越多是全量规则），
			// 测试模拟的是「规则库里全部启用」的状态。
			Enabled: true,
		})
	}
	sort.SliceStable(rules, func(i, j int) bool { return rules[i].Priority < rules[j].Priority })
	if n, bad := Load(rules); n == 0 || len(bad) > 0 {
		t.Fatalf("内置规则装载失败: n=%d bad=%v", n, bad)
	}
}

func TestUvicornAccessLog(t *testing.T) {
	loadBuiltinLibrary(t)
	line := `INFO:     10.10.10.100:60715 - "GET /api/scans/2/progress HTTP/1.1" 200 OK`
	e := ParseLine(line, "app-01", "/var/log/app.log")
	if e.Event != "http.access" {
		t.Fatalf("event=%q fields=%v", e.Event, e.Fields)
	}
	want := map[string]string{
		"src_ip": "10.10.10.100", "src_port": "60715",
		"method": "GET", "path": "/api/scans/2/progress", "status": "200",
	}
	for k, v := range want {
		if got, _ := e.Fields[k].(string); got != v {
			t.Errorf("字段 %s 应为 %q，实际 %q", k, v, got)
		}
	}
	// app 不能被 "INFO:" 顶掉：这是应用自己打的级别前缀，不是程序名
	if e.App == "INFO" {
		t.Error("app 不应被解析成 INFO")
	}
	if !strings.Contains(e.Summary, "HTTP 访问") || !strings.Contains(e.Summary, "/api/scans/2/progress") {
		t.Errorf("摘要应含方法与路径，实际 %q", e.Summary)
	}
}

// 摘要里的地址/端口要带中文标签：「10.0.0.9:22」读者得自己猜哪段是端口。
func TestSummaryLabelsAddressAndPort(t *testing.T) {
	loadBuiltinLibrary(t)
	e := ParseLine("sshd[37267]: Accepted password for jingting from 10.0.0.201 port 49278 ssh2",
		"Ubuntu-10.0.0.28-Odoo_ERP", "/var/log/auth.log")
	if e.Event != "ssh.login_success" {
		t.Fatalf("event=%q fields=%v", e.Event, e.Fields)
	}
	for _, want := range []string{"用户 jingting", "源地址 10.0.0.201", "源端口 49278"} {
		if !strings.Contains(e.Summary, want) {
			t.Errorf("摘要应含 %q，实际 %q", want, e.Summary)
		}
	}
	if strings.Contains(e.Summary, "10.0.0.201:") {
		t.Errorf("摘要不应再用 IP:port 写法，实际 %q", e.Summary)
	}
}

// 源/目的拼接：缺一边时不留孤零零的箭头，也不留「端口 0」。
func TestFromToWording(t *testing.T) {
	cases := []struct{ src, sport, dst, dport, want string }{
		{"10.0.0.5", "44321", "10.0.0.28", "443", "源地址 10.0.0.5，源端口 44321 → 目的地址 10.0.0.28，目的端口 443"},
		{"10.0.0.5", "", "10.0.0.28", "", "源地址 10.0.0.5 → 目的地址 10.0.0.28"},
		{"", "", "10.0.0.28", "80", "目的地址 10.0.0.28，目的端口 80"},
		{"10.0.0.5", "0", "", "", "源地址 10.0.0.5"},
	}
	for _, c := range cases {
		if got := fromTo(c.src, c.sport, c.dst, c.dport); got != c.want {
			t.Errorf("fromTo(%q,%q,%q,%q)=%q，应为 %q", c.src, c.sport, c.dst, c.dport, got, c.want)
		}
	}
}

func TestUvicornLifecycleLog(t *testing.T) {
	loadBuiltinLibrary(t)
	e := ParseLine("INFO:     Started server process [1234]", "app-01", "/var/log/app.log")
	if e.Event != "app.lifecycle" {
		t.Errorf("event=%q fields=%v", e.Event, e.Fields)
	}
}

// 规则顺序回归：tomcat 与 ASGI 访问日志都以 "INFO" 开头，
// 靠 priority + 预筛关键字区分，这类问题只有在整张规则库一起跑时才暴露。
func TestTomcatDoesNotStealASGI(t *testing.T) {
	loadBuiltinLibrary(t)
	e := ParseLine(`INFO:     10.10.10.100:60715 - "GET /api/x HTTP/1.1" 200 OK`, "app-01", "/var/log/app.log")
	if e.Event != "http.access" {
		t.Errorf("ASGI 访问日志被其它规则抢走: event=%q parser=%v", e.Event, e.Fields["parser"])
	}
	// Tomcat 自己那条（SEVERE 才是预筛关键字覆盖的范围）要照常命中
	e2 := ParseLine("SEVERE: Servlet.service() for servlet [app] threw exception", "app-02", "/var/log/catalina.out")
	if e2.Event != "app.java" {
		t.Errorf("Tomcat 严重日志未识别: event=%q", e2.Event)
	}
}

// src_ip 语义：连接地址是「谁转过来的」，报文里的来源才是日志描述的对象。
// 防火墙 / nginx / ASGI 的访问日志全靠这个字段做溯源与告警匹配。
func TestRuleSrcIPOverridesDeviceIP(t *testing.T) {
	loadBuiltinLibrary(t)
	e := ParseLine(`INFO:     10.10.10.100:60715 - "GET /api/x HTTP/1.1" 200 OK`,
		"dev-01", "syslog/udp", "10.0.0.28")
	if got, _ := e.Fields["src_ip"].(string); got != "10.10.10.100" {
		t.Errorf("src_ip 应取报文里的客户端地址，实际 %q（落成连接地址说明规则被设备地址挡住了）", got)
	}
	if got, _ := e.Fields["device_ip"].(string); got != "10.0.0.28" {
		t.Errorf("device_ip 应保留连接地址，实际 %q", got)
	}
}

// 报文里没有更具体的来源时，src_ip 仍用连接地址兜底，行为与旧版一致。
func TestSrcIPFallsBackToDeviceIP(t *testing.T) {
	e := ParseLine("kernel: link is up", "dev-01", "syslog/udp", "10.0.0.28")
	if got, _ := e.Fields["src_ip"].(string); got != "10.0.0.28" {
		t.Errorf("src_ip 应回退到连接地址，实际 %q", got)
	}
}

// 应用日志经 rsyslog 转发：外层 syslog 时间 + 内层应用自己的时间前缀。
// 之前内层前缀会留在正文里，时间轴也记成转发时刻。
func TestNestedGoLogPrefixInSyslog(t *testing.T) {
	inner := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	line := "<134>Dec  6 04:10:00 dev-01 license-platform: " +
		inner.Format("2006/01/02 15:04:05") + " [metrics] 上报失败: 服务端返回 502"
	e := ParseLine(line, "", "syslog/tcp")
	if !e.TS.Equal(inner) {
		t.Errorf("应取内层时间 %v，实际 %v", inner, e.TS)
	}
	if e.Message != "[metrics] 上报失败: 服务端返回 502" {
		t.Errorf("内层时间前缀应被剥掉，实际 %q", e.Message)
	}
	if e.App != "license-platform" {
		t.Errorf("app 应保留外层 syslog 的标识，实际 %q", e.App)
	}
}

// 「单元名: 状态」形态，且不能抢走 service.failed / service.stopped 的更精确事件名。
func TestSystemdUnitState(t *testing.T) {
	e := ParseLine("loglens-server.service: Succeeded.", "dev-01", "/var/log/syslog")
	if e.Event != "systemd.unit_state" {
		t.Errorf("event=%q fields=%v", e.Event, e.Fields)
	}
	if got, _ := e.Fields["unit"].(string); got != "loglens-server.service" {
		t.Errorf("unit=%q", got)
	}

	// 更精确的内置规则优先
	e2 := ParseLine("nginx.service: Failed with result 'exit-code'.", "dev-01", "/var/log/syslog")
	if e2.Event != "service.failed" {
		t.Errorf("Failed 仍应由 service.failed 处理，实际 %q", e2.Event)
	}
	e3 := ParseLine("nginx.service: Deactivated successfully.", "dev-01", "/var/log/syslog")
	if e3.Event != "service.stopped" {
		t.Errorf("Deactivated 仍应由 service.stopped 处理，实际 %q", e3.Event)
	}
}

// sshd 主动断开与网卡状态迁移：两类在服务器日志里都很高频，之前都落到 fallback。
func TestSSHDisconnectedAndLinkState(t *testing.T) {
	e := ParseLine("Disconnected from 10.0.0.201 port 62436 [preauth]", "dev-01", "/var/log/auth.log")
	if e.Event != "ssh.disconnected" {
		t.Errorf("event=%q", e.Event)
	}
	if got, _ := e.Fields["src_ip"].(string); got != "10.0.0.201" {
		t.Errorf("src_ip=%q", got)
	}
	if e.Fields["preauth"] != true {
		t.Error("preauth 标记应保留")
	}

	n := ParseLine("device (ens192): state change: config -> failed", "dev-01", "/var/log/syslog")
	if n.Event != "net.link_state" {
		t.Errorf("event=%q", n.Event)
	}
	if n.Severity != "warning" {
		t.Errorf("网卡进入 failed 应提级 warning，实际 %q", n.Severity)
	}
	n2 := ParseLine("device (ens192): state change: config -> ip-config", "dev-01", "/var/log/syslog")
	if n2.Severity != "info" {
		t.Errorf("正常迁移不应提级，实际 %q", n2.Severity)
	}
}

// ---------- 分类与用途标签 ----------
//
// 分类答「属于哪个技术域」，标签答「要不要留痕、要不要当安全事件看」。
// 这两条线必须能各自独立走：sudo 是系统域但必须留痕，pam 会话是安全域
// 但只是机制心跳不能算留痕。

// hasTag 的实现放在 risk.go（生产代码也要用），测试直接复用。

// audit 不再是分类。它会自己长回来——只要有人觉得「这条像审计日志」就顺手写上，
// 于是又变成按感觉贴标签。用一条全量断言钉住。
func TestNoBuiltinRuleUsesAuditCategory(t *testing.T) {
	for _, b := range builtinRules {
		if b.Category == "audit" {
			t.Errorf("%s 仍把 audit 当分类：审计是用途，不是技术域", b.Key)
		}
		if b.Category == "" {
			t.Errorf("%s 没有分类", b.Key)
		}
		for _, tag := range b.Tags {
			if tag != "audit" && tag != "security" {
				t.Errorf("%s 出现未知标签 %q", b.Key, tag)
			}
		}
	}
}

// 存储/监控设备输出的是设备事件，不是「审计」这个域；它们的访问记录才需要留痕。
func TestNASRulesAreSystemDomainWithAuditTag(t *testing.T) {
	for _, b := range builtinRules {
		if b.Key != "vendors.nas" {
			continue
		}
		if b.Category != "system" {
			t.Errorf("NAS 事件属于存储设备域，应为 system，实际 %q", b.Category)
		}
		if len(b.Tags) != 1 || b.Tags[0] != "audit" {
			t.Errorf("NAS 访问记录要留痕，tags=%v", b.Tags)
		}
		return
	}
	t.Fatal("没找到 vendors.nas 规则")
}

func TestSudoIsSystemDomainAndAudited(t *testing.T) {
	loadBuiltinLibrary(t)
	line := "sudo:   jingting : TTY=pts/0 ; PWD=/home/jingting ; USER=root ; COMMAND=/usr/bin/systemctl restart nginx"
	e := ParseLine(line, "dev-01", "/var/log/auth.log")
	if e.Category != "system" {
		t.Errorf("sudo 命令是主机系统操作，分类应为 system，实际 %q", e.Category)
	}
	if !hasTag(e, "audit") {
		t.Errorf("sudo 必须留痕，tags=%q event=%q", e.Fields["tags"], e.Event)
	}
}

// pam 会话开闭每小时几千条（每个 cron 任务都刷），打上 audit 就等于把审计视图废掉。
func TestPamSessionIsNotAudited(t *testing.T) {
	loadBuiltinLibrary(t)
	e := ParseLine("cron[1234]: pam_unix(cron:session): session opened for user root(uid=0) by (uid=0)",
		"dev-01", "/var/log/auth.log")
	if e.Event != "auth.session" {
		t.Fatalf("event=%q，期望 auth.session", e.Event)
	}
	if hasTag(e, "audit") {
		t.Errorf("机制心跳不该算留痕，否则审计视图被 cron 淹没：tags=%q", e.Fields["tags"])
	}
}

func TestSelinuxDeniedIsSecurity(t *testing.T) {
	loadBuiltinLibrary(t)
	line := `type=AVC msg=audit(1700000000.123:456): avc:  denied  { read } for  pid=1 comm="systemd"`
	e := ParseLine(line, "dev-01", "/var/log/audit/audit.log")
	if e.Category != "security" {
		t.Errorf("AVC denied 是策略拒绝，分类应为 security，实际 %q", e.Category)
	}
	if !hasTag(e, "security") {
		t.Errorf("tags=%q event=%q", e.Fields["tags"], e.Event)
	}
}

// 规则库里声明的标签要真的落到日志上。只写在规则上、日志里查不到，
// 就是又一个「只展示不生效」的字段，跟被替换掉的 log_type 一个毛病。
func TestLibraryRuleTagsReachLogFields(t *testing.T) {
	loadBuiltinLibrary(t)

	e := ParseLine("1700000000.123  150 10.1.1.5 TCP_MISS/200 4096 GET http://example.com/ - DIRECT/93.184.216.34 text/html",
		"proxy-01", "/var/log/squid/access.log")
	if e.Event != "http.access" {
		t.Fatalf("event=%q，期望 http.access", e.Event)
	}
	if !hasTag(e, "audit") {
		t.Errorf("Squid 访问日志是上网行为留痕，tags=%q", e.Fields["tags"])
	}

	// 多标签要能同时存在：Windows 安全事件既留痕也是安全关注。
	e2 := ParseLine("EventID=4624  Account Name=jsmith  LogonType=3", "win-01", "/var/log/wef.txt")
	if !hasTag(e2, "audit") || !hasTag(e2, "security") {
		t.Errorf("Windows 安全事件应同时带 audit 与 security，tags=%q", e2.Fields["tags"])
	}
}

// 没有任何规则命中时不该凭空产生标签。
func TestFallbackHasNoTags(t *testing.T) {
	e := ParseLine("some completely unknown line without any pattern", "dev-01", "/var/log/x.log")
	if s, _ := e.Fields["tags"].(string); s != "" {
		t.Errorf("兜底日志不该有用途标签，实际 %q", s)
	}
}

// 风险等级（risk）与 syslog 严重度是两套刻度：一条 info 的登录失败是低危，
// 一条 warning 的 cron 是审计级。之前把「告警级别」按 syslog 存的后果就是
// 「越急的日志在列表里越靠后」，这里用几个典型场景把方向钉死。
func TestRiskLevelsFollowDisposition(t *testing.T) {
	loadBuiltinLibrary(t)

	cases := []struct {
		name, line, source string
		want               int
	}{
		// 单次登录失败：设备报 warning，但处置优先级高于普通 error
		{"ssh 登录失败", "sshd[123]: Failed password for invalid user admin from 10.0.0.9 port 22 ssh2", "/var/log/auth.log", RiskLow},
		// 登录成功：要留痕，但不用处置
		{"ssh 登录成功", "sshd[123]: Accepted password for root from 10.0.0.9 port 22 ssh2", "/var/log/auth.log", RiskAudit},
		// 服务停止：功能失效，工作日修复
		{"服务停止", "systemd[1]: Stopped nginx.service - A high performance web server.", "/var/log/syslog", RiskError},
		// 端口扫描类日志：设备流水，只存不分析
		{"squid 访问", "1700000000.123 12 10.0.0.2 TCP_MISS/200 512 GET http://example.com/ - DIRECT/1.1.1.1 text/html", "/var/log/squid/access.log", RiskFlow},
		// 暴力破解达阈值：已经是攻击行为
		{"反复失败", "sshd[123]: error: maximum authentication attempts exceeded for root from 10.0.0.9 port 22 ssh2", "/var/log/auth.log", RiskMedium},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "dev-01", c.source)
		if e == nil {
			t.Fatalf("%s: 解析返回 nil", c.name)
		}
		if e.Risk != c.want {
			t.Errorf("%s: risk=%d（%s），期望 %d（%s）  event=%q severity=%q",
				c.name, e.Risk, RiskName(e.Risk), c.want, RiskName(c.want), e.Event, e.Severity)
		}
	}
}

// 审计日志被清除是证据链断裂，不能被级别兜底抹成低危。
func TestAuditLogClearedIsHighRisk(t *testing.T) {
	// Windows 事件走的是 Agent 上报的结构化 JSON（EventID 才带得进来），
	// 纯文本 "EventID=1102" 只能落到规则库的通用 win 事件上。
	line := `{"EventID":1102,"ProviderName":"Microsoft-Windows-Eventlog","LogName":"Security",` +
		`"RecordId":8675309,"Message":"The audit log was cleared. SubjectUserName=jsmith"}`
	e := ParseLine(line, "win-01", "winevent:Security")
	if e.Risk < RiskHigh {
		t.Errorf("审计日志被清除应是高危，实际 %d（%s）", e.Risk, RiskName(e.Risk))
	}
}

// 风险等级只能被级别往上抬，不能被压：流水类日志如果设备明确报了 error，
// 说明这条访问真出了问题，不能让「只存不分析」把它藏起来。
func TestRiskNeverLoweredBySeverity(t *testing.T) {
	e := ParseLine("sshd[1]: Failed password for root from 10.0.0.9 port 22 ssh2", "dev-01", "/var/log/auth.log")
	if e.Risk < RiskLow {
		t.Fatalf("前置条件不成立：risk=%d", e.Risk)
	}
	// 反过来：把一条流水日志的级别抬高，风险至少要跟上 error 的档位
	flow := &store.LogEntry{Event: "http.access", Category: "network", Severity: "error"}
	if got := DecideRisk(flow); got < RiskError {
		t.Errorf("流水日志被报 error 时风险应≥%d，实际 %d", RiskError, got)
	}
	// 而正常情况下它必须是 0：否则列表滚动条里全是访问流水
	flow.Severity = "info"
	if got := DecideRisk(flow); got != RiskFlow {
		t.Errorf("正常访问流水应为 %d，实际 %d", RiskFlow, got)
	}
}

// 0-7 每一档都要有中文名，前端与导出共用这份口径。
func TestRiskNamesCoverAllLevels(t *testing.T) {
	if len(RiskNames) != 8 {
		t.Fatalf("风险等级必须是 0-7 共 8 档，实际 %d", len(RiskNames))
	}
	for i := 0; i < 8; i++ {
		if name := RiskName(i); name == "" || name == "未知" {
			t.Errorf("第 %d 档缺少名称", i)
		}
	}
	if RiskName(99) != "未知" || RiskName(-1) != "未知" {
		t.Error("越界等级应返回「未知」")
	}
}
