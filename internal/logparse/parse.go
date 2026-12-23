// Package logparse 把各种来源的原始日志归一化成统一的标准日志模型。
//
// 归一化目标（StandardLog）：
//
//	ts / hostname / source / category / severity / level / facility / app / event / message / fields / raw
//
// 处理顺序：结构化来源（JSON、Windows 事件、journald）→ syslog（RFC5424/3164）→ 纯文本兜底，
// 之后统一跑一遍识别规则（sshd / sudo / nginx / 内核 / Windows 安全事件）补全 category、event 与关键字段。
package logparse

import (
	"encoding/json"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

var severityByLevel = []string{"emergency", "alert", "critical", "error", "warning", "notice", "info", "debug"}

func levelToSeverity(l int) string {
	if l < 0 {
		l = 6
	}
	if l > 7 {
		l = 7
	}
	return severityByLevel[l]
}

func severityToLevel(s string) int {
	for i, v := range severityByLevel {
		if v == s {
			return i
		}
	}
	switch s {
	case "fatal", "panic":
		return 2
	case "warn":
		return 4
	default:
		return 6
	}
}

// SetDeviceIP 记录这条日志是从哪个地址收上来的（syslog 连接地址、API 推送来源）。
//
// 它和 src_ip 是两回事：设备经汇聚器转发时，连接地址是汇聚器或设备管理口，
// 而报文里写的 src_ip 才是真正的发起方。所以：
//   - device_ip 永远存连接地址，供排查「这条是谁转过来的」；
//   - src_ip 只在还没有更具体来源时才拿连接地址顶上。
//
// 解析规则随后可以把 src_ip 覆盖成报文里的真实来源（见 applyLibrary）。
func SetDeviceIP(f map[string]interface{}, ip string) {
	if ip == "" {
		return
	}
	f["device_ip"] = ip
	if v, ok := f["src_ip"]; !ok || v == nil || v == "" {
		f["src_ip"] = ip
	}
}

// 用途标签。与 Category 正交：Category 回答「这条日志属于哪个技术域」，
// 标签回答「这条日志要不要留痕、要不要当安全事件看」，一条日志可以两者都有。
//
// 刻意没有「告警」标签：告警是 alert_rules 按窗口计数与冷却判定出来的结果，
// 不是日志的种类。在解析期贴「告警」只会造出第二套互不相干的告警定义。
const (
	TagAudit    = "audit"    // 留痕可追溯：有人操作意图的动作（sudo、登录、账号与策略变更）
	TagSecurity = "security" // 安全关注：认证失败、策略拒绝、攻击检测
)

// eventTags 给内置规则兜底用途标签：这些规则写死在代码里，没有规则库里的
// 可编辑标签字段，只能按事件名补。
//
// 边界很关键：audit 只给「有主体意图的操作」。pam_unix session opened/closed
// 这种机制心跳（每个 cron 任务都刷一条，线上 24 小时 4000 多条）绝不能打，
// 否则审计视图第一天就被噪音淹掉，等于没有。
var eventTags = map[string]string{
	"sudo.command":          TagAudit,
	"user.created":          TagAudit + "," + TagSecurity,
	"user.password_changed": TagAudit + "," + TagSecurity,
	"ssh.login_success":     TagAudit + "," + TagSecurity,
	"ssh.login_failed":      TagSecurity,
	"ssh.invalid_user":      TagSecurity,
	"selinux.denied":        TagSecurity,
	// Windows 安全日志本身就是审计留痕的主干
	"win.login_success":      TagAudit + "," + TagSecurity,
	"win.login_failed":       TagSecurity,
	"win.logoff":             TagAudit,
	"win.explicit_logon":     TagAudit + "," + TagSecurity,
	"win.special_privileges": TagAudit + "," + TagSecurity,
	"win.process_created":    TagAudit,
	"win.user_created":       TagAudit + "," + TagSecurity,
	"win.user_deleted":       TagAudit + "," + TagSecurity,
	"win.group_member_added": TagAudit + "," + TagSecurity,
	"win.account_locked":     TagAudit + "," + TagSecurity,
	"win.audit_log_cleared":  TagAudit + "," + TagSecurity,
	"win.service_installed":  TagAudit,
}

// fillTags 给还没有标签的日志按事件名补兜底值。
// 规则库里显式声明过的标签优先，这里不覆盖。
func fillTags(e *store.LogEntry) {
	if e == nil || e.Event == "" {
		return
	}
	if s, _ := e.Fields["tags"].(string); s != "" {
		return
	}
	// 这条由规则库里的内置条目接管：标签以条目为准，用户清空后不该被补回来。
	if _, ok := e.Fields["internal_rule"]; ok {
		return
	}
	if tags, ok := eventTags[e.Event]; ok {
		e.Fields["tags"] = tags
	}
}

// ParseLine 解析单行原始日志。hostname/source 由 Agent 上报时带入。
// ParseLine 解析一条日志。srcIP 可选：syslog 通道在解析阶段就能拿到真实源 IP，
// 提前写进 fields 后，按日志源定向生效的解析规则才能在同一次解析里匹配到设备。
func ParseLine(line, hostname, source string, srcIP ...string) *store.LogEntry {
	line = strings.TrimRight(line, "\r\n")
	// 先把非法 UTF-8 换成 U+FFFD：设备编码配错时网上来的是 GBK 字节，
	// 若原样带着这些字节走完解析链，最终会被 PostgreSQL 拒绝，整批日志丢失。
	// 换成替换符后仍能入库，乱码可见反而便于定位是哪台设备的编码没配。
	line = strings.ToValidUTF8(line, "\uFFFD")
	e := &store.LogEntry{
		TS:       time.Now(),
		Hostname: hostname,
		Source:   source,
		Severity: "info",
		Level:    6,
		Raw:      line,
		Fields:   map[string]interface{}{},
	}
	if len(srcIP) > 0 && strings.TrimSpace(srcIP[0]) != "" {
		SetDeviceIP(e.Fields, strings.TrimSpace(srcIP[0]))
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil
	}
	// 采集器导出的原文带 device_ip / src_msg 外壳，先脱壳再解析；
	// 壳里的设备地址比「谁导入的」更接近真实来源，写进 device_ip 用于资产归属。
	if inner, dip := unwrapCollectorDump(trimmed); dip != "" {
		trimmed = inner
		if _, has := e.Fields["device_ip"]; !has {
			SetDeviceIP(e.Fields, dip)
		}
		if trimmed == "" {
			return nil
		}
	}

	switch {
	case strings.HasPrefix(trimmed, "{"):
		if parseJSON(trimmed, e) {
			break
		}
		fallthrough
	default:
		if !parseSyslog(trimmed, e) {
			e.Message = trimmed
		}
		// 只在 syslog / 纯文本路径上做，避免动到 JSON 里应用自己写的时间串。
		absorbInnerTime(e)
		// syslog 载荷里嵌 JSON（火绒 HRESS 等安全设备）：把字段展开出来，
		// 让「日志是什么」能由原始日志自带的字段决定，而不是靠来源或关键词猜。
		absorbJSONPayload(e)
	}

	// 应用经 rsyslog / imfile 转发时，外层一条 syslog、内层正文又带一层自己的
	// 时间前缀（"2026/12/05 06:07:40 消息"）。内层时间更接近事件发生时刻，
	// 用它替换外层接收时间，正文也不该再带着这个前缀。
	// （已在上面的 syslog 分支里处理）

	// 字段识别 → 字段判定：先认出原文里有什么字段，再由字段条件决定事件与摘要。
	// 这一步不看厂商、不看整行措辞，只认字段；换设备只需补识别器。
	extractFields(e)
	// 规则库里被改写过的正则优先：命中就由它定事件、字段、等级与摘要，
	// 后面的字段判定和内置归类都跳过——否则用户改了正则却看不到效果。
	if !applyOverrides(e) {
		applyFieldRules(e)
		classify(e)
	}
	// 用途标签跟着日志走，否则规则上写了也白写（又一个只展示不生效的字段）：
	// 规则库命中的标签在上一步写入，内置规则按事件名兜底。
	fillTags(e)
	// 风险等级必须放在标签之后：安全标签的兜底要用到 tags。
	// 它和 severity/level 是两套刻度，见 risk.go 的说明。
	e.Risk = DecideRisk(e)
	// 规则库里显式指定的业务等级优先：同一类 syslog 可以把审计(2)和告警(5)
	// 分成两条规则，各自给出等级，而不是被事件表统一推导成一个值。
	if v, ok := e.Fields["risk_rule"]; ok {
		if n := toInt(v); n >= 0 && n <= 7 {
			e.Risk = int(n)
		}
	}
	// 每条日志都留下解析依据，详情里能看到来自内置规则、规则库还是结构化/关键词兜底。
	if e.Fields["parser_rule"] == nil {
		e.Fields["parser"] = "fallback"
		e.Fields["parser_rule"] = "结构化 / 关键词兜底"
	}
	if e.Message == "" {
		e.Message = trimmed
	}
	if e.Category == "" {
		e.Category = "unknown"
	}
	// 安全日志默认参与安全判定：内置解析、字段判定、Windows 事件、关键词兜底归出来的安全日志
	// 没有规则库开关可点，统一补 sec_on；规则库显式关掉的那条（parser 是规则 key）不动。
	// 注意别按 category 一刀切：pam/logind 的会话开闭是系统日志，归到 system 后自然不带这一档。
	if e.Category == "security" && e.Fields["sec_on"] == nil {
		if p := toStr(e.Fields["parser"]); p == "" || p == "fallback" ||
			strings.HasPrefix(p, "builtin:") || strings.HasPrefix(p, "field:") {
			e.Fields["sec_on"] = 1
		}
	}
	e.Level = severityToLevel(e.Severity)
	e.Summary = summarize(e)

	// 未来时间修正。RFC3164 报文不带时区，设备发的是本地时间：
	// 设备在 +08:00、服务器在 UTC 时，15:40 会被解析成 15:40Z，
	// 比当前时间晚 8 小时 —— 这类日志会一直落在查询窗口之外，
	// 等于从审计视图里凭空消失。宁可把时间拉回接收时刻，也要保证可见，
	// 原始时间与偏差留档，顺便可用于发现"设备时钟不准"。
	if now := time.Now(); e.TS.After(now.Add(2 * time.Minute)) {
		e.Fields["reported_ts"] = e.TS.Format(time.RFC3339)
		e.Fields["clock_skew_s"] = int64(e.TS.Sub(now).Seconds())
		e.TS = now
	}
	return e
}

// ---------- 结构化来源 ----------

func parseJSON(s string, e *store.LogEntry) bool {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return false
	}
	// journald: 键名全大写且带 __REALTIME_TIMESTAMP
	if v, ok := m["__REALTIME_TIMESTAMP"]; ok {
		if us := toInt(v); us > 0 {
			e.TS = time.UnixMicro(us)
		}
		e.Message = toStr(firstOf(m, "MESSAGE", "message"))
		e.App = toStr(firstOf(m, "SYSLOG_IDENTIFIER", "_COMM"))
		e.Facility = toStr(m["SYSLOG_FACILITY"])
		if p := toInt(m["PRIORITY"]); p >= 0 {
			e.Level = int(p)
			e.Severity = levelToSeverity(int(p))
		}
		if h := toStr(m["_HOSTNAME"]); h != "" && e.Hostname == "" {
			e.Hostname = h
		}
		if u := toStr(m["_SYSTEMD_UNIT"]); u != "" {
			e.Fields["unit"] = u
		}
		if pid := toStr(m["_PID"]); pid != "" {
			e.Fields["pid"] = pid
		}
		e.Fields["journald"] = true
		return true
	}

	// Windows 事件（PowerShell Get-WinEvent | ConvertTo-Json）
	if hasAny(m, "EventID", "Id") && hasAny(m, "ProviderName", "LogName", "LevelDisplayName", "RecordId") {
		e.TS = parseAnyTime(firstOf(m, "TimeCreated", "TimeGenerated", "Time"))
		e.App = toStr(m["ProviderName"])
		e.Fields["event_id"] = toStr(firstOf(m, "EventID", "Id"))
		e.Fields["log_name"] = toStr(m["LogName"])
		e.Fields["record_id"] = toStr(m["RecordId"])
		if mu := toStr(m["MachineName"]); mu != "" && e.Hostname == "" {
			e.Hostname = mu
		}
		e.Message = strings.TrimSpace(toStr(m["Message"]))
		if e.Message == "" {
			e.Message = toStr(firstOf(m, "MessageData", "Data"))
		}
		lv := toStr(firstOf(m, "LevelDisplayName", "Level"))
		switch strings.ToLower(lv) {
		case "critical", "错误", "严重":
			e.Severity = "critical"
		case "error", "1", "2":
			e.Severity = "error"
		case "warning", "3":
			e.Severity = "warning"
		case "information", "info", "4", "0":
			e.Severity = "info"
		case "verbose", "5":
			e.Severity = "debug"
		}
		e.Category = "system"
		return true
	}

	// 通用 JSON 日志（应用自打点）
	e.Message = toStr(firstOf(m, "message", "msg", "log", "event"))
	if e.Message == "" {
		e.Message = s
	}
	e.App = toStr(firstOf(m, "app", "service", "logger", "component"))
	if t := firstOf(m, "time", "timestamp", "ts", "@timestamp"); t != nil {
		e.TS = parseAnyTime(t)
	}
	if lv := strings.ToLower(toStr(firstOf(m, "level", "severity", "lvl"))); lv != "" {
		e.Severity = normalizeSeverity(lv)
	}
	for k, v := range m {
		switch strings.ToLower(k) {
		case "message", "msg", "log", "level", "severity", "time", "timestamp", "ts", "@timestamp":
			continue
		}
		// 现场 JSON key 千奇百怪，统一走字段别名字典归一到标准字段名。
		putMappedField(e.Fields, k, v, nil)
	}
	if e.Category == "" {
		e.Category = "app"
	}
	return true
}

