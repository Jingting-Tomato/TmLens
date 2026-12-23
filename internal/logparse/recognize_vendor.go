package logparse

// 厂商侧的两类「非标准」字段写法：
//
//  1. H3C / 华为 Comware 的报文头：`%%10 VsysId:1 session/6/SESSION_IPV4_FLOW:`
//     给出日志源版本、虚拟系统、模块、模块内级别和报文类型；
//  2. 同一族设备的「带索引的 k=v」：`Protocol(1001)=UDP;SrcIPAddr(1003)=10.0.0.1;`
//     键名后面跟一个括号编号，标准 k=v 的 `\bkey=` 匹配不到它 —— 之前这类日志
//     只剩一个「正文里第一个 IP」当来源，其余字段全丢，摘要也拼不出来。
//
// 这里只把已知键归一成标准字段，未收录的键不塞进字段表（和 extractKeyValues 同口径）。

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

var (
	// %%10 VsysId:1 session/6/SESSION_IPV4_FLOW: / %%01SEC/4/POLICY_DENY(l):
	reH3CHeader = regexp.MustCompile(`%%(\d{1,2})\s*(?:VsysId:(\d+)\s+)?([A-Za-z][A-Za-z0-9_]*)/(\d)/([A-Za-z][A-Za-z0-9_]*)(?:\([^)]*\))?\s*:`)
	// Protocol(1001)=UDP;SrcIPAddr(1003)=10.208.223.103;
	reIndexedKV = regexp.MustCompile(`([A-Za-z][A-Za-z0-9_]*)(?:\((\d+)\))=("[^"]*"|[^;]*)`)
)

// indexedKVAlias：H3C / 华为 Comware session、SECLOG 等模块的常见键 → 标准字段。
// 只认列出来的键；新设备的键名先在这里补一行，判定规则与摘要模板都不用改。
var indexedKVAlias = map[string]string{
	"srcipaddr": "src_ip", "srcip": "src_ip", "srcipv6addr": "src_ip",
	"srcport": "src_port",
	"dstipaddr": "dst_ip", "dstip": "dst_ip", "dstipv6addr": "dst_ip",
	"dstport": "dst_port",
	"natsrcipaddr": "nat_src_ip", "natsrcip": "nat_src_ip",
	"natsrcport": "nat_src_port",
	"natdstipaddr": "nat_dst_ip", "natdstip": "nat_dst_ip",
	"natdstport": "nat_dst_port",
	"protocol":   "proto", "protocolname": "proto",
	"application": "app_proto", "appname": "app_proto", "app": "app_proto",
	"category":     "app_category",
	"initpktcount": "init_pkts", "initbytecount": "init_bytes",
	"rplypktcount": "reply_pkts", "rplybytecount": "reply_bytes",
	"event":        "session_action",
	"begintime_e":  "begin_time", "endtime_e": "end_time",
	"rcvvpninstance": "recv_vpn", "sndvpninstance": "send_vpn",
	"vsysid": "vsys", "vlanid": "vlan", "vni": "vni",
	"ifname": "iface", "interface": "iface", "interfaceindex": "iface",
}

// protoNames：设备只给数字时补上协议名，不然摘要里会写「会话建立，6」。
var protoNames = map[string]string{
	"1": "ICMP", "2": "IGMP", "4": "IPIP", "6": "TCP", "17": "UDP",
	"41": "IPv6", "47": "GRE", "50": "ESP", "51": "AH", "58": "ICMPv6",
	"89": "OSPF", "103": "PIM", "112": "VRRP", "132": "SCTP",
}

// extractVendorFields 从原文里补厂商侧的字段。放在标准 k=v 之后：
// 更具体的写法（JSON、规则捕获组）已经在字段里，setField 也不会覆盖它们。
func extractVendorFields(e *store.LogEntry) {
	if e == nil {
		return
	}
	msg := e.Message
	if msg == "" {
		msg = e.Raw
	}
	extractH3CHeader(e.Fields, msg)
	extractIndexedKeyValues(e.Fields, msg)
	// 交换机 / 防火墙的键值、标签、CSV 三种结构化写法（FortiGate、华为 USG、
	// 深信服、天融信、SonicWall、Palo Alto、Juniper）。
	extractNetVendorFields(e.Fields, msg)
	// 放在所有识别之后：不管 NAT 前后字段是「名字(编号)=值」来的、还是结构化 JSON 来的，
	// 字段齐了就能拼出「NAT 前 → NAT 后」这句话。
	buildNATText(e.Fields)
}

func extractH3CHeader(f map[string]interface{}, msg string) {
	if !strings.Contains(msg, "%%") {
		return
	}
	m := reH3CHeader.FindStringSubmatch(msg)
	if m == nil {
		return
	}
	setField(f, "log_source", m[1])
	if m[2] != "" {
		setField(f, "vsys", m[2])
	}
	setField(f, "module", m[3])
	setField(f, "device_level", m[4])
	setField(f, "log_type", m[5])
}

