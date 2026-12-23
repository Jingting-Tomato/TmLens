package logparse

// 网络设备的「结构化字段」识别：键值对、中文标签、CSV 三种形态。
//
// 这一层和 recognize_net.go 的分工：
//   - recognize_net.go 用整行正则认 Cisco / 华为 / H3C / 锐捷这类固定句式；
//   - 本文件处理「字段名本身就写在日志里」的厂商：FortiGate、天融信、SonicWall 的
//     key=value，深信服 AF、华为 SESSION 的中文/英文「标签:值」，Palo Alto 的 CSV。
//
// 之所以不把这些键名直接塞进全局 kvAlias：`type=`、`level=`、`service=` 在应用日志里
// 太常见（一条 nginx 错误就能带 type=error），全局放开会把普通应用日志的字段表塞满。
// 这里按厂商签名命中才启用对应的一套别名，既不误伤，也能覆盖现场设备。

import (
	"regexp"
	"strings"
)

// ---------- 厂商键值别名 ----------

// netKVAlias 只在这些厂商的日志上生效（由 netKVVendors 的签名判断）。
var netKVAlias = map[string]string{
	// 通用：FortiGate / 天融信 / SonicWall / 华为 / Juniper 里写法一致的键
	"srcip": "src_ip", "src_ip": "src_ip", "src": "src_ip", "sip": "src_ip",
	"dstip": "dst_ip", "dst_ip": "dst_ip", "dst": "dst_ip", "dip": "dst_ip",
	"srcport": "src_port", "src_port": "src_port", "sport": "src_port", "spt": "src_port",
	"dstport": "dst_port", "dst_port": "dst_port", "dport": "dst_port", "dpt": "dst_port",
	"proto": "proto", "protocol": "proto", "protocol-id": "proto",
	"action": "action", "user": "user", "username": "user",
	"app": "app", "application": "app", "appname": "app",
	"service": "service", "service-name": "service",
	"sessionid": "session_id", "session-id-32": "session_id", "n": "session_id",
	"duration": "dur", "elapsed-time": "dur",
	"msg": "detail", "logdesc": "detail", "threat": "threat",
	"virus": "threat", "attack": "threat", "webfilter": "threat",
	"threat_type": "threat", "attack_type": "threat", "signname": "threat",
	"priority": "severity_raw", "severity": "severity_raw", "level": "severity_raw",
	"subtype": "log_subtype", "type": "log_type", "logid": "log_id", "c": "log_id",
	"policy_id": "policy_id", "policyid": "policy_id", "rule_id": "policy_id",
	"policyname": "policy", "policy-name": "policy", "rule-name": "policy",
	"device_id": "device_name", "devname": "device_name",
	"srccountry": "src_country", "dstcountry": "dst_country",

	// FortiGate 专有
	"srcintf": "src_intf", "dstintf": "dst_intf",
	"srcintfrole": "src_intf_role", "dstintfrole": "dst_intf_role",
	"policytype": "policy_type", "appcat": "app_category", "apprisk": "app_risk",
	"devid": "serial", "vd": "vsys", "group": "group",
	"sentbyte": "bytes_out", "rcvdbyte": "bytes_in",
	"sentpkt": "pkts_out", "rcvdpkt": "pkts_in", "utmaction": "utm_action",
	"crlevel": "severity_raw", "tranip": "nat_ip", "tranport": "nat_port", "trandisp": "nat_type",

	// SonicWall 专有
	"srcif": "src_intf", "dstif": "dst_intf", "pri": "device_level",

	// 华为 USG 的 POLICY/IPS 日志（带连字符）
	"source-ip": "src_ip", "destination-ip": "dst_ip",
	"source-port": "src_port", "destination-port": "dst_port",
	"source-zone": "src_zone", "destination-zone": "dst_zone",
	"sign-id": "threat_id", "profile": "policy",

	// Juniper SRX 结构化日志
	"source-address": "src_ip", "destination-address": "dst_ip",
	"nat-source-address": "nat_src_ip", "nat-destination-address": "nat_dst_ip",
	"nat-source-port": "nat_src_port", "nat-destination-port": "nat_dst_port",
	"source-zone-name": "src_zone", "destination-zone-name": "dst_zone",
	"packets-from-client": "pkts_out", "bytes-from-client": "bytes_out",
	"packets-from-server": "pkts_in", "bytes-from-server": "bytes_in",
}