// absorbJSONPayload 解析 syslog 载荷里的 JSON（火绒 HRESS 等终端安全设备）。
// 嵌套对象（火绒的 event）展开到顶层字段，这样「字段判定」规则能按原始字段
// 的取值决定日志类型 / 归类 / 等级，字段映射也能直接作用于这些字段。
func absorbJSONPayload(e *store.LogEntry) bool {
	msg := strings.TrimSpace(e.Message)
	if len(msg) < 2 || msg[0] != '{' {
		return false
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(msg), &m); err != nil {
		return false
	}
	// event_type 先落键：别名字典若把它改名，字段判定规则就找不到原始字段了。
	if et := toStr(firstOf(m, "event_type", "eventType", "eventtype")); et != "" {
		e.Fields["event_type"] = et
	}
	for k, v := range m {
		switch strings.ToLower(k) {
		case "message", "msg", "log", "level", "severity", "time", "timestamp", "ts", "@timestamp":
			continue
		}
		if nested, ok := v.(map[string]interface{}); ok {
			// 嵌套对象的字段全部展开，保留原始字段名（含 level 这类业务字段）。
			for nk, nv := range nested {
				putMappedField(e.Fields, nk, nv, nil)
			}
			continue
		}
		putMappedField(e.Fields, k, v, nil)
	}
	if et := toStr(e.Fields["event_type"]); et != "" {
		// 原值直接作为日志分析：是什么由日志自己带来的字段说了算。
		e.Event = et
		if e.Category == "" || e.Category == "app" || e.Category == "unknown" {
			if e.App == "HRESS" || toStr(m["center_version"]) != "" {
				e.Category = categoryFromHuoRongEvent(et)
			} else {
				e.Category = "app"
			}
		}
	}
	return true
}

// categoryFromHuoRongEvent 按火绒文档的 event_type 分大类：
// 19 类安全事件属安全日志，升级与漏洞修复属系统维护。
func categoryFromHuoRongEvent(et string) string {
	switch et {
	case "升级日志", "漏洞修复":
		return "system"
	default:
		return "security"
	}
}

func normalizeSeverity(s string) string {
	switch s {
	case "emerg", "emergency", "fatal", "panic", "crit", "critical":
		return "critical"
	case "err", "error":
		return "error"
	case "warn", "warning":
		return "warning"
	case "notice":
		return "notice"
	case "debug", "trace", "verbose":
		return "debug"
	default:
		return "info"
	}
}

// ---------- syslog ----------

