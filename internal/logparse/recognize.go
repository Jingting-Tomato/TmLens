package logparse

import (
	"regexp"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// 字段识别层：只回答「这条原文里有什么」，不回答「这是什么日志」。
//
// 和以前「一条正则直接判事件」的写法相比，这一层的作用是把各家的书写差异
// 收敛成同一套标准字段（src_ip / src_port / user / method / status / action …）。
// 之后由 fieldRules 按字段条件判事件、渲染摘要 —— 换个厂商只要补识别器，
// 判定规则可以复用；规则库里的自定义规则也能直接按字段写条件。
//
// 设计约束：
//   - 只写「还没有」的字段，更具体的来源（JSON、规则库捕获组）优先；
//   - src_ip 例外：报文里的来源比 syslog 连接地址更具体，必须能覆盖（device_ip 留档）；
//   - 只认已知键的 k=v，不把随机 K=V 当字段塞进来。

type recognizer struct {
	key   string
	re    *regexp.Regexp
	fixed map[string]string
	post  func(f map[string]interface{}, m []string)
}

var recognizers = []recognizer{
	// ---- sshd / authd ----
	{
		key:   "sshd.accepted",
		re:    regexp.MustCompile(`^Accepted (?P<auth_method>\S+) for (?P<user>\S+) from (?P<src_ip>\S+) port (?P<src_port>\d+)`),
		fixed: map[string]string{"action": "accepted"},
	},
	{
		key:   "sshd.failed",
		re:    regexp.MustCompile(`^Failed (?P<auth_method>\S+) for (?:invalid user )?(?P<user>\S+) from (?P<src_ip>\S+) port (?P<src_port>\d+)`),
		fixed: map[string]string{"action": "failed"},
		post: func(f map[string]interface{}, m []string) {
			if strings.Contains(m[0], "invalid user ") {
				f["invalid_user"] = true
			}
		},
	},
	{
		key:   "sshd.invalid_user",
		re:    regexp.MustCompile(`^Invalid user (?P<user>\S+) from (?P<src_ip>\S+)`),
		fixed: map[string]string{"action": "invalid_user"},
	},
	{
		key:   "sshd.auth_exceeded",
		re:    regexp.MustCompile(`maximum authentication attempts exceeded for (?P<user>\S+) from (?P<src_ip>\S+)`),
		fixed: map[string]string{"action": "auth_exceeded"},
	},
	{
		key:   "sshd.connection_closed",
		re:    regexp.MustCompile(`^Connection closed by (?:authenticating user (?P<user>\S+) )?(?P<src_ip>\S+) port (?P<src_port>\d+)`),
		fixed: map[string]string{"action": "connection_closed"},
	},
	{
		// 客户端主动断开时 OpenSSH 有两种写法：
		//   Disconnected from user jingting 10.0.0.201 port 53398
		//   Disconnected from invalid user admin 10.0.0.201 port 22 [preauth]
		//   Received disconnect from 10.0.0.201 port 53398:11: disconnected by user
		// 旧正则只认没有用户名的那两种，带 user 的整批落到 fallback。
		key:   "sshd.disconnected",
		re:    regexp.MustCompile(`^(?:Disconnected from|Received disconnect from) (?:(?:invalid user|authenticating user|user) (?P<user>\S+) )?(?P<src_ip>\S+) port (?P<src_port>\d+)`),
		fixed: map[string]string{"action": "disconnected"},
		post: func(f map[string]interface{}, m []string) {
			if strings.Contains(m[0], "preauth") {
				f["preauth"] = true
			}
		},
	},
	// ---- Linux 主机网卡状态（systemd-networkd / 内核驱动）----
	// 链路 up/down 交给字段规则 net.link_up / net.link_down 判定，这里只认字段。
	{
		key: "systemd.networkd.link",
		re:  regexp.MustCompile(`^(?P<iface>\S+): Link (?P<link_state>UP|DOWN)$`),
	},
	{
		key:   "systemd.networkd.carrier_up",
		re:    regexp.MustCompile(`^(?P<iface>\S+): Gained carrier$`),
		fixed: map[string]string{"link_state": "up"},
	},
	{
		key:   "systemd.networkd.carrier_down",
		re:    regexp.MustCompile(`^(?P<iface>\S+): Lost carrier$`),
		fixed: map[string]string{"link_state": "down"},
	},
	{
		key: "kernel.nic_link",
		re:  regexp.MustCompile(`^(?P<driver>[A-Za-z0-9_-]+): (?P<iface>[^:\s]+) NIC Link is (?P<link_state>Up|Down)`),
	},
	// ---- http 访问（nginx / apache 通用组合格式）----
	{
		key:   "http.combined",
		re:    regexp.MustCompile(`^(?P<src_ip>\S+) \S+ \S+ \[(?P<time_local>[^\]]+)\] "(?P<method>[A-Z]+) (?P<path>\S+)[^"]*" (?P<status>\d{3}) (?P<bytes>\d+)`),
		fixed: map[string]string{"action": "access"},
		post: func(f map[string]interface{}, m []string) {
			if n := toInt(f["status"]); n >= 500 {
				f["server_error"] = true
			}
		},
	},
	// uvicorn / ASGI：客户端写成 "ip:port -"，端口跟地址在一段里
	{
		key:   "http.asgi",
		re:    regexp.MustCompile(`^(?:[A-Z]{4,8}:\s+)?(?P<src_ip>[0-9a-fA-F.:]+):(?P<src_port>\d+) - "(?P<method>[A-Z]+) (?P<path>\S+)[^"]*" (?P<status>\d{3})`),
		fixed: map[string]string{"action": "access"},
		post: func(f map[string]interface{}, m []string) {
			if n := toInt(f["status"]); n >= 500 {
				f["server_error"] = true
			}
		},
	},
	// nginx error.log：[error] 123#123: *456 open() ... failed
	{
		key:   "http.error",
		re:    regexp.MustCompile(`^\[(?P<level_raw>error|crit|alert|emerg)\] \d+#\d+: (?:\*?\d+ )?(?P<detail>.*)$`),
		fixed: map[string]string{"action": "http_error"},
	},
}

// kvAlias 只认这些键——设备日志里的 A=B 五花八门，全收会把垃圾塞满字段表。
var kvAlias = map[string]string{
	"src": "src_ip", "sip": "src_ip", "srcip": "src_ip", "src_ip": "src_ip", "sourceip": "src_ip",
	"dst": "dst_ip", "dip": "dst_ip", "dstip": "dst_ip", "dst_ip": "dst_ip", "destip": "dst_ip",
	"spt": "src_port", "sport": "src_port", "srcport": "src_port", "src_port": "src_port",
	"dpt": "dst_port", "dport": "dst_port", "dstport": "dst_port", "dst_port": "dst_port",
	"proto": "proto", "protocol": "proto",
	"user": "user", "username": "user", "usr": "user", "account": "user",
	"status": "status", "result": "status", "action": "action",
	"iface": "iface", "interface": "iface",
}

// extractFields 从正文里认出标准字段，写进 fields（已有的不覆盖）。
func extractFields(e *store.LogEntry) {
	if e == nil {
		return
	}
	msg := e.Message
	if msg == "" {
		msg = e.Raw
	}
	if msg == "" {
		return
	}
	// 有些路径会把 app 前缀从正文里剥掉，规则仍能对上完整原文；识别器同样两种都试。
	for _, rec := range recognizers {
		m := rec.re.FindStringSubmatch(msg)
		if m == nil && e.Raw != "" && e.Raw != msg {
			m = rec.re.FindStringSubmatch(e.Raw)
		}
		if m == nil {
			continue
		}
		names := rec.re.SubexpNames()
		for i, name := range names {
			if i == 0 || name == "" || i >= len(m) || m[i] == "" {
				continue
			}
			setField(e.Fields, name, m[i])
		}
		for k, v := range rec.fixed {
			setField(e.Fields, k, v)
		}
		if rec.post != nil {
			rec.post(e.Fields, m)
		}
	}
	extractKeyValues(e.Fields, msg)
	// 厂商侧写法（H3C / 华为 Comware 的 %% 报文头与「名字(编号)=值」）放在最后：
	// 它们只补还没认出来的字段。
	extractVendorFields(e)
}

// extractKeyValues 收「已知键」的 k=v（iptables 的 SRC=/DST=/SPT=…、pfSense 的 src=/dst=…）。
// 同名字段已在就跳过：JSON / 规则捕获组 / 上面的识别器更具体。
func extractKeyValues(f map[string]interface{}, msg string) {
	if f == nil || !strings.Contains(msg, "=") {
		return
	}
	for _, m := range reKV.FindAllStringSubmatch(msg, 64) {
		target, ok := kvAlias[strings.ToLower(m[1])]
		if !ok {
			continue
		}
		v := m[3]
		if v == "" {
			v = m[2]
		}
		setField(f, target, v)
	}
}

// setField 按「标准字段」写入；src_ip 允许覆盖连接地址（连接地址始终留在 device_ip）。
func setField(f map[string]interface{}, key, val string) {
	if f == nil || key == "" || val == "" {
		return
	}
	key = NormalizeFieldKey(key)
	// 协议名统一大写：Cisco 写 "tcp"、华为写 "6"、FortiGate 写 "TCP"，
	// 页面上按协议筛选时不统一大小写就会漏。
	if key == "proto" {
		val = strings.ToUpper(strings.TrimSpace(val))
	}
	if key == "src_ip" {
		if _, hasDev := f["device_ip"]; hasDev {
			f["src_ip"] = val
			return
		}
		if v, ok := f["src_ip"]; !ok || v == nil || v == "" {
			f["src_ip"] = val
		}
		return
	}
	if v, ok := f[key]; ok && v != nil && toStr(v) != "" {
		return
	}
	f[key] = val
}