func extractIndexedKeyValues(f map[string]interface{}, msg string) {
	if f == nil || !strings.Contains(msg, ")=") {
		return
	}
	for _, m := range reIndexedKV.FindAllStringSubmatch(msg, 48) {
		key := strings.ToLower(m[1])
		val := strings.TrimSpace(strings.Trim(strings.TrimSpace(m[3]), `"`))
		if val == "" || val == "-" || val == "--" {
			continue
		}
		target, ok := indexedKVAlias[key]
		if !ok {
			continue
		}
		switch target {
		case "session_action":
			// "(8)Session created" → session_created
			if s := sessionActionText(val); s != "" {
				setField(f, "session_action", s)
			}
		case "proto":
			setField(f, "proto", protoName(val))
		case "begin_time", "end_time":
			// BeginTime_e 是 MMddYYYYHHmmss（12082026161130），原样展示没人读得懂
			if s := h3cCompactTime(val); s != "" {
				setField(f, target, s)
			}
		default:
			setField(f, target, val)
		}
	}
}

// sessionActionText 把 H3C 的 "(8)Session created" 归一成 session_created。
func sessionActionText(v string) string {
	if strings.HasPrefix(v, "(") {
		if i := strings.IndexByte(v, ')'); i > 0 {
			v = v[i+1:]
		}
	}
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.NewReplacer(" ", "_", "-", "_", "/", "_").Replace(v)
	return strings.Trim(v, "_")
}

func protoName(v string) string {
	if n, err := strconv.Atoi(v); err == nil {
		if s, ok := protoNames[strconv.Itoa(n)]; ok {
			return s
		}
	}
	return v
}

// h3cCompactTime 把 12082026161130 解成 2026-12-08 16:11:30；不是这个长度就原样返回。
func h3cCompactTime(v string) string {
	if len(v) != 14 {
		return v
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return v
		}
	}
	return v[4:8] + "-" + v[0:2] + "-" + v[2:4] + " " + v[8:10] + ":" + v[10:12] + ":" + v[12:14]
}

// buildNATText 把 NAT 前后地址写成一句人读的话。
// H3C / 华为 Comware 的 SESSION 报文无论有没有转换都会带 NatSrc/NatDst 两对字段
// （没转换时就是把原地址抄一遍），所以这里分两种说法：
//   - 真转换：NAT 前 源地址 a，源端口 b → NAT 后 源地址 c，源端口 d
//   - 没转换：NAT 前后地址一致（未转换）——别让人觉得「NAT 后 = 原地址」是转换结果
func buildNATText(f map[string]interface{}) {
	if f == nil {
		return
	}
	srcIP, srcPort := fieldText(f, "src_ip"), fieldText(f, "src_port")
	dstIP, dstPort := fieldText(f, "dst_ip"), fieldText(f, "dst_port")
	natIP, natPort := fieldText(f, "nat_src_ip"), fieldText(f, "nat_src_port")
	natDstIP, natDstPort := fieldText(f, "nat_dst_ip"), fieldText(f, "nat_dst_port")
	// 设备未做 NAT 时习惯把该列填 0.0.0.0 / 0，这不是真地址：当成空，别写「NAT 后 0.0.0.0」。
	if zeroIP(natIP) {
		natIP, natPort = "", ""
	}
	if zeroIP(natDstIP) {
		natDstIP, natDstPort = "", ""
	}
	if natIP == "" && natDstIP == "" {
		return
	}
	srcChanged := natIP != "" && (natIP != srcIP || natPort != srcPort)
	dstChanged := natDstIP != "" && (natDstIP != dstIP || natDstPort != dstPort)
	if !srcChanged && !dstChanged {
		f["nat"] = "NAT 前后地址一致（未转换）"
		return
	}
	var parts []string
	if srcChanged {
		parts = append(parts, "NAT 前"+fromIP(srcIP, srcPort)+" → NAT 后"+fromIP(natIP, natPort))
	}
	if dstChanged {
		parts = append(parts, "NAT 前"+toAddr(dstIP, dstPort)+" → NAT 后"+toAddr(natDstIP, natDstPort))
	}
	f["nat"] = strings.Join(parts, "；")
}

// zeroIP 判定「没做过 NAT」的占位地址。
// Palo Alto / SonicWall / 部分国产设备在未转换时把 NAT 列填 0.0.0.0 或 0，
// 直接当字段用会在详情里出现「NAT 后 源地址：0.0.0.0」这种噪声。
func zeroIP(s string) bool {
	s = strings.TrimSpace(s)
	return s == "0.0.0.0" || s == "::" || s == "0" || s == "-"
}
