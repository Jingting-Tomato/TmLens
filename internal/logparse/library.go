package logparse

import (
	"net"
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/loglens/loglens/internal/store"
)

// 运行时规则库。DB 里的规则在启动或页面改动后编译成这个结构，
// 解析路径只读内存快照，不碰数据库 —— syslog 高 EPS 下这是硬要求。
//
// 热更新用 Copy-on-Write：整体替换切片，读侧用 RLock 取一次引用即可，
// 不会出现"改到一半被读到"的中间状态。

type Rule struct {
	ID         int64
	Key        string
	Name       string // 规则库里显示的名称，写进日志 fields 供详情追溯
	Event      string
	Category   string
	Severity   string
	Risk       int               // 业务日志等级 0-7；-1 表示自动推导
	LogLevel   int               // 日志等级 0-6；-1 表示自动推导（由 Risk 兜底）
	SecLevel   int               // 已废弃：安全等级改为按日志等级推导，字段只保留兼容旧数据
	SecEnabled bool              // 安全等级开关；关闭时日志详情不展示安全等级
	Tags       []string          // 用途标签，写进日志 fields.tags 供筛选
	Keyword    string            // 预筛关键字，小写
	SourceIDs  []int64           // 为空表示对所有日志源生效
	HostIDs    []string          // 为空表示对所有资产生效；非空时按 hosts.id 过滤
	FieldMap   map[string]string // 规则级字段映射：捕获组名 → 标准字段名
	// DecideRules 判定条件：正则命中后，按字段条件决定事件/类型/等级；
	// 空的分支沿用规则固定结论。DecideRE 是每条条件里 re 操作预编译的正则。
	DecideRules []store.DecideRule
	DecideRE    [][]*regexp.Regexp
	FieldFormats map[string]string // 字段输出格式（时间用），解析时规范化
	// SummaryTpl 摘要模板（{字段} 占位，取不到值的段整段丢弃）。空表示不出摘要，
	// 由前端退回显示日志正文。
	SummaryTpl string
	RE         *regexp.Regexp
	Names      []string // 子组名，下标与 FindStringSubmatch 对齐
}

// 全局字段别名：原始字段名（正则捕获组 / JSON key）→ 标准字段名。
// 内置表只收常见写法，现场差异由字段字典的 target_key 覆盖；
// 字典里显式填了同名 target_key 表示「这条不要归一」，优先于内置表。
var builtinFieldAliases = map[string]string{
	"srcip": "src_ip", "source_ip": "src_ip", "sip": "src_ip", "sourceip": "src_ip",
	"dstip": "dst_ip", "destination_ip": "dst_ip", "dip": "dst_ip", "destip": "dst_ip",
	"sport": "src_port", "source_port": "src_port", "dport": "dst_port", "destination_port": "dst_port",
	"clientip": "client_ip", "clientaddress": "client_ip", "username": "user", "usr": "user",
	"account": "user", "userid": "user", "sessionid": "session_id", "sess": "session",
	"protocol": "proto", "process": "proc", "program": "proc", "timestamp": "ts",
	"datetime": "ts", "hostname": "host", "host_name": "host", "interface": "iface",
	"duration": "dur", "bytes_sent": "bytes", "result": "status",
}

var (
	aliasMu            sync.RWMutex
	customFieldAliases = map[string]string{}
)

