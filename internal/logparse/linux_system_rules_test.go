package logparse

import (
	"strings"
	"testing"
)

// sshd 正常断开有三种带用户名的写法（user / invalid user / authenticating user），
// 以前只认不带用户名的两条，带 user 的全部落到 fallback。
func TestSSHDisconnectedWithUserVariants(t *testing.T) {
	cases := []struct {
		line, user, ip, port string
	}{
		{"Disconnected from user jingting 10.0.0.201 port 53398", "jingting", "10.0.0.201", "53398"},
		{"Disconnected from invalid user admin 10.0.0.201 port 5522 [preauth]", "admin", "10.0.0.201", "5522"},
		{"Disconnected from authenticating user root 10.0.0.201 port 2200 [preauth]", "root", "10.0.0.201", "2200"},
		{"Received disconnect from 10.0.0.201 port 53398:11: disconnected by user", "", "10.0.0.201", "53398"},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "dev-01", "/var/log/auth.log")
		if e.Event != "ssh.disconnected" {
			t.Errorf("%q: event=%q fields=%v", c.line, e.Event, e.Fields)
			continue
		}
		if got, _ := e.Fields["src_ip"].(string); got != c.ip {
			t.Errorf("%q: src_ip=%q", c.line, got)
		}
		if got, _ := e.Fields["src_port"].(string); got != c.port {
			t.Errorf("%q: src_port=%q", c.line, got)
		}
		gotUser, _ := e.Fields["user"].(string)
		if gotUser != c.user {
			t.Errorf("%q: user=%q want %q", c.line, gotUser, c.user)
		}
		if c.user != "" && !strings.Contains(e.Summary, "用户 "+c.user) {
			t.Errorf("%q: 摘要应带用户名，实际 %q", c.line, e.Summary)
		}
	}
}

// Linux 主机系统服务：真实样例必须命中各自的事件，字段与摘要可读，
// 不能继续落到 fallback。
func TestLinuxSystemRulesParseRealSamples(t *testing.T) {
	loadBuiltinLibrary(t)
	cases := []struct {
		line    string
		event   string
		fields  map[string]string
		sumPart string
	}{
		{
			"ens33: DHCPv4 address 10.0.0.28/24, gateway 10.0.0.254 acquired from 10.0.0.254",
			"net.dhcp_acquired",
			map[string]string{"iface": "ens33", "addr": "10.0.0.28/24", "gateway": "10.0.0.254", "server": "10.0.0.254"},
			"获取 IPv4 地址 10.0.0.28/24",
		},
		{
			"ens33: DHCPv6 address 2408:8214:4020:f591::ae4/128 (valid for 1h 59min 59s, preferred for 1h 59min 59s)",
			"net.dhcp_acquired",
			map[string]string{"iface": "ens33", "addr": "2408:8214:4020:f591::ae4/128"},
			"获取 IPv6 地址 2408:8214:4020:f591::ae4/128",
		},
		{"ens33: DHCP lease lost", "net.dhcp_lost", map[string]string{"iface": "ens33"}, "租约已失效"},
		{"ens33: Gained IPv6LL", "net.ipv6ll", map[string]string{"iface": "ens33"}, "IPv6 链路本地地址"},
		{
			"ens33: Configuring with /run/systemd/network/10-netplan-ens33.network.",
			"net.iface_config",
			map[string]string{"iface": "ens33", "config": "/run/systemd/network/10-netplan-ens33.network"},
			"按配置 /run/systemd/network/10-netplan-ens33.network",
		},
		{"Enumeration completed", "net.enumeration_done", nil, "枚举完成"},
		{
			`[system] Activating via systemd: service name='org.freedesktop.fwupd' unit='fwupd.service' requested by ':1.204' (uid=989 pid=16854 comm="/usr/bin/fwupdmgr refresh" label="unconfined")`,
			"dbus.service_activate",
			map[string]string{"service": "org.freedesktop.fwupd", "unit": "fwupd.service", "comm": "/usr/bin/fwupdmgr refresh", "pid": "16854"},
			"D-Bus 请求激活服务 org.freedesktop.fwupd",
		},
		{
			"[system] Successfully activated service 'org.freedesktop.fwupd'",
			"dbus.service_activated",
			map[string]string{"service": "org.freedesktop.fwupd"},
			"D-Bus 服务已激活",
		},
		{
			"01:39:36.885 FuMain               fwupd 1.9.30 ready for requests (locale en_US.UTF-8)",
			"fwupd.ready",
			map[string]string{"version": "1.9.30", "locale": "en_US.UTF-8"},
			"版本 1.9.30",
		},
		{
			"01:41:40.203 FuMain               Received SIGTERM",
			"fwupd.stop", nil, "收到 SIGTERM",
		},
		{"Updating lvfs", "fwupd.refresh", map[string]string{"remote": "lvfs"}, "刷新固件元数据源 lvfs"},
		{
			"Successfully downloaded new metadata: 0 local devices supported",
			"fwupd.metadata",
			map[string]string{"detail": "0 local devices supported"},
			"固件元数据下载完成",
		},
		{"Reloading...", "systemd.daemon_reload", nil, "重新加载"},
		{
			"netplan-ovs-cleanup.service - Open vSwitch configuration for cleanup was skipped because of an unmet condition check (ConditionFileIsExecutable=/usr/bin/ovs-vsctl).",
			"systemd.unit_skipped",
			map[string]string{"unit": "netplan-ovs-cleanup.service", "condition": "ConditionFileIsExecutable=/usr/bin/ovs-vsctl"},
			"单元 netplan-ovs-cleanup.service 被跳过",
		},
		{
			"Using degraded feature set UDP instead of UDP+EDNS0 for DNS server 114.114.114.114.",
			"dns.feature_degraded",
			map[string]string{"server": "114.114.114.114", "current": "UDP", "preferred": "UDP+EDNS0"},
			"DNS 服务器 114.114.114.114 降级使用 UDP",
		},
		{
			"Grace period over, resuming full feature set (UDP+EDNS0) for DNS server 114.114.114.114.",
			"dns.feature_resumed",
			map[string]string{"server": "114.114.114.114", "features": "UDP+EDNS0"},
			"恢复完整功能集",
		},
		{"Clock change detected. Flushing caches.", "dns.cache_flush", nil, "刷新 DNS 缓存"},
		{"daemon start", "packagekit.start", nil, "PackageKit 已启动"},
		{"daemon quit", "packagekit.stop", nil, "PackageKit 已退出"},
		{
			"error: odoo.bak-20261123-115803:1 duplicate log entry for /var/log/odoo/odoo-server.log",
			"logrotate.duplicate",
			map[string]string{"file": "odoo.bak-20261123-115803", "target": "/var/log/odoo/odoo-server.log"},
			"日志轮转配置重复",
		},
		{
			"error: found error in file odoo.bak-20261123-115803, skipping",
			"logrotate.file_error",
			map[string]string{"file": "odoo.bak-20261123-115803"},
			"已跳过",
		},
		{
			"/usr/bin/unattended-upgrade:567: DeprecationWarning: This process (pid=17753) is multi-threaded, use of fork() may lead to deadlocks in the child.",
			"python.warning",
			map[string]string{"source": "/usr/bin/unattended-upgrade", "line": "567"},
			"Python 脚本运行告警",
		},
		{"  pid = os.fork()", "python.warning_context", nil, "os.fork()"},
		{
			"workqueue: blk_mq_run_work_fn hogged CPU for >10000us 64 times, consider switching to WQ_UNBOUND",
			"kernel.workqueue_hog",
			map[string]string{"workqueue": "blk_mq_run_work_fn", "us": "10000", "times": "64"},
			"内核工作队列 blk_mq_run_work_fn",
		},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "dev-01", "/var/log/syslog")
		if e.Event != c.event {
			t.Errorf("%q: event=%q want %q (parser=%v)", c.line, e.Event, c.event, e.Fields["parser"])
			continue
		}
		for k, v := range c.fields {
			if got, _ := e.Fields[k].(string); got != v {
				t.Errorf("%q: 字段 %s=%q want %q", c.line, k, got, v)
			}
		}
		if !strings.Contains(e.Summary, c.sumPart) {
			t.Errorf("%q: 摘要应含 %q，实际 %q", c.line, c.sumPart, e.Summary)
		}
		if e.Category == "" || e.Category == "unknown" {
			t.Errorf("%q: 归类仍为空 (%q)", c.line, e.Category)
		}
	}
}