// netKVSignatures 厂商签名：命中任意一条才启用 netKVAlias。
// 用 logid=/SRC_IP=/id=firewall 这类不会出现在应用日志里的字面量。
var netKVSignatures = []string{
	"logid=", "devname=", "srcintf=", "dstintf=", // FortiGate
	"src_ip=", "dst_ip=", "threat_type=", // 天融信
	"id=firewall", "sn=", // SonicWall（sn 太泛，另配 id=firewall）
	"source-address=", "destination-address=", "RT_FLOW", // Juniper
	"source-zone=", "destination-zone=", "signname=", // 华为
}

// chineseLabelAlias 中文标签（深信服 AF、部分国产设备）。
var chineseLabelAlias = map[string]string{
	"源ip": "src_ip", "源地址": "src_ip", "源ip地址": "src_ip",
	"目的ip": "dst_ip", "目的地址": "dst_ip", "目的ip地址": "dst_ip",
	"源端口": "src_port", "目的端口": "dst_port",
	"协议": "proto", "应用协议": "app",
	"动作": "action", "系统动作": "action", "处理动作": "action",
	"策略名称": "policy", "策略名": "policy", "规则名称": "policy", "规则id": "policy_id",
	"日志类型": "log_type", "攻击类型": "threat", "威胁类型": "threat", "攻击名称": "threat",
	"漏洞名称": "threat", "严重等级": "severity_raw", "严重级别": "severity_raw",
	"用户名": "user", "用户": "user", "所属系统": "vsys", "虚拟系统": "vsys",
	"url": "url", "攻击方向": "direction", "会话id": "session_id",
}

// englishLabelAlias 英文大写标签（华为 USG 的 SESSION 日志：SRC IP / DST IP / ACTION）。
var englishLabelAlias = map[string]string{
	"src ip": "src_ip", "source ip": "src_ip", "src address": "src_ip",
	"dst ip": "dst_ip", "destination ip": "dst_ip", "dst address": "dst_ip",
	"src port": "src_port", "source port": "src_port",
	"dst port": "dst_port", "destination port": "dst_port",
	"protocol": "proto", "protocal": "proto", // 华为文档里有 protocal 的笔误版本
	"policy name": "policy", "rule name": "policy",
	"action": "action", "direction": "direction",
	"user": "user", "user name": "user", "username": "user",
	"application": "app", "sign name": "threat", "severity": "severity_raw",
	"session id": "session_id", "source zone": "src_zone", "destination zone": "dst_zone",
}

// extractNetVendorFields 在通用 key=value 之后补厂商结构化字段。
func extractNetVendorFields(f map[string]interface{}, msg string) {
	if f == nil || msg == "" {
		return
	}
	// 1) 标签式：中文/英文「标签: 值」，深信服与华为 SESSION 都是这个形态
	extractLabelPairs(f, msg)
	// 2) 厂商键值：只在命中厂商签名时启用对应别名
	extractVendorKV(f, msg)
	// 3) Palo Alto 的 CSV：没有键名，只能按列位置取
	extractPANOSCSV(f, msg)
}

// ---------- 标签式 ----------

// 标签式日志按分隔符切开逐段解析，而不是一条大正则扫全文：
// 大正则的「标签」段会把上一段的尾巴一起吃进去（"sfos-x86_64 fwlog: 所属系统:public"
// 会把「所属系统」当值吞掉），现场报文一多就少字段。
var labelSplit = regexp.MustCompile(`[,;；、]`)

