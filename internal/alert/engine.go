// Package alert 实现告警判定：日志类（滑动窗口计数）、指标类（持续超阈）、
// 主机离线、资产新增端口。所有告警都会做冷却去重，并可选推送到 Webhook。
package alert

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/notify"
	"github.com/loglens/loglens/internal/store"
)

type window struct {
	hits []time.Time
}

type metricState struct {
	breachFrom time.Time
	firing     bool
}

// 判定阶段先在锁内攒出待触发项，出锁后再写库/外送。
// record → pushPolicy 会再次读引擎状态，写锁若跨过 record 就会自己把自己锁死。
type pendingAlert struct {
	rule         *store.AlertRule
	title        string
	detail       map[string]interface{}
	mergeKey     string
	mergeWindowS int
}

type Engine struct {
	st         *store.Store
	notify     *notify.Notifier
	dispatcher *notify.Dispatcher
	mu      sync.RWMutex
	rules   []*store.AlertRule
	windows map[string]*window
	mstate  map[string]*metricState
	fired   map[string]time.Time
	// 自我保护：内存中窗口记录上限
	maxKeys int
}

func NewEngine(st *store.Store, rules []*store.AlertRule, n *notify.Notifier, d *notify.Dispatcher) *Engine {
	return &Engine{
		st: st, notify: n, dispatcher: d, rules: rules,
		windows: map[string]*window{},
		mstate:  map[string]*metricState{},
		fired:   map[string]time.Time{},
		maxKeys: 50000,
	}
}

func (e *Engine) SetNotifier(n *notify.Notifier) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.notify = n
}

func (e *Engine) SetDispatcher(d *notify.Dispatcher) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dispatcher = d
}

func (e *Engine) SetRules(rules []*store.AlertRule) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rules = rules
}

func (e *Engine) Rules() []*store.AlertRule {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rules
}

// ---------- 日志类 ----------

func (e *Engine) EvaluateLogs(ctx context.Context, host *store.Host, entries []*store.LogEntry) {
	if host == nil || len(entries) == 0 {
		return
	}
	var pending []pendingAlert
	// 只在判定/窗口/冷却阶段持锁；写库和外送放到锁外，避免 record → pushPolicy 再次取锁。
	e.mu.Lock()
	for _, r := range e.rules {
		if !r.Enabled || r.Kind != "log" {
			continue
		}
		for _, en := range entries {
			if !matchLogRule(r, en) {
				continue
			}
			extracted := store.ExtractLogFields(r.Target, en)
			group := groupValue(r, en, extracted)
			key := itoa64(r.ID) + "|" + group
			w := e.windows[key]
			if w == nil {
				if len(e.windows) >= e.maxKeys {
					e.windows = map[string]*window{}
				}
				w = &window{}
				e.windows[key] = w
			}
			now := time.Now()
			w.hits = append(w.hits, now)
			cut := now.Add(-time.Duration(r.WindowS) * time.Second)
			i := 0
			for i < len(w.hits) && w.hits[i].Before(cut) {
				i++
			}
			w.hits = w.hits[i:]
			if len(w.hits) < r.Threshold {
				continue
			}
			if !e.cooldownOK(key, r.CooldownS) {
				continue
			}
			detail := map[string]interface{}{
				"触发窗口秒数": r.WindowS, "命中次数": len(w.hits), "阈值": r.Threshold,
				"解析结果": en.Summary, "原始日志": en.Message, "事件": en.Event,
				"分类": en.Category, "日志等级": en.Risk, "来源": en.Source,
				"资产IP": en.HostIP, "主机": en.Hostname, "时间": en.TS.Format("2006-01-02 15:04:05"),
				"分组": group,
			}
			for k, v := range en.Fields {
				if _, exists := detail[k]; !exists {
					detail[k] = v
				}
			}
			// 正则抽出的字段优先：识别器给出的值可能只是设备地址，规则显式抽的更准。
			for k, v := range extracted {
				detail[k] = v
			}
			title := r.Name
			if group != "" && group != host.Hostname {
				title += "（" + group + "）"
			}
			mergeKey := ""
			if r.ID > 0 {
				mergeKey = itoa64(r.ID) + "|" + group
			}
			pending = append(pending, pendingAlert{
				rule: r, title: title, detail: detail, mergeKey: mergeKey,
				mergeWindowS: condInt(r.Target, "merge_window_s"),
			})
			w.hits = nil
		}
	}
	e.mu.Unlock()
	for _, p := range pending {
		e.record(ctx, p.rule, &host.ID, host.Hostname, p.title, p.detail, p.mergeKey, p.mergeWindowS)
	}
}

