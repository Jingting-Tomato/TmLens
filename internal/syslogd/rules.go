package syslogd

import (
	"context"
	"log"
	"net"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// Match 是规则/台账对一条报文给出的结论。
type Match struct {
	Drop     bool   // 丢弃（不再入库）
	RuleID   int64  // 命中的规则，0 表示没有
	SourceID int64  // 命中的登记设备，0 表示未登记
	Name     string // 登记名，入库时替代报文 hostname
	Kind     string
	Vendor   string
	Category string
	Severity string
}

type compiledSource struct {
	id      int64
	name    string
	kind    string
	vendor  string
	category string
	encoding string
	// logEnabled 来自资产台账的「日志审计」开关：false 表示这台资产不再收日志，
	// 命中它的报文直接丢弃。它和「启用」不是一回事——启用是台账层面参不参与归并，
	// 这里是「这台机器要不要日志」，关掉后一条也不落库。
	logEnabled bool
	nets    []*net.IPNet
	ips     []string
	globs   []string
}

type compiledRule struct {
	id       int64
	action   string
	nets     []*net.IPNet
	ips      []string
	globs    []string
	re       *regexp.Regexp
	matchTyp string
	set      Match
}

// RuleSet 把库里的台账与规则编译成内存结构，30 秒自动过期，
// 改完配置无需重启服务（下一次刷新即生效）。
type RuleSet struct {
	st  *store.Store
	mu  sync.RWMutex
	at  time.Time
	src []compiledSource
	rl  []compiledRule
	// 加载失败时记住原因，界面上能提示，避免"配了没生效还不知道为什么"
	err string
}

func NewRuleSet(st *store.Store) *RuleSet {
	return &RuleSet{st: st}
}

// Invalidate 让下一次 Apply 重新加载（配置变更后调用）。
func (rs *RuleSet) Invalidate() {
	if rs == nil {
		return
	}
	rs.mu.Lock()
	rs.at = time.Time{}
	rs.mu.Unlock()
}

func (rs *RuleSet) fresh() time.Time {
	rs.mu.RLock()
	at := rs.at
	rs.mu.RUnlock()
	if time.Since(at) < 30*time.Second {
		return at
	}
	rs.load()
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	return rs.at
}

func (rs *RuleSet) load() {
	rs.mu.Lock()
	// 双检：可能是别的协程刚加载完
	if time.Since(rs.at) < 30*time.Second {
		rs.mu.Unlock()
		return
	}
	// 先占位，避免并发时同时查库
	rs.at = time.Now()
	rs.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	srcs, err := rs.st.ListSyslogSources(ctx)
	if err != nil {
		rs.setErr("读取设备台账失败: " + err.Error())
		return
	}
	rules, err := rs.st.ListSyslogRules(ctx)
	if err != nil {
		rs.setErr("读取匹配规则失败: " + err.Error())
		return
	}

	cs := make([]compiledSource, 0, len(srcs))
	for _, s := range srcs {
		if !s.Enabled || strings.TrimSpace(s.Name) == "" {
			continue
		}
		it := compiledSource{
			id: s.ID, name: s.Name, kind: s.Kind, vendor: s.Vendor, category: s.Category,
			encoding: s.Encoding, logEnabled: s.LogEnabled, globs: splitList(s.MatchHost),
		}
		it.nets, it.ips = compileAddrs(s.MatchIP)
		cs = append(cs, it)
	}

	cr := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		if !r.Enabled || strings.TrimSpace(r.Pattern) == "" {
			continue
		}
		it := compiledRule{
			id: r.ID, action: strings.ToLower(strings.TrimSpace(r.Action)),
			matchTyp: strings.ToLower(r.MatchType),
			set: Match{
				Name: r.SetName, Kind: r.SetKind, Vendor: r.SetVendor,
				Category: r.SetCategory, Severity: r.SetSeverity,
			},
		}
		switch it.matchTyp {
		case "regex":
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				log.Printf("[syslog] 规则 #%d 正则无效，已跳过: %v", r.ID, err)
				continue
			}
			it.re = re
		case "hostname":
			it.globs = splitList(r.Pattern)
		default: // ip
			it.nets, it.ips = compileAddrs(r.Pattern)
		}
		cr = append(cr, it)
	}

	rs.mu.Lock()
	rs.src, rs.rl, rs.err = cs, cr, ""
	rs.mu.Unlock()
}

func (rs *RuleSet) setErr(msg string) {
	rs.mu.Lock()
	rs.err = msg
	rs.mu.Unlock()
	if msg != "" {
		log.Printf("[syslog] %s", msg)
	}
}

// Err 返回最近一次加载的错误（供设置页展示）。
func (rs *RuleSet) Err() string {
	if rs == nil {
		return ""
	}
	rs.fresh()
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	return rs.err
}