func extractLabelPairs(f map[string]interface{}, msg string) {
	type kvPair struct{ k, v string }
	pairs := make([]kvPair, 0, 12)
	for _, frag := range labelSplit.Split(msg, 48) {
		frag = strings.TrimSpace(frag)
		if frag == "" {
			continue
		}
		// 华为 SESSION 的正文以 "[2024-10-09 14:23:45] POLICY NAME: default" 开头
		if i := strings.LastIndex(frag, "]"); i >= 0 {
			frag = strings.TrimSpace(frag[i+1:])
		}
		frag = strings.Trim(frag, "(（ ")
		i := strings.IndexAny(frag, ":：")
		if i <= 0 || i >= len(frag)-1 {
			continue
		}
		key := normLabel(frag[:i])
		val := strings.Trim(strings.TrimSpace(frag[i+1:]), "\"() （）")
		if key == "" || val == "" {
			continue
		}
		if lookupLabel(key) == "" {
			continue
		}
		pairs = append(pairs, kvPair{key, val})
	}
	// 至少 3 个已知标签才当成结构化日志，避免把普通句子的冒号当字段
	if len(pairs) < 3 {
		return
	}
	for _, p := range pairs {
		target := lookupLabel(p.k)
		switch target {
		case "action":
			// 「ACTION: PERMIT」是设备给出的最终处置，比报文头里的类型更权威
			f["action"] = netActionText(p.v)
		case "proto":
			f["proto"] = protoLabel(p.v)
		case "severity_raw":
			setField(f, "severity_raw", p.v)
		default:
			setField(f, target, p.v)
		}
	}
	if t := reLabelTime.FindStringSubmatch(msg); t != nil {
		setField(f, "event_time", strings.TrimSpace(t[1]))
	}
}

func lookupLabel(key string) string {
	if v, ok := englishLabelAlias[key]; ok {
		return v
	}
	if v, ok := chineseLabelAlias[key]; ok {
		return v
	}
	return ""
}

func normLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", " ")
	return strings.Join(strings.Fields(s), " ")
}

var reLabelTime = regexp.MustCompile(`\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})\]`)

// netActionText 把「拒绝 / Drop / blocked / close」这类动作词归一成标准动作。
// 认不出来的保留原值（例如 ssh 的 accepted/failed），不要瞎改。
func netActionText(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	v = strings.Trim(v, `"'`)
	switch v {
	case "deny", "denied", "drop", "dropped", "block", "blocked", "reject", "rejected",
		"refuse", "refused", "discard", "discarded", "拦截", "拒绝", "阻断", "丢弃", "丢弃包":
		return "deny"
	case "permit", "permitted", "allow", "allowed", "accept", "accepted", "pass", "passed",
		"放行", "允许", "通过", "接受":
		return "permit"
	case "close", "closed", "end", "ended", "teardown":
		return "session_deleted"
	case "start", "started", "create", "created", "session created":
		return "session_created"
	}
	return v
}

// protoLabel 处理「6( TCP )」「TCP」「udp」这类写法。
func protoLabel(raw string) string {
	v := strings.TrimSpace(raw)
	if i := strings.IndexAny(v, "(（"); i > 0 {
		inner := strings.Trim(strings.TrimSpace(v[i:]), "(（)） ")
		if inner != "" {
			return protoName(inner)
		}
		v = strings.TrimSpace(v[:i])
	}
	return protoName(v)
}

// ---------- 厂商键值 ----------

func extractVendorKV(f map[string]interface{}, msg string) {
	if !hasNetKVSignature(msg) {
		return
	}
	for _, m := range reKV.FindAllStringSubmatch(msg, 64) {
		target, ok := netKVAlias[strings.ToLower(m[1])]
		if !ok {
			continue
		}
		v := strings.TrimSpace(m[3])
		if v == "" {
			v = strings.TrimSpace(m[2])
		}
		v = strings.Trim(v, `"`)
		if v == "" {
			continue
		}
		switch target {
		case "action", "utm_action":
			// 设备自己给的 action 是最终处置，覆盖通用键值层先填进来的原值
			f[target] = netActionText(v)
		case "proto":
			f["proto"] = protoName(v)
		case "src_ip", "dst_ip":
			// SonicWall 写成 src=10.0.0.5:5432:X1，端口和接口都在同一段里
			if ip, port, iface := splitIPPortIface(v); ip != "" {
				f[target] = ip
				if target == "src_ip" {
					if port != "" {
						setField(f, "src_port", port)
					}
					if iface != "" {
						setField(f, "src_intf", iface)
					}
				} else {
					if port != "" {
						setField(f, "dst_port", port)
					}
					if iface != "" {
						setField(f, "dst_intf", iface)
					}
				}
				continue
			}
			f[target] = v
		default:
			setField(f, target, v)
		}
	}
	actionFromDetail(f)
}