func matchLogRule(r *store.AlertRule, e *store.LogEntry) bool {
	t := r.Target
	// 统一条件：event / category / severity / source / keyword / host_ip / hostname /
	// src_ip / risk_min / risk_max / window_s / fields（基于 JSON 字段）。
	if !store.MatchLogConditions(t, e) {
		return false
	}
	// 告警规则专有：app 与报文正则（事件订阅没有这两项）。
	if v, ok := t["app"].(string); ok && v != "" && e.App != v {
		return false
	}
	if v, ok := t["pattern"].(string); ok && v != "" {
		re, err := regexp.Compile(v)
		if err != nil || !re.MatchString(e.Message) {
			return false
		}
	}
	return true
}

func groupValue(r *store.AlertRule, e *store.LogEntry, extracted map[string]interface{}) string {
	gb, _ := r.Target["group_by"].(string)
	field := func(key string) string {
		if v, ok := extracted[key]; ok && toString(v) != "" { return toString(v) }
		if v, ok := e.Fields[key]; ok && toString(v) != "" { return toString(v) }
		return ""
	}
	switch gb {
	case "src_ip", "user", "hostname":
		if v := field(gb); v != "" { return v }
		if gb == "hostname" { return e.Hostname }
		return "unknown"
	case "":
		// 默认按源 IP 归并：同一 IP 的相同事件合成一条，与「关注哪些地址」的诉求一致。
		if v := field("src_ip"); v != "" { return v }
		if e.HostIP != "" { return e.HostIP }
		return e.Hostname
	default:
		// 任意字段（含正则抽出的字段）
		if v := field(gb); v != "" { return v }
		return "unknown"
	}
}

func condStr(c map[string]interface{}, key string) string {
	if c == nil { return "" }
	s, _ := c[key].(string)
	return strings.TrimSpace(s)
}