var (
	reRFC5424 = regexp.MustCompile(`^<(\d{1,3})>(\d)\s+(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(.*)$`)
	reRFC3164 = regexp.MustCompile(`^(?:<(\d{1,3})>)?\s*([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{2}:\d{2}:\d{2})\s+(\S+)\s+([^:\[]+)(?:\[(\d+)\])?:\s?(.*)$`)
	// H3C Comware（华为 S/AR 同族）默认时间戳把年份放在时分秒之后：
	// "Dec 08 16:11:29 2026 H3C %%10 VsysId:1 session/6/…"。形状和 RFC3164 一样，
	// 不先认出来，年份会被当成主机名、正文被切掉一段，时间还会按收到年份重算。
	reRFC3164Year = regexp.MustCompile(`^(?:<(\d{1,3})>)?\s*([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{2}:\d{2}:\d{2})\s+(\d{4})\s+(\S+)\s+([^:\[]+)(?:\[(\d+)\])?:\s?(.*)$`)
	// 同一族设备带 %% 的报文头里还有 "VsysId:1" 这种冒号，按 "app:" 切会把
	// 正文切在 "1 session/…"，模块/报文类型全丢，所以单独认。
	reRFC3164YearH3C = regexp.MustCompile(`^(?:<(\d{1,3})>)?\s*([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{2}:\d{2}:\d{2})\s+(\d{4})\s+(\S+)\s+%%(\d{1,2})\s*(.*)$`)
	// 同一族设备关掉年份显示时就是标准 RFC3164，但 "VsysId:1" 仍会破切分
	reRFC3164H3C = regexp.MustCompile(`^(?:<(\d{1,3})>)?\s*([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{2}:\d{2}:\d{2})\s+(\S+)\s+%%(\d{1,2})\s*(.*)$`)
	reAppPfx  = regexp.MustCompile(`^([A-Za-z0-9_./-]+)(?:\[(\d+)\])?:\s(.*)$`)
	// Cisco IOS / ASA、锐捷的 syslog tag 本身就是 "%FACILITY-SEVERITY-MNEMONIC"。
	// RFC3164 的 tag 规则（[^:\[]+）会把它当应用名切走，正文只剩 "Deny tcp src …"，
	// 依赖 "%ASA-4-106023:" 前缀的厂商识别器与规则库就全部失配了。
	reSyslogMnemonicTag = regexp.MustCompile(`^%[A-Za-z0-9_]+-\d+-[A-Za-z0-9_]+$`)
	// rsyslog 高精度时间戳格式：2026-12-03T07:06:38.664125+00:00 host app[pid]: msg
	reISO = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\s+(\S+)\s+([^:\[]+)(?:\[(\d+)\])?:\s?(.*)$`)
	// 火绒 HRESS 等终端安全设备的 syslog：外层接收时间 + 优先级 + 中心 IP
	// + 内层 ISO 事件时间 + 主机名 + APP[PID]: JSON 载荷。内层时间自带冒号，
	// 通用 reISO 会把它误当 APP 前缀，实测 host=Kernel.Info、app=中心 IP、消息被截断。
	reDualTS = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\s+(\S+)\s+(\S+)\s+(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\s+(\S+)\s+([^:\[\s]+)(?:\[(\d+)\])?:\s?(.*)$`)
	reKV  = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_.-]*)=("([^"]*)"|[^,;\s]+)`)
	// 采集端「原始报文落盘」的包装：device_ip=8.8.8.6src_msg=<6> Dec 08 …
	// 现场排查时把采集器导出的原文直接导入系统很常见，包一层就整行进正文、啥也解析不出来。
	// 两段之间常夹着落盘用的控制字符（0x1e 记录分隔符），不能只认空白。
	reCollectorDump = regexp.MustCompile(`^device_ip=([0-9a-fA-F.:]+)[\s\x00-\x1f]*src_msg=(.*)$`)
	// Go 标准库 log 的默认前缀：2026/12/05 06:07:40 消息。
	// 走 syslog 转发过来时没有 hostname/app 段，只靠这条正则才能把时间戳取出来，
	// 否则整行进 message、ts 记成接收时刻，回溯时时间轴全是错的。
	reGoLog = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(?:[.,]\d+)?)\s+(.*)$`)
)

func parseSyslog(s string, e *store.LogEntry) bool {
	// RFC5424 的结构化段（SD）允许含空格，用一个 \S+ 正则整行匹配必然失配，
	// 这里按字段顺序扫描，顺带把 [exeId k="v"] 剥出来单独留档。
	if parseRFC5424Msg(s, e) {
		absorbNested(e, 1)
		return true
	}
	// 双时间戳格式（火绒 HRESS）：必须在 reISO 之前，否则内层 ISO 时间会被
	// 当成 APP 前缀，host/app/message 全错。内层时间更接近事件发生时刻，优先用它。
	if m := reDualTS.FindStringSubmatch(s); m != nil {
		if v := parseAnyTime(m[4]); !v.IsZero() {
			e.TS = v
		} else if v := parseAnyTime(m[1]); !v.IsZero() {
			e.TS = v
		}
		if e.Hostname == "" || e.Hostname == "localhost" {
			e.Hostname = m[5]
		}
		e.App = strings.TrimSpace(m[6])
		if m[7] != "" {
			e.Fields["pid"] = m[7]
		}
		e.Fields["center_ip"] = m[3]
		e.Fields["syslog_priority"] = m[2]
		e.Message = m[8]
		return true
	}
	if m := reISO.FindStringSubmatch(s); m != nil {
		e.TS = parseAnyTime(m[1])
		if e.Hostname == "" || e.Hostname == "localhost" {
			e.Hostname = m[2]
		}
		e.App = strings.TrimSpace(m[3])
		if m[4] != "" {
			e.Fields["pid"] = m[4]
		}
		e.Message = m[5]
		return true
	}
	if parseComwareSyslog(s, e) {
		return true
	}
	if parseRFC3164YearMsg(s, e) {
		return true
	}
	if parseRFC3164Msg(s, e) {
		return true
	}
	// Go 标准库 log 前缀（应用直接转发 / journald 里的裸 logger 输出）。
	// 放在 RFC3164 之后，保证「Dec  3 07:06:38 host ...」这类真 syslog 先走自己的分支。
	if m := reGoLog.FindStringSubmatch(s); m != nil {
		e.TS = parseGoLogTime(m[1])
		e.Message = m[2]
		return true
	}
	// 无时间戳但形如 "sshd[123]: xxx"
	// 两个例外不当应用前缀处理：
	//   - "INFO:" / "SEVERE:" 这类级别前缀（应用日志自己打的级别）
	//   - "xxx.service:" 这类单元名（systemd 的「单元: 状态」形态，去掉就没法归因了）
	if m := reAppPfx.FindStringSubmatch(s); m != nil && !isLogLevelWord(m[1]) && !reUnitSuffix.MatchString(m[1]) {
		e.App = m[1]
		if m[2] != "" {
			e.Fields["pid"] = m[2]
		}
		e.Message = m[3]
		return true
	}
	return false
}

// isLogLevelWord 判断 "INFO:" / "ERROR:" 这类前缀是不是日志级别而不是应用名。
// 应用日志常见 "INFO:     10.0.0.1:52710 - \"GET /x HTTP/1.1\" 200 OK"，
// 若把 INFO 当成 app，消息体就被切走一段，规则库也就对不上原文了。
func isLogLevelWord(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "INFO", "WARN", "WARNING", "ERROR", "DEBUG", "TRACE", "FATAL", "NOTICE", "CRIT",
		// Java/Tomcat（java.util.logging）的级别，写法同样是 "SEVERE: 消息"
		"SEVERE", "CONFIG", "FINE", "FINER", "FINEST":
		return true
	}
	return false
}

// parseRFC5424Msg 解析 <PRI>VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID SD MSG
func parseRFC5424Msg(s string, e *store.LogEntry) bool {
	if len(s) < 4 || s[0] != '<' {
		return false
	}
	gt := strings.IndexByte(s, '>')
	if gt < 2 || gt > 4 {
		return false
	}
	pri, err := strconv.Atoi(s[1:gt])
	if err != nil || pri < 0 || pri > 191 {
		return false
	}
	rest := s[gt+1:]
	if len(rest) < 3 || rest[0] < '1' || rest[0] > '9' || rest[1] != ' ' {
		return false
	}
	rest = rest[2:]

	var parts [5]string
	for i := 0; i < 5; i++ {
		sp := strings.IndexByte(rest, ' ')
		if sp < 0 {
			return false
		}
		parts[i] = rest[:sp]
		rest = rest[sp+1:]
	}
	sd, msg, ok := splitStructuredData(rest)
	if !ok {
		// 现实中不少设备（尤其国产防火墙与部分交换机）会漏掉 SD 字段，
		// 直接 5 个头部字段之后就是消息体。这种报文不该整条降级成纯文本 ——
		// 一旦降级，hostname/app 全丢，规则库也就匹配不上了。
		sd, msg, ok = "-", rest, true
	}

	e.Facility = facilityName(pri / 8)
	e.Severity = levelToSeverity(pri % 8)
	if ts := parts[0]; ts != "-" {
		if v, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			e.TS = v
		} else {
			e.TS = parseAnyTime(ts)
		}
	}
	if h := parts[1]; h != "-" && h != "localhost" && (e.Hostname == "" || e.Hostname == "localhost") {
		e.Hostname = h
	}
	if a := parts[2]; a != "-" {
		e.App = a
	}
	if pid := parts[3]; pid != "-" {
		e.Fields["pid"] = pid
	}
	if mid := parts[4]; mid != "-" {
		e.Fields["msgid"] = mid
	}
	if sd != "-" && sd != "" {
		e.Fields["structured_data"] = sd
	}
	e.Message = strings.TrimSpace(msg)
	return true
}

// splitStructuredData 拆出 STRUCTURED-DATA 与 MSG。
// 支持 "-"、单个与连续的 [id k="v"]；引号内的 ] 不视为结束。
func splitStructuredData(s string) (sd, msg string, ok bool) {
	if s == "" {
		return "", "", true
	}
	if s[0] == '-' {
		if len(s) == 1 {
			return "-", "", true
		}
		if s[1] == ' ' {
			return "-", s[2:], true
		}
		return "", "", false
	}
	if s[0] != '[' {
		return "", "", false
	}
	depth := 0
	inQuote := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			esc = false
			continue
		}
		switch c {
		case '\\':
			esc = true
		case '"':
			if depth > 0 {
				inQuote = !inQuote
			}
		case '[':
			if !inQuote {
				depth++
			}
		case ']':
			if !inQuote {
				depth--
				if depth == 0 {
					end := i + 1
					if end < len(s) && s[end] == '[' {
						continue
					}
					if end == len(s) {
						return s[:end], "", true
					}
					if s[end] == ' ' {
						return s[:end], s[end+1:], true
					}
					return s[:end], s[end:], true
				}
			}
		}
	}
	return "", "", false
}

// unwrapCollectorDump 去掉采集端落盘包装，返回内层报文与其中的设备地址。
func unwrapCollectorDump(s string) (string, string) {
	if !strings.HasPrefix(s, "device_ip=") {
		return s, ""
	}
	m := reCollectorDump.FindStringSubmatch(s)
	if m == nil {
		return s, ""
	}
	return strings.TrimSpace(m[2]), strings.TrimSpace(m[1])
}

// parseComwareSyslog 认 Comware 族（华为 / H3C）带 %% 的报文头。
// 这一族两种时间写法都要接：年份在时分秒之后（默认）、标准 RFC3164 无年份。
// 共同点是正文里有 "VsysId:1" 这类带冒号的段，按 "host app: msg" 切必然切错。
func parseComwareSyslog(s string, e *store.LogEntry) bool {
	if m := reRFC3164YearH3C.FindStringSubmatch(s); m != nil {
		applySyslogPri(m[1], e)
		if ts, err := time.ParseInLocation("Jan 2 15:04:05 2006", m[2]+" "+m[3]+" "+m[4]+" "+m[5], time.Local); err == nil {
			e.TS = ts
		}
		setSyslogHost(e, m[6])
		// 保留 %% 标记：后面的识别器靠它认模块、级别与报文类型。
		e.Message = "%%" + m[7] + " " + strings.TrimSpace(m[8])
		return true
	}
	if m := reRFC3164H3C.FindStringSubmatch(s); m != nil {
		applySyslogPri(m[1], e)
		e.TS = syslogThisYear(m[2], m[3], m[4])
		setSyslogHost(e, m[5])
		e.Message = "%%" + m[6] + " " + strings.TrimSpace(m[7])
		return true
	}
	return false
}

// applySyslogPri 把 <PRI> 拆成设施与级别。
func applySyslogPri(raw string, e *store.LogEntry) {
	if raw == "" {
		return
	}
	pri, _ := strconv.Atoi(raw)
	e.Facility = facilityName(pri / 8)
	e.Severity = levelToSeverity(pri % 8)
}

func setSyslogHost(e *store.LogEntry, host string) {
	if e.Hostname == "" || e.Hostname == "localhost" {
		e.Hostname = host
	}
}

// syslogThisYear 解析不带年份的 RFC3164 时间：先按当年算，落在 24 小时之后
// 视为去年（跨年那几天的日志才不会跑到未来）。
func syslogThisYear(mon, day, clock string) time.Time {
	ts, err := time.ParseInLocation("Jan 2 15:04:05", mon+" "+day+" "+clock, time.Local)
	if err != nil {
		return time.Time{}
	}
	now := time.Now()
	ts = ts.AddDate(now.Year(), 0, 0)
	if ts.After(now.Add(24 * time.Hour)) {
		ts = ts.AddDate(-1, 0, 0)
	}
	return ts
}

// parseRFC3164YearMsg 处理「年份写在时分秒之后」的普通 RFC3164 变体。
// 带 %% 的 Comware 报文已经在 parseComwareSyslog 里处理掉了。
func parseRFC3164YearMsg(s string, e *store.LogEntry) bool {
	m := reRFC3164Year.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	applySyslogPri(m[1], e)
	// 年份是设备自己报的，可能是坏掉的时钟（很多设备回滚到 1970/2000），
	// 交给 ParseLine 末尾的「未来时间修正」和入库时间兜底，这里只管按原样解析。
	if ts, err := time.ParseInLocation("Jan 2 15:04:05 2006", m[2]+" "+m[3]+" "+m[4]+" "+m[5], time.Local); err == nil {
		e.TS = ts
	}
	setSyslogHost(e, m[6])
	if !restoreMnemonicTag(m[7], m[8], m[9], e) {
		e.App = strings.TrimSpace(m[7])
		if m[8] != "" {
			e.Fields["pid"] = m[8]
		}
		e.Message = m[9]
	} else if m[8] != "" {
		e.Fields["pid"] = m[8]
	}
	return true
}

// restoreMnemonicTag 把被当成应用名切走的 "%FACILITY-SEV-MNEMONIC" 还原到正文开头。
// 返回 true 表示这个 tag 其实是设备报文头的一部分，App 字段应当留空。
func restoreMnemonicTag(app, pid, msg string, e *store.LogEntry) bool {
	app = strings.TrimSpace(app)
	if app == "" || !reSyslogMnemonicTag.MatchString(app) {
		return false
	}
	full := app + ":"
	if strings.TrimSpace(pid) != "" {
		full = app + "[" + strings.TrimSpace(pid) + "]:"
	}
	e.App = ""
	e.Message = full + " " + strings.TrimSpace(msg)
	return true
}

func parseRFC3164Msg(s string, e *store.LogEntry) bool {
	m := reRFC3164.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	applySyslogPri(m[1], e)
	if ts := syslogThisYear(m[2], m[3], m[4]); !ts.IsZero() {
		e.TS = ts
	}
	setSyslogHost(e, m[5])
	if !restoreMnemonicTag(m[6], m[7], m[8], e) {
		e.App = strings.TrimSpace(m[6])
		if m[7] != "" {
			e.Fields["pid"] = m[7]
		}
		e.Message = m[8]
	} else if m[7] != "" {
		e.Fields["pid"] = m[7]
	}
	return true
}

// absorbInnerTime 处理「正文里还带一层时间前缀」的情况：
// 应用自己先打了 2026/12/05 06:07:40，再经 rsyslog 转出来，
// 外层是接收时刻、内层才是事件时刻。取内层，并把它从正文里去掉。
func absorbInnerTime(e *store.LogEntry) {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		return
	}
	if m := reGoLog.FindStringSubmatch(msg); m != nil {
		e.TS = parseGoLogTime(m[1])
		e.Message = m[2]
	}
}

// parseGoLogTime 解析 Go log 前缀的两种写法（带/不带毫秒）。
// 解析失败时返回零值之外的 now 是不对的 —— 这里直接回退调用方传进来的
// 接收时刻由 ParseLine 兜底，因此只处理能解析的情况。
func parseGoLogTime(s string) time.Time {
	for _, layout := range []string{"2006/01/02 15:04:05.999999", "2006/01/02 15:04:05"} {
		if ts, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return ts
		}
	}
	return time.Now()
}

// absorbNested 处理"报文套报文"：rsyslog / 日志汇聚器转发时，
// 外层是一条 RFC5424，MSG 里还套着设备原始 syslog。
// 内层才是设备的真实身份，取内层字段；只递归一层，避免互相套娃。
func absorbNested(e *store.LogEntry, depth int) {
	if depth <= 0 {
		return
	}
	msg := strings.TrimSpace(e.Message)
	if len(msg) < 4 || msg[0] != '<' {
		return
	}
	inner := &store.LogEntry{Severity: "info", Level: 6, Fields: map[string]interface{}{}}
	if !parseRFC5424Msg(msg, inner) && !parseRFC3164Msg(msg, inner) {
		return
	}
	if inner.Hostname != "" && inner.Hostname != "-" {
		e.Hostname = inner.Hostname
	}
	if inner.App != "" && inner.App != "-" {
		e.App = inner.App
	}
	if inner.Facility != "" {
		e.Facility = inner.Facility
	}
	if inner.Severity != "" && inner.Severity != "info" {
		e.Severity = inner.Severity
	}
	if inner.Message != "" {
		e.Message = inner.Message
	}
	for k, v := range inner.Fields {
		e.Fields[k] = v
	}
	e.Fields["nested"] = true
	absorbNested(e, depth-1)
}

func facilityName(f int) string {
	names := []string{"kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news",
		"uucp", "cron", "authpriv", "ftp", "ntp", "audit", "alert", "clock",
		"local0", "local1", "local2", "local3", "local4", "local5", "local6", "local7"}
	if f >= 0 && f < len(names) {
		return names[f]
	}
	return ""
}

// ---------- 识别规则 ----------

type rule struct {
	re       *regexp.Regexp
	event    string
	category string
	severity string
	extract  func(m []string, f map[string]interface{})
}

// systemd 服务生命周期用的两条正则单独命名：applyLibrary 之前需要判断
// 这条日志到底是不是 systemd 自己打的措辞（见 isSystemdServiceMsg）。
var (
	reServiceStarted = regexp.MustCompile(`(?:Started|Starting) (\S+)`)
	reServiceStopped = regexp.MustCompile(`(?:Stopped|Stopping|Finished) (\S+)|(\S+): Deactivated`)
)

var rules = []rule{
	// ---- SSH ----
	{regexp.MustCompile(`Failed (\S+) for (invalid user )?(\S+) from (\S+) port (\d+)`),
		"ssh.login_failed", "security", "warning", func(m []string, f map[string]interface{}) {
			f["auth_method"] = m[1]
			f["user"] = m[3]
			f["src_ip"] = m[4]
			f["src_port"] = m[5]
			if m[2] != "" {
				f["invalid_user"] = true
			}
		}},
	{regexp.MustCompile(`Accepted (\S+) for (\S+) from (\S+) port (\d+)`),
		"ssh.login_success", "audit", "info", func(m []string, f map[string]interface{}) {
			f["auth_method"] = m[1]
			f["user"] = m[2]
			f["src_ip"] = m[3]
			f["src_port"] = m[4]
		}},
	{regexp.MustCompile(`Invalid user (\S+) from (\S+)`),
		"ssh.invalid_user", "security", "warning", func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
			f["src_ip"] = m[2]
		}},
	{regexp.MustCompile(`error: maximum authentication attempts exceeded for (\S+) from (\S+)`),
		"ssh.auth_exceeded", "security", "warning", func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
			f["src_ip"] = m[2]
		}},
	{regexp.MustCompile(`Connection closed by (?:authenticating user \S+ )?(\S+) port (\d+)`),
		"ssh.connection_closed", "audit", "notice", func(m []string, f map[string]interface{}) {
			f["src_ip"] = m[1]
			f["src_port"] = m[2]
		}},
	// 主动断开：客户端 Ctrl+C、"too many authentication failures" 之后都会打这条。
	// 与上面的 Connection closed 分两个事件，便于区分「对端先走」和「我们踢掉」。
	{regexp.MustCompile(`^(?:Disconnected from|Received disconnect from) (?:(?:invalid user|authenticating user|user) (\S+) )?(\S+) port (\d+)(?: \[preauth\])?(?::\d+:|[:\s]|$)`),
		"ssh.disconnected", "audit", "notice", func(m []string, f map[string]interface{}) {
			if m[1] != "" {
				f["user"] = m[1]
			}
			f["src_ip"] = m[2]
			f["src_port"] = m[3]
			if strings.Contains(m[0], "preauth") {
				f["preauth"] = true
			}
		}},
	// ---- sudo / 提权 ----
	{regexp.MustCompile(`^\s*(\S+) : .*USER=(\S+) ; COMMAND=(.*)$`),
		"sudo.command", "system", "notice", func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
			f["target_user"] = m[2]
			f["command"] = strings.TrimSpace(m[3])
		}},
	{regexp.MustCompile(`authentication failure;.*user=(\S+)`),
		"auth.failure", "security", "warning", func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
		}},
	{regexp.MustCompile(`new user: name=(\S+?),`),
		"user.created", "security", "warning", func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
		}},
	{regexp.MustCompile(`user '?(\S+?)'? (?:password changed|changed password)`),
		"user.password_changed", "security", "notice", func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
		}},
	// ---- nginx ----
	{regexp.MustCompile(`^(\S+) \S+ \S+ \[([^\]]+)\] "(\S+) (\S+)[^"]*" (\d{3}) (\d+)`),
		"http.access", "app", "info", func(m []string, f map[string]interface{}) {
			f["src_ip"] = m[1]
			f["method"] = m[3]
			f["path"] = m[4]
			f["status"] = m[5]
			if n, err := strconv.Atoi(m[5]); err == nil && n >= 500 {
				f["server_error"] = true
			}
		}},
	{regexp.MustCompile(`\[(error|crit|alert|emerg)\] \d+#\d+: (\*?\d*)? ?(.*)`),
		"http.error", "app", "error", func(m []string, f map[string]interface{}) {
			f["level_raw"] = m[1]
			f["detail"] = m[3]
		}},
	// ---- 网络 ----
	// NetworkManager 的链路状态迁移：device (ens192): state change: config -> ip-config (reason 'none')
	// 服务器装 NetworkManager（RHEL 系、桌面版 Ubuntu）时这是网卡断连的主要线索。
	// 断开/失败单独一条排前面：网卡掉了要能一眼看出来，不能和正常迁移同为 info。
	{regexp.MustCompile(`device \((\S+)\): state change: (\S+) -> (failed|deactivating)`),
		"net.link_state", "network", "warning", func(m []string, f map[string]interface{}) {
			f["iface"] = m[1]
			f["from_state"] = m[2]
			f["to_state"] = m[3]
			f["link_down"] = true
		}},
	{regexp.MustCompile(`device \((\S+)\): state change: (\S+) -> (\S+)`),
		"net.link_state", "network", "info", func(m []string, f map[string]interface{}) {
			f["iface"] = m[1]
			f["from_state"] = m[2]
			f["to_state"] = m[3]
		}},
	// ---- 内核 / 主机 ----
	{regexp.MustCompile(`Out of memory: Killed process (\d+) \((\S+)\)`),
		"kernel.oom_kill", "system", "critical", func(m []string, f map[string]interface{}) {
			f["pid"] = m[1]
			f["process"] = m[2]
		}},
	{regexp.MustCompile(`segfault at .* (?:in )?(\S+)`), "kernel.segfault", "system", "error", nil},
	// systemd 完整生命周期措辞：Starting/Started、Stopping/Stopped、
	// Finished、Deactivated、Failed with result 等都覆盖，避免系统例行日志漏识别。
	{regexp.MustCompile(`(?:Failed|failed) to (?:start|stop) (\S+)|Job .* failed|(\S+\.service): Failed`),
		"service.failed", "system", "error", func(m []string, f map[string]interface{}) {
			if m[1] != "" {
				f["service"] = m[1]
			} else if m[2] != "" {
				f["service"] = m[2]
			}
		}},
	{reServiceStarted, "service.started", "system", "notice",
		func(m []string, f map[string]interface{}) { f["service"] = m[1] }},
	{reServiceStopped, "service.stopped", "system", "notice",
		func(m []string, f map[string]interface{}) {
			if m[1] != "" {
				f["service"] = m[1]
			} else if m[2] != "" {
				f["service"] = m[2]
			}
		}},
	// systemd scope 资源消耗总结：session-xxx.scope: Consumed 1.144s CPU time.
	{regexp.MustCompile(`^(\S+\.scope): Consumed (.+?) (?:CPU time|memory)`),
		"service.scope_consumed", "system", "info", func(m []string, f map[string]interface{}) {
			f["scope"] = m[1]
			f["usage"] = m[2]
		}},
	// ---- 审计 ----
	{regexp.MustCompile(`type=AVC .*denied`), "selinux.denied", "security", "warning", nil},
	// pam_unix 会话打开/关闭：crond/sshd/sudo 等都会打，是高频系统审计事件。
	// 用户名后面的 "(uid=1000)" 或 " by (uid=0)" 之类要去掉，只留纯用户名。
	{regexp.MustCompile(`pam_unix\([^)]*:session\): session (opened|closed) for user ([^ (]+)`),
		"auth.session", "system", "info", func(m []string, f map[string]interface{}) {
			f["action"] = m[1]
			f["user"] = m[2]
		}},
	// systemd-logind 会话管理：New session / Session logged out / Removed session。
	{regexp.MustCompile(`New session (\d+) of user ([^ .]+)`),
		"auth.session", "system", "info", func(m []string, f map[string]interface{}) {
			f["action"] = "opened"
			f["session"] = m[1]
			f["user"] = m[2]
		}},
	{regexp.MustCompile(`Session (\d+) (?:logged out|of user \S+ removed)`),
		"auth.session", "system", "info", func(m []string, f map[string]interface{}) {
			f["action"] = "closed"
			f["session"] = m[1]
		}},
	{regexp.MustCompile(`Removed session (\d+)`),
		"auth.session", "system", "info", func(m []string, f map[string]interface{}) {
			f["action"] = "closed"
			f["session"] = m[1]
		}},
	// cron：兼容 syslog 的 "CRON[...]: (root) CMD (...)" 与 journald 的裸 "(root) CMD (...)"。
	{regexp.MustCompile(`(?:CRON\[\d+\]:\s*)?\(([^)]*)\)\s+CMD\s+\((.*)\)`), "cron.job", "system", "info",
		func(m []string, f map[string]interface{}) {
			f["user"] = m[1]
			f["command"] = m[2]
		}},
}