// Apply 按「规则 → 台账」的顺序给出结论：
//  1. 规则按 seq 升序求值，首条命中即生效；drop 直接丢弃；
//  2. 未命中任何规则时，再看设备台账，用登记名与默认分类归一；
//  3. 全都没有则原样接收（审计不能因为没配规则就丢东西）。
func (rs *RuleSet) Apply(ip, hostname, line string) Match {
	if rs == nil {
		return Match{}
	}
	rs.fresh()
	rs.mu.RLock()
	rules := rs.rl
	srcs := rs.src
	rs.mu.RUnlock()
	return applyMatch(rules, srcs, ip, hostname, line)
}

// applyMatch 是纯判定部分，不碰锁也不读库，便于单测覆盖「台账关了日志」这类分支。
func applyMatch(rules []compiledRule, srcs []compiledSource, ip, hostname, line string) Match {
	for _, r := range rules {
		if !r.hit(ip, hostname, line) {
			continue
		}
		if r.action == "drop" {
			return Match{Drop: true, RuleID: r.id}
		}
		m := r.set
		m.RuleID = r.id
		for _, s := range srcs {
			if s.hit(ip, hostname) {
				if !s.logEnabled {
					// 规则说收，台账说这台资产不要日志：以台账为准。
					// 否则「关掉日志审计」的机器仍会被规则命中而继续落库，开关等于没关。
					return Match{Drop: true, RuleID: r.id, SourceID: s.id, Name: s.name}
				}
				m.SourceID = s.id
				if m.Name == "" {
					m.Name = s.name
				}
				if m.Kind == "" {
					m.Kind = s.kind
				}
				if m.Vendor == "" {
					m.Vendor = s.vendor
				}
				if m.Category == "" {
					m.Category = s.category
				}
				break
			}
		}
		return m
	}

	for _, s := range srcs {
		if !s.hit(ip, hostname) {
			continue
		}
		if !s.logEnabled {
			return Match{Drop: true, SourceID: s.id, Name: s.name}
		}
		return Match{SourceID: s.id, Name: s.name, Kind: s.kind, Vendor: s.vendor, Category: s.category}
	}
	return Match{}
}

// EncodingFor 给出这台设备上报报文应使用的编码。
// 只在报文解析「之前」调用——此时 message 还没解析出来，但不影响判断：
// hostname 是 ASCII，编码差异只体现在 message 里。
// 没有命中任何登记设备时返回空串，上层按 UTF-8 处理。
func (rs *RuleSet) EncodingFor(ip, hostname string) string {
	if rs == nil {
		return ""
	}
	rs.fresh()
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	for _, s := range rs.src {
		if s.encoding == "" {
			continue
		}
		if s.hit(ip, hostname) {
			return s.encoding
		}
	}
	return ""
}

// LogAuditOff 判断某个来源是否被台账关掉了日志审计。
// Agent 上报的日志自带 host_id，本来不经过规则归并，但「这台资产不收日志」这条
// 必须在入库前挡住，否则关掉开关后日志照样每分钟落库。
func (rs *RuleSet) LogAuditOff(ip, hostname string) bool {
	if rs == nil {
		return false
	}
	rs.fresh()
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	for _, s := range rs.src {
		if s.hit(ip, hostname) {
			return !s.logEnabled
		}
	}
	return false
}

func (r *compiledRule) hit(ip, hostname, line string) bool {
	switch r.matchTyp {
	case "regex":
		return r.re != nil && r.re.MatchString(line)
	case "hostname":
		return matchGlob(r.globs, hostname)
	default:
		return matchAddr(r.nets, r.ips, ip)
	}
}

func (s *compiledSource) hit(ip, hostname string) bool {
	if matchAddr(s.nets, s.ips, ip) {
		return true
	}
	return matchGlob(s.globs, hostname)
}

// ---------- 匹配工具 ----------

func matchAddr(nets []*net.IPNet, ips []string, ip string) bool {
	if ip == "" {
		return false
	}
	for _, one := range ips {
		if one == ip {
			return true
		}
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, n := range nets {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}

func matchGlob(globs []string, hostname string) bool {
	if hostname == "" {
		return false
	}
	for _, g := range globs {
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

// splitList 把「逗号 / 分号 / 换行」分隔的列表拆开，顺带去掉空项。
func splitList(s string) []string {
	f := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' '
	})
	out := make([]string, 0, len(f))
	for _, v := range f {
		v = strings.TrimSpace(v)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func compileAddrs(s string) ([]*net.IPNet, []string) {
	var nets []*net.IPNet
	var ips []string
	for _, tok := range splitList(s) {
		if strings.Contains(tok, "/") {
			if _, n, err := net.ParseCIDR(tok); err == nil {
				nets = append(nets, n)
			}
			continue
		}
		if parsed := net.ParseIP(tok); parsed != nil {
			ips = append(ips, parsed.String())
			continue
		}
		// 不像地址的（例如误填的设备名）也留着，走精确比较，避免静默失效
		ips = append(ips, tok)
	}
	return nets, ips
}