func condInt(c map[string]interface{}, key string) int {
	if c == nil { return 0 }
	switch v := c[key].(type) {
	case float64: return int(v)
	case int: return v
	case int64: return int(v)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}

// ---------- 指标类 ----------

func (e *Engine) EvaluateMetric(ctx context.Context, host *store.Host, m *store.Metric) {
	if host == nil || m == nil {
		return
	}
	var pending []pendingAlert
	// 与 EvaluateLogs 同理：锁内只改状态，锁外再写库/外送。
	e.mu.Lock()
	for _, r := range e.rules {
		if !r.Enabled || r.Kind != "metric" {
			continue
		}
		name, _ := r.Target["metric"].(string)
		op, _ := r.Target["op"].(string)
		limit, _ := toFloat(r.Target["value"])
		val := metricValue(name, m)
		over := compare(val, op, limit)
		key := itoa64(r.ID) + "|" + host.ID
		st := e.mstate[key]
		if st == nil {
			st = &metricState{}
			e.mstate[key] = st
		}
		now := time.Now()
		if !over {
			st.breachFrom = time.Time{}
			st.firing = false
			continue
		}
		if st.breachFrom.IsZero() {
			st.breachFrom = now
		}
		if now.Sub(st.breachFrom) < time.Duration(r.WindowS)*time.Second {
			continue
		}
		if !e.cooldownOK(key, r.CooldownS) {
			continue
		}
		detail := map[string]interface{}{
			"指标": name, "当前值": round2(val), "阈值": limit, "比较": op,
			"持续秒数": int(now.Sub(st.breachFrom).Seconds()),
		}
		st.breachFrom = now // 重新计时，进入下一轮观察期
		pending = append(pending, pendingAlert{
			rule: r, title: r.Name, detail: detail, mergeWindowS: condInt(r.Target, "merge_window_s"),
		})
	}
	e.mu.Unlock()
	for _, p := range pending {
		e.record(ctx, p.rule, &host.ID, host.Hostname, p.title, p.detail, p.mergeKey, p.mergeWindowS)
	}
}

func metricValue(name string, m *store.Metric) float64 {
	switch name {
	case "cpu_pct":
		return m.CPUPct
	case "mem_pct":
		return m.MemPct
	case "swap_pct":
		return m.SwapPct
	case "disk_pct":
		return m.DiskPct
	case "load1":
		return m.Load1
	case "net_rx_bps":
		return m.NetRxBps
	case "net_tx_bps":
		return m.NetTxBps
	}
	return 0
}

func compare(v float64, op string, limit float64) bool {
	switch op {
	case ">", "gt":
		return v > limit
	case ">=", "gte":
		return v >= limit
	case "<", "lt":
		return v < limit
	case "<=", "lte":
		return v <= limit
	}
	return false
}

// ---------- 离线 / 新增端口 ----------

func (e *Engine) Offline(ctx context.Context, hosts []*store.Host) {
	for _, h := range hosts {
		for _, r := range e.Rules() {
			if !r.Enabled || r.Kind != "offline" {
				continue
			}
			key := itoa64(r.ID) + "|" + h.ID
			e.mu.Lock()
			ok := e.cooldownOK(key, r.CooldownS)
			e.mu.Unlock()
			if !ok {
				continue
			}
			detail := map[string]interface{}{"最后心跳": formatPtr(h.LastSeen), "主机IP": h.IP}
			e.record(ctx, r, &h.ID, h.Hostname, "主机离线："+h.Hostname, detail, "", condInt(r.Target, "merge_window_s"))
		}
	}
}

func (e *Engine) NewPorts(ctx context.Context, ip, hostname string, ports []store.PortInfo) {
	if len(ports) == 0 {
		return
	}
	list := make([]string, 0, len(ports))
	for _, p := range ports {
		list = append(list, strconv.Itoa(p.Port)+"/"+p.Proto+"("+p.Service+")")
	}
	for _, r := range e.Rules() {
		if !r.Enabled || r.Kind != "new_port" {
			continue
		}
		detail := map[string]interface{}{"IP": ip, "新增端口": strings.Join(list, ", "), "数量": len(ports)}
		e.record(ctx, r, nil, hostname, "发现新增开放端口："+ip, detail, "", condInt(r.Target, "merge_window_s"))
	}
}

// ---------- 内部 ----------

func (e *Engine) cooldownOK(key string, cooldownS int) bool {
	last, ok := e.fired[key]
	if ok && time.Since(last) < time.Duration(cooldownS)*time.Second {
		return false
	}
	e.fired[key] = time.Now()
	if len(e.fired) > 10000 {
		cut := time.Now().Add(-24 * time.Hour)
		for k, v := range e.fired {
			if v.Before(cut) {
				delete(e.fired, k)
			}
		}
	}
	return true
}

func (e *Engine) record(ctx context.Context, r *store.AlertRule, hostID *string, hostname, title string, detail map[string]interface{}, mergeKey string, mergeWindowS int) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[alert] panic: %v\n%s", rec, debug.Stack())
		}
	}()
	if mergeKey == "" && r.ID > 0 {
		mergeKey = itoa64(r.ID)
	}
	a, err := e.st.UpsertAlert(ctx, &store.Alert{
		RuleID: &r.ID, RuleName: r.Name, Kind: r.Kind, HostID: hostID, Hostname: hostname,
		Severity: r.Severity, AlertLevel: r.AlertLevel, Title: title, Detail: detail,
		Advice: condStr(r.Target, "advice"), Category: store.AlertCategoryForRule(r.Kind, r.Target),
	}, mergeKey, mergeWindowS)
	if err != nil {
		log.Printf("[alert] 写入告警失败: %v", err)
		return
	}
	log.Printf("[alert] 触发 %s | %s | %s", r.Severity, title, a.Status)
	e.pushPolicy(ctx, a, detail)
	e.mu.RLock()
	n := e.notify
	e.mu.RUnlock()
	if n != nil {
		content := ""
		for k, v := range detail {
			content += k + ": " + toString(v) + " "
		}
		go func() {
			if err := n.Send(notify.Message{
				Title: title, Severity: r.Severity, Host: hostname, Content: content,
			}); err != nil {
				log.Printf("[alert] 通知失败: %v", err)
			}
		}()
	}
}

// pushPolicy 按策略外送告警；老的 webhook 通知继续走下面的 Send，保持兼容。
func (e *Engine) pushPolicy(ctx context.Context, a *store.Alert, detail map[string]interface{}) {
	// 这里只取指针，读锁即可；用写锁会在 record 被写锁包住时自锁。
	e.mu.RLock()
	d := e.dispatcher
	e.mu.RUnlock()
	if d == nil {
		return
	}
	lvl := a.AlertLevel
	if lvl < 0 {
		lvl = 4
	}
	m := notify.Message{
		Title: a.Title, Severity: a.Severity, Host: a.Hostname,
		Content: notifyDetail(detail), Source: "alert", Level: lvl,
	}
	go d.Dispatch(context.Background(), "alert", a.ID, m, detail)
}

func notifyDetail(detail map[string]interface{}) string {
	keys := make([]string, 0, len(detail))
	for k := range detail {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+toString(detail[k]))
	}
	return strings.Join(parts, "\n")
}

func toFloat(v interface{}) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	}
	return 0, false
}

func toString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func round2(f float64) float64 {
	return math.Round(f*100) / 100
}

func itoa(i int64) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	neg := i < 0
	if neg {
		i = -i
	}
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		p--
		b[p] = '-'
	}
	return string(b[p:])
}

func itoa64(i int64) string { return itoa(i) }

func formatPtr(t *time.Time) string {
	if t == nil {
		return "无"
	}
	return t.Format("2006-01-02 15:04:05")
}