// reSystemdUnit 匹配 systemd 自己打的单元状态消息：
//
//	Listening on dirmngr.socket - GnuPG network certificate management daemon.
//	Reached target timers.target - Timers.
//	Created slice user-1000.slice - User Slice of UID 1000.
//	Closed dbus.socket - D-Bus User Message Bus Socket.
//
// 两段式命名（动词 + 单元名 - 中文/英文描述）是 systemd 的固定套路，
// 这里按动词分族；描述段只在没有「 - 」时才当作单元名，避免把描述当 unit。
var reSystemdUnit = regexp.MustCompile(`^(Listening on|Closed|Reached target|Created slice|Removed slice|Queued start job for|Activating|Deactivating|Reloading|Reloaded|Mounting|Mounted|Unmounting|Unmounted|Startup finished in) (.+)$`)

// reUnitSuffix 匹配 systemd 的单元名后缀。
var reUnitSuffix = regexp.MustCompile(`\.(?:service|target|socket|timer|mount|scope|slice|path|device|swap|automount)\b`)

// isSystemdServiceMsg 判断一条日志是不是 systemd 的相关信息。
// 两条判据：来源应用是 systemd 系（消息来自 systemd 自己的日志通道），
// 或正文里出现了单元名（"nginx.service"）。
// 只要有一条成立就按服务生命周期处理；都不成立说明是应用自己的 "Started ..."。
func isSystemdServiceMsg(e *store.LogEntry, msg string) bool {
	switch strings.ToLower(strings.TrimSpace(e.App)) {
	case "systemd", "systemd-logind", "systemd-journald", "systemd-udevd", "init", "kernel":
		return true
	}
	return reUnitSuffix.MatchString(msg)
}