// SetFieldAliases 替换全局字段别名快照。字段字典保存/删除/导入后调用，
// 解析热路径只读，和规则库一样靠整体替换避免并发写。
func SetFieldAliases(items map[string]string) {
	out := make(map[string]string, len(items))
	for k, v := range items {
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	aliasMu.Lock()
	customFieldAliases = out
	aliasMu.Unlock()
}

// NormalizeFieldKey 按「字段字典 → 内置别名 → 原名」归一一个字段名。
func NormalizeFieldKey(raw string) string {
	if raw == "" {
		return ""
	}
	key := strings.ToLower(raw)
	aliasMu.RLock()
	target, ok := customFieldAliases[key]
	aliasMu.RUnlock()
	if ok {
		return target
	}
	if target, ok := builtinFieldAliases[key]; ok {
		return target
	}
	return raw
}

// ResolveFieldKey 规则级映射优先，其次全局别名，最后保留原名。
func ResolveFieldKey(raw string, ruleMap map[string]string) string {
	if ruleMap != nil {
		if target := strings.TrimSpace(ruleMap[raw]); target != "" {
			return target
		}
	}
	return NormalizeFieldKey(raw)
}

// PutField 供 JSON 类采集通道复用同一套全局别名归一与溯源。
func PutField(fields map[string]interface{}, raw string, value interface{}) {
	putMappedField(fields, raw, value, nil)
}

// putMappedField 把一组解析结果按映射规则写进 fields，并记录「标准字段 → 原始字段」
// 供日志详情/试跑显示映射前后。目标字段已存在时不覆盖（先解析出的信息更具体）。
func putMappedField(fields map[string]interface{}, raw string, value interface{}, ruleMap map[string]string) {
	if fields == nil || raw == "" {
		return
	}
	key := ResolveFieldKey(raw, ruleMap)
	if key == "" || ruleFieldSkip[key] {
		return
	}
	if _, exists := fields[key]; exists {
		return
	}
	fields[key] = value
	if key != raw {
		applied, _ := fields["field_map"].(map[string]string)
		if applied == nil {
			applied = map[string]string{}
			fields["field_map"] = applied
		}
		applied[key] = raw
	}
}

// sourceRule 登记日志源的匹配条件，编译一次后在解析热路径上只读。
type sourceRule struct {
	id    int64
	nets  []*net.IPNet
	ips   []string
	globs []string
}

var (
	libMu      sync.RWMutex
	libRules   []*Rule
	libSources []*sourceRule

	hitMu    sync.Mutex
	hitCount = map[int64]int64{}
)

// SetLibrary 用新规则集替换内存快照（已按优先级排序）。
func SetLibrary(rules []*Rule) {
	for i, r := range rules {
		if r == nil || r.RE == nil {
			continue
		}
		r.Names = r.RE.SubexpNames()
		r.Keyword = strings.ToLower(r.Keyword)
		_ = i
	}
	libMu.Lock()
	libRules = rules
	libMu.Unlock()
}

// SetSources 装载登记日志源，供定向规则按 IP / 主机名判断生效范围。
// 与 SetLibrary 一样整体替换，解析路径只读快照。
func SetSources(sources []store.SyslogSource) {
	out := make([]*sourceRule, 0, len(sources))
	for i := range sources {
		s := &sources[i]
		if s.ID == 0 {
			continue
		}
		it := &sourceRule{id: s.ID, globs: splitGlobs(s.MatchHost)}
		for _, tok := range splitGlobs(s.MatchIP) {
			if strings.Contains(tok, "/") {
				if _, n, err := net.ParseCIDR(tok); err == nil {
					it.nets = append(it.nets, n)
					continue
				}
			}
			if ip := net.ParseIP(tok); ip != nil {
				it.ips = append(it.ips, ip.String())
			} else {
				// 非地址写法（设备名等）走主机名精确比较
				it.ips = append(it.ips, strings.ToLower(tok))
			}
		}
		out = append(out, it)
	}
	libMu.Lock()
	libSources = out
	libMu.Unlock()
}

func splitGlobs(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' '
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func matchSource(s *sourceRule, ip, hostname string) bool {
	if ip != "" {
		for _, one := range s.ips {
			if one == ip || one == strings.ToLower(ip) {
				return true
			}
		}
		if parsed := net.ParseIP(ip); parsed != nil {
			for _, n := range s.nets {
				if n.Contains(parsed) {
					return true
				}
			}
		}
	}
	if hostname == "" {
		return false
	}
	for _, g := range s.globs {
		if g == "" {
			continue
		}
		if !strings.ContainsAny(g, "*?") {
			if strings.EqualFold(g, hostname) {
				return true
			}
			continue
		}
		if ok, _ := path.Match(strings.ToLower(g), strings.ToLower(hostname)); ok {
			return true
		}
	}
	return false
}

// hitSources 返回这条日志命中的登记日志源 ID。fields 里放的是解析前就已知的
// src_ip；hostname 可能是 syslog 报文里的设备自报名，也可能是 Agent 上报的资产名。
func hitSources(e *store.LogEntry, sources []*sourceRule) map[int64]bool {
	out := map[int64]bool{}
	if len(sources) == 0 {
		return out
	}
	ip := ""
	if v, ok := e.Fields["src_ip"]; ok && v != nil {
		ip = strings.TrimSpace(toStr(v))
	}
	for _, s := range sources {
		if matchSource(s, ip, e.Hostname) {
			out[s.id] = true
		}
	}
	return out
}

// LibrarySize 返回当前生效的规则条数，用于启动日志与状态接口。
func LibrarySize() int {
	libMu.RLock()
	defer libMu.RUnlock()
	return len(libRules)
}

// TakeHits 取走并清空自上次调用以来的命中计数，由定时任务批量落库。
func TakeHits() map[int64]int64 {
	hitMu.Lock()
	defer hitMu.Unlock()
	if len(hitCount) == 0 {
		return nil
	}
	out := hitCount
	hitCount = map[int64]int64{}
	return out
}

// BuiltinKeyword 返回内置规则的预筛关键字，用于加载时补上（DB 里不存这一列）。
func BuiltinKeyword(key string) string {
	for _, r := range builtinRules {
		if r.Key == key {
			return r.Keyword
		}
	}
	return ""
}

// BuiltinRules 返回内置规则集，供启动时 seed 到数据库。
func BuiltinRules() []BuiltinRule { return builtinRules }

// ruleFieldSkip 这些组名对应标准字段，不重复写进 fields。
var ruleFieldSkip = map[string]bool{"msg": true, "ts": true, "lvl": true, "": true}

// ---------- 用户改写过的规则（规则库里的 pattern_override） ----------
//
// 语义很直白：这条规则的正则被人在规则库里改过，那就按改过的跑，命中即由它
// 定事件、字段、等级和摘要——不再让代码层的字段判定在后面把结论冲掉。
// 以前内置条目的正则只能看不能改（「克隆成自定义规则」是绕路），对现场来说
// 等于「明明知道这正则不对，却只能等版本」。现在改完保存即生效，点「恢复默认」
// 清掉 override 又回到代码口径。
var (
	ovMu    sync.RWMutex
	ovRules []*Rule
)

// SetOverrides 整体替换「已改写规则」快照，和规则库一样靠 Copy-on-Write 热更新。
func SetOverrides(list []*Rule) {
	ovMu.Lock()
	ovRules = list
	ovMu.Unlock()
}

// applyOverrides 先跑用户改写过的正则。返回 true 表示已由它定案，
// 调用方要跳过字段判定与内置归类，避免同一批日志出现两套结论。
func applyOverrides(e *store.LogEntry) bool {
	if e == nil {
		return false
	}
	ovMu.RLock()
	rules := ovRules
	ovMu.RUnlock()
	if len(rules) == 0 {
		return false
	}
	msg := e.Message
	if strings.TrimSpace(msg) == "" {
		msg = e.Raw
	}
	for _, r := range rules {
		if r == nil || r.RE == nil {
			continue
		}
		m := r.RE.FindStringSubmatch(msg)
		// 与内置解析同口径：应用前缀被剥掉时，回退到完整原文再试一次。
		if m == nil && e.Raw != "" && e.Raw != msg {
			m = r.RE.FindStringSubmatch(e.Raw)
		}
		if m == nil {
			continue
		}
		// 捕获组 → 标准字段（规则级映射优先，其次全局字段字典）
		for i, name := range r.Names {
			if i == 0 || i >= len(m) || name == "" || m[i] == "" {
				continue
			}
			target := ResolveFieldKey(name, r.FieldMap)
			if ruleFieldSkip[target] {
				continue
			}
			if target == "src_ip" {
				e.Fields["src_ip"] = m[i]
				continue
			}
			putMappedField(e.Fields, name, m[i], r.FieldMap)
		}
		if r.Event != "" {
			e.Event = r.Event
		}
		if r.Category != "" {
			e.Category = r.Category
		}
		if r.Severity != "" {
			e.Severity = r.Severity
		}
		if r.LogLevel >= 0 {
			e.Fields["log_rule"] = r.LogLevel
			e.Fields["risk_rule"] = LogToRisk(r.LogLevel)
		} else if r.Risk >= 0 {
			e.Fields["risk_rule"] = r.Risk
		}
		if r.SecEnabled {
			e.Fields["sec_on"] = 1
		}
		// 标签以规则条目为准（哪怕是空）：命中改写规则后不再按事件名兜底，
		// 否则用户把标签清掉又会被自动补回来。
		e.Fields["internal_rule"] = r.Key
		e.Fields["tags"] = strings.Join(r.Tags, ",")
		e.Fields["parser"] = "rule:" + r.Key
		e.Fields["parser_rule"] = r.Name
		if r.ID > 0 {
			e.Fields["parser_rule_id"] = r.ID
			hitMu.Lock()
			hitCount[r.ID]++
			hitMu.Unlock()
		}
		// 摘要：用户写了模板就按模板渲染（缺值的段整段丢掉），
		// 没写就先用正文顶上，保证详情里那句话不会空着。
		if strings.TrimSpace(r.SummaryTpl) != "" {
			e.Summary = renderFieldSummary(r.SummaryTpl, e.Fields)
		}
		if strings.TrimSpace(e.Summary) == "" {
			e.Summary = strings.TrimSpace(e.Message)
		}
		return true
	}
	return false
}

// applyLibrary 用规则库补全事件名、分类、级别与结构化字段。
//
// 只有在标准解析没有给出更强信息时才覆盖：
// 事件名空着才填，分类是 app/unknown 才改，级别是 info 才提升。
// 这样规则库不会把 Windows 事件或 syslog PRI 已经确定的级别改坏。
func applyLibrary(e *store.LogEntry) {
	libMu.RLock()
	rules := libRules
	sources := libSources
	libMu.RUnlock()
	if len(rules) == 0 || e == nil {
		return
	}
	// 只对指定日志源生效的规则：先算这条日志命中了哪些登记源，
	// 没命中就跳过定向规则，避免为一条规则反复查库。
	var hitSrc map[int64]bool
	for _, r := range rules {
		if len(r.SourceIDs) == 0 {
			continue
		}
		if hitSrc == nil {
			hitSrc = hitSources(e, sources)
		}
		break
	}
	msg := e.Message
	if msg == "" {
		msg = e.Raw
	}
	// 判定条件里的「原始日志整行」用完整原文（syslog 头也保留），
	// 没有 raw 时再退回正文，保证直接正则判断原文能拿到设备真正发来的那一整行。
	rawLine := e.Raw
	if rawLine == "" {
		rawLine = e.Message
	}
	lower := strings.ToLower(msg)

	for _, r := range rules {
		// 生效资产：限定了就必须命中这条日志的 host_id，否则跳过。
		if len(r.HostIDs) > 0 {
			ok := false
			for _, id := range r.HostIDs {
				if id == e.HostID {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		if len(r.SourceIDs) > 0 {
			ok := false
			for _, id := range r.SourceIDs {
				if hitSrc[id] {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		if r.Keyword != "" && !strings.Contains(lower, r.Keyword) {
			continue
		}
		m := r.RE.FindStringSubmatch(msg)
		// 工作台的样例可能是整行原文（带 syslog 头），生成的正则就按整行写。
		// 正文没命中时再试整行原文，这样两种口径的规则都能生效。
		if m == nil && e.Raw != "" && e.Raw != msg {
			m = r.RE.FindStringSubmatch(e.Raw)
		}
		if m == nil {
			continue
		}
		if e.Event == "" {
			e.Event = r.Event
		}
		if e.Category == "" || e.Category == "unknown" || (e.Category == "app" && r.Category != "app") {
			e.Category = r.Category
		}
		// 设备级别（severity）不再由规则库覆盖：规则库表单已删掉这个字段，
		// 设备级别只认原始日志自带的值（syslog PRI / JSON level / Windows Level），
		// 原文没带就保持解析时的默认值，方便后续按原始报文标识。
		// 规则显式指定了业务等级（0-7）时，留给 DecideRisk 之后的覆盖步骤。
		// 这是「同一类 syslog 里审计与告警并存」的关键：更具体的规则直接给出该条日志的等级。
		if r.Risk >= 0 {
			e.Fields["risk_rule"] = r.Risk
		}
		// 新的双等级口径：日志等级（0-6）写进 fields 供详情展示，同时折回内部 risk，
		// 让列表/筛选/订阅/告警不用改也看到同一档严重度。
		if r.LogLevel >= 0 {
			e.Fields["log_rule"] = r.LogLevel
			e.Fields["risk_rule"] = LogToRisk(r.LogLevel)
		}
		// 安全等级只有规则打开「安全等级」开关才透传；档位直接由日志等级推导，
		// 规则不再单独指定 sec_rule，避免同一条日志出现两套不一致的等级。
		if r.SecEnabled {
			e.Fields["sec_on"] = 1
		}
		for i, name := range r.Names {
			if i == 0 || i >= len(m) || name == "" || m[i] == "" {
				continue
			}
			target := ResolveFieldKey(name, r.FieldMap)
			if ruleFieldSkip[target] {
				continue
			}
			// src_ip 特例：解析前填进去的是「连接地址」，报文里的来源更具体
			// （防火墙的 source IP、nginx 的客户端 IP），必须能覆盖它。
			// 设备地址仍留在 device_ip，不丢。自定义字段映射也能把 srcip 指到这个标准字段。
			if target == "src_ip" {
				if dev, _ := e.Fields["device_ip"].(string); dev != "" {
					e.Fields["src_ip"] = m[i]
				} else if _, exists := e.Fields["src_ip"]; !exists {
					e.Fields["src_ip"] = m[i]
				}
				if target != name {
					applied, _ := e.Fields["field_map"].(map[string]string)
					if applied == nil {
						applied = map[string]string{}
						e.Fields["field_map"] = applied
					}
					applied[target] = name
				}
				continue
			}
			putMappedField(e.Fields, name, m[i], r.FieldMap)
		}
		// 字段输出格式：时间字段按用户选的样式规范化（如把 ISO 时间折成"2006-01-02 15:04:05"）。
		if len(r.FieldFormats) > 0 {
			applyFieldFormats(e.Fields, r.FieldFormats)
		}
		// 判定条件：正则命中后，按字段条件再判一次事件/类型/等级。
		// 条件读的是上面抽出来的字段；多条按序覆盖，特例写后面。
		for i, d := range r.DecideRules {
			if !matchDecide(d, r.DecideRE[i], e.Fields, rawLine) {
				continue
			}
			if strings.TrimSpace(d.SetEvent) != "" {
				e.Event = d.SetEvent
			}
			if strings.TrimSpace(d.SetCategory) != "" {
				e.Category = d.SetCategory
			}
			if d.SetLogLevel >= 0 {
				e.Fields["log_rule"] = d.SetLogLevel
				e.Fields["risk_rule"] = LogToRisk(d.SetLogLevel)
			}
			if d.SecEnabled != nil {
				if *d.SecEnabled {
					e.Fields["sec_on"] = 1
				} else {
					delete(e.Fields, "sec_on")
				}
			}
		}
		if e.Fields["parser"] == nil {
			e.Fields["parser"] = r.Key
		}
		// 命中哪条规则要能在日志详情里看到，并跳转回规则库编辑。
		if e.Fields["parser_rule"] == nil {
			name := r.Name
			if name == "" {
				name = r.Key
			}
			e.Fields["parser_rule"] = name
		}
		if r.ID > 0 {
			e.Fields["parser_rule_id"] = r.ID
			hitMu.Lock()
			hitCount[r.ID]++
			hitMu.Unlock()
		}
		// 用途标签跟着日志走：只写在规则上等于又一个「只展示不生效」的字段。
		// 空标签不写，留给内置事件表（fillTags）按事件名兜底。
		if len(r.Tags) > 0 {
			e.Fields["tags"] = strings.Join(r.Tags, ",")
		}
		// 规则上写了摘要模板就用它（{字段} 占位，缺值的段整段丢）。
		// 没写模板时把正文顶成摘要：详情字段表、事件/告警详情、通知内容都读
		// summary，留空会出现「解析后的日志有内容、解析结果却是（空）」的割裂。
		if strings.TrimSpace(r.SummaryTpl) != "" && strings.TrimSpace(e.Summary) == "" {
			e.Summary = renderFieldSummary(r.SummaryTpl, e.Fields)
		}
		if strings.TrimSpace(e.Summary) == "" {
			e.Summary = strings.TrimSpace(e.Message)
		}
		return
	}
}

// ---------- 程序内置解析器的可调参数 ----------
//
// 代码里实现的解析器（字段规则 / 写死正则 / systemd·Windows 归类）同时登记成
// 规则库里的 code_driven 条目。这里装的是这些条目在解析期的快照：
// 启用状态、事件名、归类、等级、标签。用户在规则库里改完立即生效，
// 不必等版本更新，也不用担心「页面上改了但解析不走它」。
type internalCtl struct {
	ID         int64
	Key        string
	Name       string
	Enabled    bool
	Event      string
	Category   string
	Risk       int
	LogLevel   int
	Tags       []string
	SecEnabled bool
	// SummaryOverride 用户在规则库里改写的摘要模板（{字段} 占位）。
	// 非空时覆盖代码默认摘要——这是「编辑解析」里最常见的一条：事对但话不对。
	SummaryOverride string
}

var (
	ctlMu    sync.RWMutex
	ctlByKey = map[string]*internalCtl{}
)

// SetInternalRules 整体替换内部解析器的调整快照，与规则库一样靠 Copy-on-Write。
func SetInternalRules(list []*internalCtl) {
	m := make(map[string]*internalCtl, len(list))
	for _, c := range list {
		if c == nil || c.Key == "" {
			continue
		}
		m[c.Key] = c
	}
	ctlMu.Lock()
	ctlByKey = m
	ctlMu.Unlock()
}

func internalOf(key string) (*internalCtl, bool) {
	if key == "" {
		return nil, false
	}
	ctlMu.RLock()
	c, ok := ctlByKey[key]
	ctlMu.RUnlock()
	return c, ok
}

// InternalCtlCount 返回登记在规则库里的内置解析器条数，供启动日志说明。
func InternalCtlCount() int {
	ctlMu.RLock()
	defer ctlMu.RUnlock()
	return len(ctlByKey)
}

// internalAllows 判断这条内置解析器是否允许参与解析。
// 没登记过的（老版本事件、自定义事件）一律放行，只有明确被停用的才拦。
func internalAllows(key string) bool {
	c, ok := internalOf(key)
	return !ok || c.Enabled
}

// applyInternal 把用户对某条内置解析器的调整落到这条日志上。
// 返回 false 表示已被停用，调用方要跳过这条内置解析（继续试后面的规则）。
//
// key 用与规则库条目一致的裸事件名（不带 field: / builtin: 前缀），
// 这样历史日志里的 parser 值和规则库 key 永远对得上。
func applyInternal(e *store.LogEntry, key string) bool {
	if e == nil {
		return true
	}
	c, ok := internalOf(key)
	if !ok {
		// 没登记（老版本的条目 / 已被改名）就按代码里的行为原样放行
		return true
	}
	if !c.Enabled {
		return false
	}
	// 事件改名：只在事件还停在代码默认值时才改，避免覆盖更具体的判定
	if c.Event != "" && key != "" && e.Event == key && c.Event != key {
		e.Event = c.Event
	}
	if c.Category != "" {
		e.Category = c.Category
	}
	// 等级：Log-Level 是主口径，Risk 只在没设 Log-Level 时兜底
	if c.LogLevel >= 0 {
		e.Fields["log_rule"] = c.LogLevel
		e.Fields["risk_rule"] = LogToRisk(c.LogLevel)
	} else if c.Risk >= 0 {
		e.Fields["risk_rule"] = c.Risk
	}
	if c.SecEnabled {
		e.Fields["sec_on"] = 1
	}
	// 标签以条目为准（哪怕是空）：fillTags 看到 internal_rule 就不再按事件名兜底，
	// 否则用户把标签清掉后又被自动补回来，等于改不动。
	e.Fields["internal_rule"] = c.Key
	e.Fields["tags"] = strings.Join(c.Tags, ",")
	if c.Name != "" {
		e.Fields["parser_rule"] = c.Name
	}
	if c.ID > 0 {
		e.Fields["parser_rule_id"] = c.ID
		hitMu.Lock()
		hitCount[c.ID]++
		hitMu.Unlock()
	}
	if strings.TrimSpace(c.SummaryOverride) != "" {
		if txt := renderFieldSummary(c.SummaryOverride, e.Fields); strings.TrimSpace(txt) != "" {
			e.Summary = txt
		}
	}
	return true
}

// InternalRulesFromStore 把规则库里的 code_driven 条目转成解析期快照。
func InternalRulesFromStore(items []*store.ParseRule) []*internalCtl {
	out := make([]*internalCtl, 0, len(items))
	for _, r := range items {
		if r == nil || !r.CodeDriven || r.Key == "" {
			continue
		}
		out = append(out, &internalCtl{
			ID: r.ID, Key: r.Key, Name: r.Name, Enabled: r.Enabled,
			Event: r.Event, Category: r.Category, Risk: r.Risk, LogLevel: r.LogLevel,
			Tags: r.Tags, SecEnabled: r.SecEnabled, SummaryOverride: r.SummaryOverride,
		})
	}
	return out
}