// actionFromDetail 有些设备把动作写在 msg 里（SonicWall 的 "Connection Closed"），
// 只在没有 action 字段时补，避免盖掉 action= 的明确取值。
func actionFromDetail(f map[string]interface{}) {
	if fieldText(f, "action") != "" {
		return
	}
	d := strings.ToLower(fieldText(f, "detail"))
	switch {
	case strings.Contains(d, "connection closed"), strings.Contains(d, "connection ended"):
		setField(f, "action", "session_deleted")
	case strings.Contains(d, "connection opened"), strings.Contains(d, "connection started"):
		setField(f, "action", "session_created")
	case strings.Contains(d, "connection denied"), strings.Contains(d, "connection dropped"):
		setField(f, "action", "deny")
	case strings.Contains(d, "connection allowed"), strings.Contains(d, "connection permitted"):
		setField(f, "action", "permit")
	}
}

func hasNetKVSignature(msg string) bool {
	low := strings.ToLower(msg)
	for _, sig := range netKVSignatures {
		if strings.Contains(low, sig) {
			return true
		}
	}
	return false
}

// splitIPPortIface 拆 10.0.0.5:5432:X1 / 1.2.3.4:1234 / [2001:db8::1]:443 三种写法。
func splitIPPortIface(v string) (ip, port, iface string) {
	if strings.HasPrefix(v, "[") {
		if i := strings.Index(v, "]"); i > 0 {
			ip = v[1:i]
			rest := strings.TrimPrefix(v[i+1:], ":")
			parts := strings.SplitN(rest, ":", 2)
			if len(parts) > 0 && isDigits(parts[0]) {
				port = parts[0]
			}
			if len(parts) == 2 {
				iface = parts[1]
			}
			return
		}
	}
	parts := strings.Split(v, ":")
	if len(parts) < 2 || !isDigits(parts[1]) {
		return "", "", ""
	}
	ip, port = parts[0], parts[1]
	if len(parts) > 2 {
		iface = parts[2]
	}
	return
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// ---------- Palo Alto PAN-OS CSV ----------

// PAN-OS 的字段顺序由官方 Syslog Integration Tech Note 固定：
//
//	0 FUTURE_USE | 1 Receive Time | 2 Serial | 3 Type | 4 Subtype | 5-6 FUTURE_USE
//	7 Source | 8 Destination | 9 NAT Source | 10 NAT Destination | 11 Rule
//	12 Source User | 13 Destination User | 14 Application | 15 Virtual System
//	16 Source Zone | 17 Destination Zone | 18 Inbound If | 19 Outbound If | 20 Log Profile
//	21 FUTURE_USE | 22 Session ID | 23 Repeat Count | 24 Source Port | 25 Destination Port
//	26 NAT Source Port | 27 NAT Destination Port | 28 Flags | 29 Protocol | 30 Action
//	31 Bytes | …
func extractPANOSCSV(f map[string]interface{}, msg string) {
	if !strings.HasPrefix(msg, "1,") || strings.Count(msg, ",") < 20 {
		return
	}
	cols := splitCSV(msg)
	if len(cols) < 25 {
		return
	}
	pick := func(i int) string {
		if i >= 0 && i < len(cols) {
			return strings.TrimSpace(cols[i])
		}
		return ""
	}
	// PAN-OS 的列序在不同版本间会多出 FUTURE_USE 列，硬编码列号必然漂。
	// 但「源 IP 与目的 IP 相邻」是稳定的：从第 6 列起找第一对相邻的 IPv4。
	si := -1
	for i := 6; i < len(cols)-1 && i < 12; i++ {
		if isIPv4(pick(i)) && isIPv4(pick(i + 1)) {
			si = i
			break
		}
	}
	if si < 0 {
		return
	}
	setField(f, "log_type", strings.ToLower(pick(3)))
	setField(f, "log_subtype", strings.ToLower(pick(4)))
	setField(f, "src_ip", pick(si))
	setField(f, "dst_ip", pick(si+1))
	// NAT 列在未转换时是 0.0.0.0，不能当地址写进字段（否则详情里冒出「NAT 后 0.0.0.0」）。
	if isUsableIPv4(pick(si + 2)) {
		setField(f, "nat_src_ip", pick(si+2))
	}
	if isUsableIPv4(pick(si + 3)) {
		setField(f, "nat_dst_ip", pick(si+3))
	}
	// CSV 里的字符串列可能带双引号（威胁名、规则名、用户名），写进字段前统一去掉。
	q := func(i int) string { return strings.TrimSpace(strings.Trim(pick(i), `"`)) }
	setField(f, "policy", q(si+4))
	setField(f, "user", q(si+5))
	setField(f, "app", q(si+7))
	setField(f, "vsys", q(si+8))
	setField(f, "src_zone", q(si+9))
	setField(f, "dst_zone", q(si+10))
	setField(f, "src_intf", q(si+11))
	setField(f, "dst_intf", q(si+12))
	// PAN-OS 9 与 10+ 在源 IP 之前差一列（Generate Time），后面的列整体挪一位。
	// 用「源 IP 之后第 15 列是不是会话号」判断当前是哪一种，两种都能对上。
	shift := 15
	if !isDigits(pick(si + shift)) {
		shift = 14
	}
	setField(f, "session_id", pick(si+shift))
	setField(f, "src_port", pick(si+shift+2))
	setField(f, "dst_port", pick(si+shift+3))
	if fieldText(f, "nat_src_ip") != "" {
		setField(f, "nat_src_port", pick(si+shift+4))
	}
	if fieldText(f, "nat_dst_ip") != "" {
		setField(f, "nat_dst_port", pick(si+shift+5))
	}
	setField(f, "proto", strings.ToUpper(protoName(pick(si+shift+7))))
	// traffic 日志按 subtype 区分会话开始/结束；deny/drop 才是策略拒绝。
	action := netActionText(pick(si + shift + 8))
	switch strings.ToLower(pick(4)) {
	case "start":
		action = "session_created"
	case "end":
		action = "session_deleted"
	}
	setField(f, "action", action)
	if strings.ToLower(pick(3)) == "threat" {
		// threat 日志在 action 之后是「威胁名, 威胁类别, 严重度, 方向」，
		// 这段是威胁日志独有的，traffic 日志同样的位置是字节数。
		setField(f, "threat", q(si+shift+9))
		setField(f, "threat_category", q(si+shift+10))
		setField(f, "severity_raw", q(si+shift+11))
		if d := q(si + shift + 12); d != "" {
			setField(f, "direction", d)
		}
	} else if v := pick(si + shift + 9); v != "" {
		setField(f, "bytes", v)
	}
}

// isUsableIPv4 区分「真地址」与设备填的占位 0.0.0.0。
func isUsableIPv4(s string) bool {
	if !isIPv4(s) {
		return false
	}
	return strings.TrimSpace(s) != "0.0.0.0"
}

func isIPv4(s string) bool {
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if !isDigits(p) || len(p) > 3 {
			return false
		}
	}
	return true
}

// splitCSV 按逗号切分，尊重双引号（PAN-OS 的用户名、规则名里可能带逗号）。
func splitCSV(s string) []string {
	out := make([]string, 0, 64)
	var b strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			if inQuote && i+1 < len(s) && s[i+1] == '"' {
				b.WriteByte('"')
				i++
				continue
			}
			inQuote = !inQuote
		case c == ',' && !inQuote:
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	out = append(out, b.String())
	return out
}