// reUnitState 匹配「单元名: 状态」这种 journald 形态：
//
//	loglens-server.service: Succeeded.
//	nginx.service: Failed with result 'exit-code'.
//	cups.socket: Start request repeated too quickly.
//
// 与上面那族不同，这里没有动词、只有一个单元名加一个状态短语。
var reUnitState = regexp.MustCompile(`^(\S+\.(?:service|socket|target|timer|mount|scope|slice|swap|path|device)): (.+)$`)

// classifyUnitState 处理「单元名: 状态」形态，放在规则表与规则库之后调用：
// 内置的 service.failed / service.stopped 对 "xxx.service: Failed"、
// "xxx.service: Deactivated" 有更精确的事件名，不能被这条通用规则抢走。
func classifyUnitState(e *store.LogEntry) bool {
	msg := e.Message
	if msg == "" {
		msg = e.Raw
	}
	um := reUnitState.FindStringSubmatch(msg)
	if um == nil {
		return false
	}
	if !internalAllows("systemd.unit_state") {
		return false
	}
	e.Event = "systemd.unit_state"
	e.Category = "system"
	e.Fields["unit"] = um[1]
	e.Fields["state"] = um[2]
	if e.App == "" {
		// "loglens-server.service: Succeeded." → app 记 loglens-server，
		// 和 systemd 自己打的 "Started loglens-server.service" 口径一致
		e.App = reUnitSuffix.ReplaceAllString(um[1], "")
	}
	if strings.Contains(um[2], "Failed") && e.Severity == "info" {
		e.Severity = "error"
	}
	refineParser(e)
	applyInternal(e, "systemd.unit_state")
	return true
}