// 网卡链路 up/down 由字段规则判定（networkd 与内核驱动都落 net.link_up / net.link_down）。
func TestLinuxNicLinkState(t *testing.T) {
	loadBuiltinLibrary(t)
	cases := []struct {
		line, event, iface string
	}{
		{"ens33: Link UP", "net.link_up", "ens33"},
		{"ens33: Link DOWN", "net.link_down", "ens33"},
		{"ens33: Gained carrier", "net.link_up", "ens33"},
		{"ens33: Lost carrier", "net.link_down", "ens33"},
		{"e1000: ens33 NIC Link is Up 1000 Mbps Full Duplex, Flow Control: None", "net.link_up", "ens33"},
	}
	for _, c := range cases {
		e := ParseLine(c.line, "dev-01", "/var/log/syslog")
		if e.Event != c.event {
			t.Errorf("%q: event=%q want %q (fields=%v)", c.line, e.Event, c.event, e.Fields)
			continue
		}
		if got, _ := e.Fields["iface"].(string); got != c.iface {
			t.Errorf("%q: iface=%q", c.line, got)
		}
	}
}

// Ubuntu 的 50-motd-news 横幅按应用名归类，不能再挂在未解析里。
func TestMotdBannerIsClassified(t *testing.T) {
	line := `<134>Dec 22 15:00:00 dev-01 50-motd-news[123]:  * Canonical Workshop gives developers fast, composable, reproducible, and`
	e := ParseLine(line, "", "/var/log/syslog")
	if e.Event != "motd.banner" {
		t.Fatalf("event=%q app=%q message=%q fields=%v", e.Event, e.App, e.Message, e.Fields)
	}
	if e.Category != "system" {
		t.Errorf("category=%q", e.Category)
	}
	if !strings.Contains(e.Summary, "登录欢迎信息") {
		t.Errorf("summary=%q", e.Summary)
	}
}