// classifySystemdUnit 把动词映射成事件名，并统一抽出 unit 字段供聚合。
//
// 只做归类，不改级别：这些都是 systemd 的例行心跳（一次开机几十上百条），
// 提级会立刻把告警和「错误」列表淹没。要压噪音请用「日志管理 → 匹配规则」
// 按事件名 drop，而不是在这里猜业务影响。
func classifySystemdUnit(e *store.LogEntry) bool {
	msg := e.Message
	if msg == "" {
		msg = e.Raw
	}
	m := reSystemdUnit.FindStringSubmatch(msg)
	if m == nil {
		return false
	}
	verb, rest := m[1], strings.TrimSpace(m[2])

	// 「Startup finished in 2.1s (kernel) + 3.2s (userspace)」里没有单元名
	if verb == "Startup finished in" {
		if !internalAllows("systemd.boot") {
			return false
		}
		e.Event = "systemd.boot"
		e.Category = "system"
		e.Fields["duration"] = strings.TrimRight(rest, ".")
		refineParser(e)
		applyInternal(e, "systemd.boot")
		return true
	}

	unit := rest
	if i := strings.Index(rest, " - "); i > 0 {
		unit = rest[:i]
	}
	unit = strings.TrimRight(strings.TrimSpace(unit), ".")

	// 「Closed」单独出现太常见，只认套接字，避免把应用的 "Closed connection"
	// 也吞成 socket 事件。
	if verb == "Closed" && !strings.HasSuffix(unit, ".socket") {
		return false
	}

	// 先算出事件名，确认认得这个动词再动 e，避免中途 return 留下半截修改
	// （例如把 category 改成 system，后面按日志源兜底就再也改不回来了）。
	event, action := "", ""
	switch verb {
	case "Listening on":
		event, action = "systemd.socket_listen", "listen"
	case "Closed":
		event, action = "systemd.socket_close", "close"
	case "Reached target":
		event, action = "systemd.target_reached", "reach"
	case "Created slice":
		event, action = "systemd.slice_created", "create"
	case "Removed slice":
		event, action = "systemd.slice_removed", "remove"
	case "Queued start job for":
		event, action = "systemd.job_queued", "queue"
	case "Activating":
		event, action = "systemd.unit_activating", "activating"
	case "Deactivating":
		event, action = "systemd.unit_deactivating", "deactivating"
	case "Reloading":
		event, action = "systemd.unit_reloading", "reloading"
	case "Reloaded":
		event, action = "systemd.unit_reloaded", "reloaded"
	case "Mounting", "Mounted":
		event, action = "systemd.mount", "mount"
	case "Unmounting", "Unmounted":
		event, action = "systemd.unmount", "unmount"
	default:
		return false
	}
	// 停用的条目按不认得处理，交给后面的规则或兜底，别留下半截修改
	if !internalAllows(event) {
		return false
	}

	e.Event = event
	e.Category = "system"
	if e.Severity == "" {
		e.Severity = "info"
	}
	e.Fields["unit"] = unit
	e.Fields["action"] = action
	refineParser(e)
	applyInternal(e, event)
	return true
}

// refineParser 让解析依据跟着细化后的事件名走，日志详情里看到的才是
// builtin:systemd.socket_listen，而不是笼统的 builtin:systemd.unit。
func refineParser(e *store.LogEntry) {
	if e.Event == "" {
		return
	}
	e.Fields["parser"] = "builtin:" + e.Event
	e.Fields["parser_rule"] = "内置解析 · " + e.Event
}

// Windows 安全事件 ID → 事件名/严重级别
var winEvents = map[string]struct {
	event    string
	category string
	severity string
	title    string
}{
	"4624": {"win.login_success", "audit", "info", "Windows 登录成功"},
	"4625": {"win.login_failed", "security", "warning", "Windows 登录失败"},
	"4634": {"win.logoff", "audit", "info", "Windows 注销"},
	"4648": {"win.explicit_logon", "audit", "notice", "显式凭据登录"},
	"4672": {"win.special_privileges", "audit", "notice", "分配特殊权限"},
	"4688": {"win.process_created", "system", "info", "进程创建"},
	"4720": {"win.user_created", "security", "warning", "创建用户账户"},
	"4726": {"win.user_deleted", "security", "warning", "删除用户账户"},
	"4728": {"win.group_member_added", "security", "warning", "加入全局组"},
	"4740": {"win.account_locked", "security", "warning", "账户被锁定"},
	"1102": {"win.audit_log_cleared", "security", "critical", "审计日志被清除"},
	"7045": {"win.service_installed", "system", "warning", "安装新服务"},
	"7036": {"win.service_state", "system", "info", "服务状态变更"},
}

func classify(e *store.LogEntry) {
	// Windows 事件优先按 EventID 归类
	if id, ok := e.Fields["event_id"]; ok {
		if meta, ok2 := winEvents[toStr(id)]; ok2 && internalAllows(meta.event) {
			e.Event = meta.event
			e.Category = meta.category
			if e.Severity == "" || e.Severity == "info" {
				e.Severity = meta.severity
			}
			e.Fields["event_title"] = meta.title
			applyInternal(e, meta.event)
		} else if e.Event == "" && !ok2 {
			e.Event = "win.event_" + toStr(id)
			if e.Category == "" {
				e.Category = "system"
			}
		}
	}

	// systemd 单元生命周期：一族措辞共用一条正则，命中后按动词细化事件名。
	// 这族每天能占系统日志的三成，拆成十几条正则等于给每条日志多扫十几遍。
	if e.Event == "" {
		classifySystemdUnit(e)
	}

	// Ubuntu 登录欢迎信息（50-motd-news）被按行采回来时只是横幅文本，不是独立事件；
	// 不单独归类会一直挂在「未解析」里，和真正的解析失败混在一起。
	if e.Event == "" && strings.EqualFold(strings.TrimSpace(e.App), "50-motd-news") && internalAllows("motd.banner") {
		e.Event = "motd.banner"
		e.Category = "system"
		if e.Fields["parser"] == nil {
			e.Fields["parser"] = "builtin:motd.banner"
			e.Fields["parser_rule"] = "内置解析 · motd.banner"
		}
		applyInternal(e, "motd.banner")
	}

	msg := e.Message
	for _, r := range rules {
		// 规则库里停用了这条内置解析器就跳过：现场经常是「这族日志我不想要这个事件名」，
		// 以前只能在代码里改，现在点一下停用即可。
		if !internalAllows(r.event) {
			continue
		}
		// 「Started xxx」这类措辞不是 systemd 专属：uvicorn 打 "Started server process"、
		// 各种守护进程打 "Started worker" 都很常见，不设防会把整批应用启动日志
		// 算成 systemd 服务启停，把 service 字段写成 "server"、"worker"。
		if (r.re == reServiceStarted || r.re == reServiceStopped) && !isSystemdServiceMsg(e, msg) {
			continue
		}
		m := r.re.FindStringSubmatch(msg)
		// 有些解析器会把 "foo.service: Deactivated" 的 "foo.service" 剥成 app 前缀，
		// 导致 message 只剩 "Deactivated..."，规则匹配不到。此时回退用完整原文 Raw
		// 再试一次，让 service 生命周期 / cron 等措辞仍能被识别。
		if m == nil && e.Raw != "" && e.Raw != msg {
			m = r.re.FindStringSubmatch(e.Raw)
		}
		if m != nil {
			if e.Fields["parser"] == nil {
				e.Fields["parser"] = "builtin:" + r.event
				e.Fields["parser_rule"] = "内置解析 · " + r.event
			}
			if e.Event == "" {
				e.Event = r.event
			}
			if e.Category == "" || e.Category == "app" && r.category != "app" {
				e.Category = r.category
			}
			// 只有默认 info 时规则才提升严重级别，避免覆盖结构化来源的等级
			if e.Severity == "info" && r.severity != "info" {
				e.Severity = r.severity
			}
			if r.extract != nil {
				r.extract(m, e.Fields)
			}
			if e.App == "" {
				e.App = guessApp(e.Source)
			}
			applyInternal(e, r.event)
			break
		}
	}

	// 厂商规则库。放在硬编码规则之后、关键词兜底之前：
	// 硬编码的更精确（sshd/sudo 等），规则库负责设备与中间件，
	// 如果先跑关键词兜底，很多 info 会被提前提级，规则库就失去意义。
	applyLibrary(e)
	// 「单元名: 状态」兜底，放在规则库之后，避免抢走更精确的事件名。
	if e.Event == "" {
		classifyUnitState(e)
	}

	// 兜底：按关键词判级别
	if e.Severity == "info" {
		low := strings.ToLower(msg)
		switch {
		case strings.Contains(low, "panic"), strings.Contains(low, "fatal"),
			strings.Contains(low, "emergency"):
			e.Severity = "critical"
		case strings.Contains(low, "error"), strings.Contains(low, "failed"),
			strings.Contains(low, "denied"), strings.Contains(low, "refused"),
			strings.Contains(low, "错误"), strings.Contains(low, "失败"),
			strings.Contains(low, "异常"), strings.Contains(low, "崩溃"):
			e.Severity = "error"
		case strings.Contains(low, "warn"), strings.Contains(low, "警告"),
			strings.Contains(low, "超时"), strings.Contains(low, "重试"):
			e.Severity = "warning"
		}
	}
	if e.Category == "" {
		switch {
		case strings.Contains(e.Source, "auth") || strings.Contains(e.Source, "secure"):
			e.Category = "security"
		case e.Source == "kern.log" || strings.Contains(e.Source, "syslog") || strings.Contains(e.Source, "messages"):
			e.Category = "system"
		default:
			e.Category = "app"
		}
	}
	if e.App == "" {
		e.App = guessApp(e.Source)
	}
	// 通用 key=value 字段补充
	if len(e.Fields) < 6 {
		for _, m := range reKV.FindAllStringSubmatch(msg, 8) {
			k := m[1]
			if _, exists := e.Fields[k]; exists {
				continue
			}
			v := m[3]
			if v == "" {
				v = m[2]
			}
			e.Fields[k] = v
		}
	}
	// 提取首个 IP 作为对端地址
	if _, ok := e.Fields["src_ip"]; !ok {
		if ip := findIP(msg); ip != "" {
			e.Fields["src_ip"] = ip
		}
	}
}

// Summarize 对外暴露中文摘要生成，供历史数据回填脚本复用。
func Summarize(e *store.LogEntry) string {
	return summarize(e)
}

// summarize 根据归一化事件与提取出的字段，生成一句可读的中文摘要。
// 目标是让日志列表不必再贴英文原文，审计人员一眼看懂「发生了什么」。
// 覆盖不到的事件回退原文 message，保证任何日志都有内容可读。
func summarize(e *store.LogEntry) string {
	// 字段规则已经按模板渲染过摘要：模板里的段是按字段有值才输出的，
	// 比下面按事件名硬拼更能适应「这台设备没给端口」之类的缺字段情况。
	if e.Summary != "" {
		return e.Summary
	}
	f := e.Fields
	str := func(k string) string {
		if v, ok := f[k]; ok && v != nil {
			if s := strings.TrimSpace(toStr(v)); s != "" && s != "<nil>" {
				return s
			}
		}
		return ""
	}
	// 用短变量反复取，模板更紧凑
	user := str("user")
	srcIP := str("src_ip")
	srcPort := str("src_port")
	dstIP := str("dst_ip")
	dstPort := str("dst_port")
	method := str("method")
	path := str("path")
	status := str("status")
	proto := str("proto")
	command := str("command")
	process := str("process")
	pid := str("pid")
	unit := str("unit")

	switch e.Event {
	case "ssh.login_success":
		return joinZh("SSH 登录成功", withUser(user), fromIP(srcIP, srcPort))
	case "ssh.login_failed":
		return joinZh("SSH 登录失败", withUser(user), fromIP(srcIP, srcPort))
	case "ssh.invalid_user":
		return joinZh("SSH 尝试使用无效用户", withUser(user), fromIP(srcIP, ""))
	case "ssh.auth_exceeded":
		return joinZh("SSH 认证次数超限", withUser(user), fromIP(srcIP, ""))
	case "ssh.connection_closed":
		return joinZh("SSH 连接被关闭", fromIP(srcIP, srcPort))
	case "ssh.disconnected":
		return joinZh("SSH 连接断开", withUser(user), fromIP(srcIP, srcPort))
	case "motd.banner":
		return joinZh("登录欢迎信息", strings.TrimSpace(e.Message))
	case "net.link_state":
		return joinZh("网卡状态变化", str("iface"), str("from_state")+" → "+str("to_state"))
	case "sudo.command":
		target := str("target_user")
		cmd := command
		if target != "" && target != "root" {
			cmd = "以 " + target + " 身份执行: " + command
		}
		return joinZh("sudo 提权执行命令", withUser(user), cmd)
	case "auth.failure":
		return joinZh("认证失败", withUser(user))
	case "user.created":
		return joinZh("新建用户账户", withUser(user))
	case "user.password_changed":
		return joinZh("用户密码被修改", withUser(user))
	case "http.access":
		return joinZh("HTTP 访问", "方法 "+method, "路径 "+path, "状态码 "+status, fromIP(srcIP, ""))
	case "http.error":
		return joinZh("HTTP 服务错误", str("detail"))
	case "kernel.oom_kill":
		return joinZh("内存耗尽，进程被杀死", process, "PID "+pid)
	case "kernel.segfault":
		return joinZh("进程段错误崩溃", process)
	case "service.started":
		return "服务已启动，" + serviceLabel(e, f)
	case "service.stopped":
		return "服务已停止，" + serviceLabel(e, f)
	case "service.failed":
		return "服务启动失败，" + serviceLabel(e, f)
	case "service.scope_consumed":
		return joinZh("会话资源消耗", str("scope"), str("usage"))
	case "systemd.socket_listen":
		return "监听套接字 " + unit
	case "systemd.socket_close":
		return "关闭套接字 " + unit
	case "systemd.target_reached":
		return "到达启动目标 " + unit
	case "systemd.slice_created":
		return "创建资源切片 " + unit
	case "systemd.slice_removed":
		return "移除资源切片 " + unit
	case "systemd.job_queued":
		return "排队启动任务 " + unit
	case "systemd.unit_activating":
		return "单元正在启动 " + unit
	case "systemd.unit_deactivating":
		return "单元正在停止 " + unit
	case "systemd.unit_reloading":
		return "单元正在重新加载 " + unit
	case "systemd.unit_reloaded":
		return "单元已重新加载 " + unit
	case "systemd.mount":
		return "挂载 " + unit
	case "systemd.unmount":
		return "卸载 " + unit
	case "systemd.boot":
		return "系统启动完成，耗时 " + str("duration")
	case "selinux.denied":
		return "SELinux 拦截了操作"
	case "auth.session":
		act := str("action")
		sess := str("session")
		if act == "closed" {
			if user != "" {
				return joinZh("用户会话已关闭", withUser(user))
			}
			return joinZh("用户会话已关闭", "会话 "+sess)
		}
		if user != "" {
			return joinZh("用户会话已打开", withUser(user))
		}
		return joinZh("用户会话已打开", "会话 "+sess)
	case "cron.job":
		return joinZh("定时任务执行", withUser(user), command)
	case "fw.session":
		return joinZh("防火墙会话", fromTo(srcIP, srcPort, dstIP, dstPort), str("nat"))
	case "fw.policy":
		return joinZh("防火墙策略命中", fromTo(srcIP, srcPort, dstIP, dstPort))
	case "ids.alert":
		return joinZh("入侵检测告警", fromTo(srcIP, "", dstIP, ""))
	case "win.login_success":
		return joinZh("Windows 登录成功", withUser(user), fromIP(srcIP, ""))
	case "win.login_failed":
		return joinZh("Windows 登录失败", withUser(user), fromIP(srcIP, ""))
	case "win.account_locked":
		return joinZh("Windows 账户被锁定", withUser(user))
	case "win.user_created":
		return joinZh("Windows 创建用户", withUser(user))
	case "win.user_deleted":
		return joinZh("Windows 删除用户", withUser(user))
	case "win.audit_log_cleared":
		return "Windows 审计日志被清除（高危）"
	case "win.service_installed":
		return joinZh("Windows 安装新服务", str("service_name"))
	case "dhcp.lease":
		return joinZh("DHCP 地址分配", fromIP(srcIP, ""))
	case "dns.query":
		return joinZh("DNS 查询", str("query"))
	case "mail.auth":
		return joinZh("邮件认证", withUser(user), fromIP(srcIP, ""))
	case "vpn.session":
		return joinZh("VPN 会话", withUser(user), fromIP(srcIP, ""))
	case "ha.failover":
		return "高可用主备切换"
	}

	// 事件未覆盖：优先用 protocol/action 等通用字段，否则回退原文
	if proto != "" && (srcIP != "" || dstIP != "") {
		return joinZh("网络流量", proto, fromTo(srcIP, srcPort, dstIP, dstPort))
	}
	return ""
}

// serviceLabel 优先用规则提取出的 service 字段，回退到从原文解析服务名。
func serviceLabel(e *store.LogEntry, f map[string]interface{}) string {
	if v, ok := f["service"]; ok && v != nil {
		if s := strings.TrimSpace(toStr(v)); s != "" && s != "<nil>" {
			return s
		}
	}
	if n := serviceName(e.Message); n != "" {
		return n
	}
	return e.Message
}

// serviceName 从 systemd 的 "Started foo.service - Description." 里取出服务名。
func serviceName(msg string) string {
	for _, prefix := range []string{"Started ", "Stopped ", "Starting ", "Stopping ", "Finished ", "Failed to start ", "Failed to stop "} {
		if strings.HasPrefix(msg, prefix) {
			s := strings.TrimPrefix(msg, prefix)
			s = strings.TrimSpace(s)
			// 优先截到 ".service"/".target"/".timer" 等 unit 后缀之后
			if i := strings.Index(s, ".service"); i > 0 {
				return s[:i+len(".service")]
			}
			for _, suf := range []string{".target", ".timer", ".socket", ".mount", ".scope", ".slice", ".path"} {
				if i := strings.Index(s, suf); i > 0 {
					return s[:i+len(suf)]
				}
			}
			// 没有已知 unit 后缀：截到第一个空格或点（" - 描述"之前）
			if i := strings.IndexAny(s, ". \t"); i > 0 {
				s = s[:i]
			}
			return s
		}
	}
	// "foo.service: Deactivated successfully." 这类措辞
	if m := deactivatedRe.FindStringSubmatch(msg); m != nil {
		return m[1] + ".service"
	}
	// 正则兜底
	if m := serviceRe.FindStringSubmatch(msg); m != nil {
		return m[1]
	}
	return msg
}

var serviceRe = regexp.MustCompile(`(?:Started|Stopped|Starting|Finished) (.+?)\.?\s*$`)
var deactivatedRe = regexp.MustCompile(`^(\S+?)\.service: (?:Deactivated|Failed|Succeeded)`)

func withUser(u string) string {
	if u == "" {
		return ""
	}
	return "用户 " + u
}

// fromIP 把来源写成「源地址 10.0.0.9，源端口 22」。
// 只写 IP:port 时读者得自己猜哪段是端口，所以摘要里一律带中文标签；
// 没有端口（或端口为 0，代表未取到）时只留地址，避免「源端口 0」这种噪声。
// 标签和值之间用空格而不是冒号：整句是逗号串起来的正文，
// 再套「标签：值」会变成键值堆砌，读起来像表单导出（用户明确要求回到这种写法）。
func fromIP(ip, port string) string {
	if ip == "" {
		return ""
	}
	if port != "" && port != "0" {
		return "源地址 " + ip + "，源端口 " + port
	}
	return "源地址 " + ip
}

// toAddr 是 fromIP 的目的端版本，保持同一套写法：目的地址 / 目的端口。
func toAddr(ip, port string) string {
	if ip == "" {
		return ""
	}
	if port != "" && port != "0" {
		return "目的地址 " + ip + "，目的端口 " + port
	}
	return "目的地址 " + ip
}

// fromTo 拼「源 → 目的」；缺一边时只给另一边，不留孤零零的箭头。
func fromTo(srcIP, srcPort, dstIP, dstPort string) string {
	s := fromIP(srcIP, srcPort)
	d := toAddr(dstIP, dstPort)
	switch {
	case s != "" && d != "":
		return s + " → " + d
	case s != "":
		return s
	default:
		return d
	}
}

// joinZh 把非空片段用空格拼起来。
func joinZh(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("，")
		}
		b.WriteString(p)
	}
	return b.String()
}

func guessApp(source string) string {
	// syslog/udp、kafka/<topic> 这类 source 的后半段是通道名，不是应用名，
	// 拿它当 app 会出现 app=udp 这种无意义的值
	if strings.HasPrefix(source, "syslog/") || strings.HasPrefix(source, "kafka/") {
		return ""
	}
	s := strings.TrimPrefix(source, "winevent:")
	s = strings.TrimPrefix(s, "journald:")
	if i := strings.LastIndexAny(s, "/\\"); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSuffix(s, ".log")
}

var reIP = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

func findIP(s string) string {
	for _, cand := range reIP.FindAllString(s, 3) {
		if net.ParseIP(cand) != nil && !strings.HasPrefix(cand, "0.") && cand != "255.255.255.255" {
			return cand
		}
	}
	return ""
}

// ---------- 工具 ----------

func firstOf(m map[string]interface{}, keys ...string) interface{} {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func hasAny(m map[string]interface{}, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func toStr(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		return strconv.FormatBool(t)
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func toInt(v interface{}) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(t, 10, 64)
		return n
	}
	return -1
}

func parseAnyTime(v interface{}) time.Time {
	switch t := v.(type) {
	case string:
		t = strings.TrimSpace(t)
		if t == "" {
			return time.Now()
		}
		if strings.HasPrefix(t, "/Date(") {
			num := strings.TrimSuffix(strings.TrimPrefix(t, "/Date("), ")/")
			if ms, err := strconv.ParseInt(strings.SplitN(num, "+", 2)[0], 10, 64); err == nil {
				return time.UnixMilli(ms)
			}
		}
		layouts := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05",
			"2006/01/02 15:04:05", "2006-01-02 15:04:05.000", "Jan 2 15:04:05"}
		for _, l := range layouts {
			if ts, err := time.ParseInLocation(l, t, time.Local); err == nil {
				return ts
			}
		}
	case float64:
		if t > 1e12 {
			return time.UnixMilli(int64(t))
		}
		return time.Unix(int64(t), 0)
	}
	return time.Now()
}
