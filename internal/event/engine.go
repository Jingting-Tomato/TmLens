// Package event 实现事件中心：用户订阅"关心什么"（日志条件或某种行为），
// 命中后生成一条事件留痕，可选推送通知。与 alert 包的区别：
//   - alert 面向异常，带认领/处置闭环，默认开箱即用；
//   - event 面向"任意感兴趣的事"，由用户显式订阅，记录发生了什么。
//
// 引擎由 store 的旁路钩子驱动，走带缓冲 channel，绝不阻塞日志入库。
package event

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/notify"
	"github.com/loglens/loglens/internal/store"
)

type input struct {
	kind    string
	payload interface{}
}

type Engine struct {
	st         *store.Store
	notify     *notify.Notifier
	dispatcher *notify.Dispatcher

	mu     sync.RWMutex
	subs    []*store.EventSubscription
	fired   map[string]time.Time
	opsSeen map[string]time.Time // 运维信号去重：窗口内同一主机同一状态只落一次库
	ch      chan input
	stopCh  chan struct{}
}

func NewEngine(st *store.Store, subs []*store.EventSubscription, n *notify.Notifier, d *notify.Dispatcher) *Engine {
	e := &Engine{
		st: st, notify: n, dispatcher: d, subs: subs,
		fired:   map[string]time.Time{},
		opsSeen: map[string]time.Time{},
		ch:      make(chan input, 4096),
		stopCh: make(chan struct{}),
	}
	go e.loop()
	return e
}

func (e *Engine) Close() {
	select {
	case <-e.stopCh:
	default:
		close(e.stopCh)
	}
}

func (e *Engine) SetSubscriptions(subs []*store.EventSubscription) {
	e.mu.Lock()
	e.subs = subs
	e.mu.Unlock()
}

func (e *Engine) SetNotifier(n *notify.Notifier) {
	e.mu.Lock()
	e.notify = n
	e.mu.Unlock()
}

func (e *Engine) SetDispatcher(d *notify.Dispatcher) {
	e.mu.Lock()
	e.dispatcher = d
	e.mu.Unlock()
}

// Handle 供 store 的 EventHook 调用：只投递，不做匹配和写库。
func (e *Engine) Handle(kind string, payload interface{}) {
	select {
	case e.ch <- input{kind: kind, payload: payload}:
	default:
		// 队列满时宁可丢事件也不能拖慢入库；日志类订阅允许少量漏记。
	}
}

func (e *Engine) loop() {
	for {
		select {
		case <-e.stopCh:
			return
		case in := <-e.ch:
			e.safeHandle(in)
		}
	}
}

func (e *Engine) safeHandle(in input) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[event] 处理 %s 事件 panic: %v\n%s", in.kind, r, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	e.mu.RLock()
	subs := append([]*store.EventSubscription(nil), e.subs...)
	e.mu.RUnlock()

	for _, sub := range subs {
		if !sub.Enabled {
			continue
		}
		if sub.Kind != in.kind {
			continue
		}
		cands, group := e.match(sub, in.payload)
		if len(cands) == 0 {
			continue
		}
		mergeKey := ""
		if sub.ID > 0 && group != "" {
			mergeKey = strconv.FormatInt(sub.ID, 10) + "|" + group
		}
		mergeWindowS := condInt(sub.Conditions, "merge_window_s")
		// 运维巡检每 30s 对同一主机重复投递同一状态；订阅没写合并窗口时
		// 沿用冷却时长（内置项 900~1800s），否则会每 30s 新建一条重复事件。
		if sub.Kind == "ops" && mergeWindowS <= 0 {
			mergeWindowS = int(sub.CooldownS)
			if mergeWindowS <= 0 {
				mergeWindowS = 1800
			}
		}
		advice := condStr(sub.Conditions, "advice")
		// 运维巡检每 30s 重复汇报当前状态：同一主机同一信号在合并窗口内
		// 已经留痕过就不再反复追加命中记录。
		if sub.Kind == "ops" && mergeKey != "" && mergeWindowS > 0 {
			now := time.Now()
			if t, ok := e.opsSeen[mergeKey]; ok && now.Sub(t) < time.Duration(mergeWindowS)*time.Second {
				continue
			}
			if len(e.opsSeen) > 4096 {
				cutoff := now.Add(-time.Hour)
				for k, t := range e.opsSeen {
					if t.Before(cutoff) {
						delete(e.opsSeen, k)
					}
				}
			}
			e.opsSeen[mergeKey] = now
		}
		for _, ev := range cands {
			ev.SubID = int64Ptr(sub.ID)
			ev.SubName = sub.Name
			ev.Kind = sub.Kind
			ev.Severity = sub.Severity
			ev.EventLevel = sub.EventLevel
			ev.MergeKey = mergeKey
			ev.Advice = advice
			if ev.Title == "" {
				ev.Title = sub.Name
			}
			ev.Status = "new"
			ev.CreatedAt = time.Now()
			rec, _, err := e.st.UpsertEvent(ctx, ev, mergeKey, mergeWindowS)
			if err != nil {
				log.Printf("[event] 写入事件失败: %v", err)
				continue
			}
			if rec == nil { continue }
			// 通知按订阅冷却：合并窗口内的后续命中仍逐条留痕，但不重复打扰。
			if !e.cooldownOK(sub, group) { continue }
			e.pushNotify(rec, []*store.Event{rec})
			e.pushPolicy(ctx, rec)
		}
	}
}

func int64Ptr(v int64) *int64 { return &v }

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

func (e *Engine) cooldownOK(sub *store.EventSubscription, group string) bool {
	key := strconv.FormatInt(sub.ID, 10) + "|" + group
	cd := sub.CooldownS
	if cd <= 0 {
		cd = 300
	}
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if last, ok := e.fired[key]; ok && now.Sub(last) < time.Duration(cd)*time.Second {
		return false
	}
	e.fired[key] = now
	// 防内存膨胀：粗略清理过期键
	if len(e.fired) > 20000 {
		cut := now.Add(-24 * time.Hour)
		for k, t := range e.fired {
			if t.Before(cut) {
				delete(e.fired, k)
			}
		}
	}
	return true
}

func (e *Engine) pushNotify(ev *store.Event, all []*store.Event) {
	e.mu.RLock()
	n := e.notify
	e.mu.RUnlock()
	if n == nil {
		return
	}
	content := ""
	for k, v := range ev.Detail {
		content += k + ": " + toString(v) + " "
	}
	if len(all) > 1 {
		content += "（同批 " + strconv.Itoa(len(all)) + " 条）"
	}
	go func() {
		if err := n.Send(notify.Message{
			Title: ev.Title, Severity: ev.Severity, Host: ev.Hostname, Content: content,
		}); err != nil {
			log.Printf("[event] 事件通知失败: %v", err)
		}
	}()
}

// pushPolicy 按外送策略把事件送到邮件/短信/企微/钉钉等渠道，并记录每次结果。
// 老的 webhook 通知仍由 pushNotify 走，互不干扰——存量配置不能因为新功能失效。
func (e *Engine) pushPolicy(ctx context.Context, ev *store.Event) {
	e.mu.RLock()
	d := e.dispatcher
	e.mu.RUnlock()
	if d == nil {
		return
	}
	lvl := ev.EventLevel
	if lvl < 0 {
		lvl = severityLevel(ev.Severity)
	}
	m := notify.Message{
		Title: ev.Title, Severity: ev.Severity, Host: ev.Hostname,
		Content: notifyDetail(ev.Detail), Source: "event", Level: lvl,
	}
	go d.Dispatch(context.Background(), "event", ev.ID, m, ev.Detail)
}

func severityLevel(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "emergency", "emerg": return 7
	case "alert": return 6
	case "critical", "crit": return 5
	case "error", "err": return 4
	case "warning", "warn": return 3
	case "notice": return 2
	case "info": return 1
	default: return 0
	}
}

func notifyDetail(detail map[string]interface{}) string {
	parts := []string{}
	for k, v := range detail {
		parts = append(parts, k+": "+toString(v))
	}
	sort.Strings(parts)
	return strings.Join(parts, " \n")
}

func toString(v interface{}) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return strings.TrimSpace(strings.ReplaceAll(fmt.Sprint(v), "\n", " "))
}

// ---------- 各类触发源的匹配 ----------

func (e *Engine) match(sub *store.EventSubscription, payload interface{}) ([]*store.Event, string) {
	switch sub.Kind {
	case "log":
		entries, ok := payload.([]*store.LogEntry)
		if !ok {
			return nil, ""
		}
		out := []*store.Event{}
		group := ""
		for _, en := range entries {
			if en == nil || !matchLog(sub, en) {
				continue
			}
			extracted := store.ExtractLogFields(sub.Conditions, en)
			groupIP := eventGroup(sub, en, extracted)
			if group == "" { group = groupIP }
			detail := map[string]interface{}{
				"摘要": en.Summary, "消息": en.Message, "事件": en.Event,
				"分类": en.Category, "级别": en.Severity, "日志等级": en.Risk,
				"资产IP": en.HostIP, "主机": en.Hostname, "来源": en.Source,
				"时间": en.TS.Format("2006-01-02 15:04:05"),
			}
			for k, v := range en.Fields {
				if _, exists := detail[k]; !exists {
					detail[k] = v
				}
			}
			// 正则抽出的字段优先：识别器可能只填了设备地址，规则显式抽的字段更准。
			for k, v := range extracted {
				detail[k] = v
			}
			hostID := ""
			if en.HostID != "" {
				hostID = en.HostID
			}
			out = append(out, &store.Event{
				Detail: detail, HostID: &hostID, Hostname: en.Hostname,
				Title: eventTitle(sub, en.Summary, en.Message),
			})
		}
		return out, group
	case "host_online", "host_offline":
		h, ok := payload.(*store.Host)
		if !ok || !matchHost(sub, h) {
			return nil, ""
		}
		word := "上线"
		if sub.Kind == "host_offline" {
			word = "离线"
		}
		return []*store.Event{{
			Title: sub.Name,
			Detail: map[string]interface{}{
				"主机": h.Hostname, "IP": h.IP, "动作": word,
				"时间": time.Now().Format("2006-01-02 15:04:05"),
			},
			HostID: &h.ID, Hostname: h.Hostname,
		}}, h.ID
	case "asset_found":
		a, ok := payload.(*store.Asset)
		if !ok || !matchAsset(sub, a) {
			return nil, ""
		}
		ports := []int{}
		for _, p := range a.Ports {
			ports = append(ports, p.Port)
		}
		return []*store.Event{{
			Title: sub.Name,
			Detail: map[string]interface{}{
				"IP": a.IP, "主机名": a.Hostname, "厂商": a.Vendor,
				"系统": a.OSGuess, "开放端口": ports,
				"时间": time.Now().Format("2006-01-02 15:04:05"),
			},
			Hostname: a.Hostname,
		}}, a.IP
	case "ops":
		sig, ok := payload.(*OpsSignal)
		if !ok || sig == nil || sig.Host == nil || !matchOps(sub, sig) {
			return nil, ""
		}
		hostID := sig.Host.ID
		return []*store.Event{{
			Title: sub.Name + " · " + sig.Host.Hostname,
			Detail: sig.Detail, HostID: &hostID, Hostname: sig.Host.Hostname,
		}}, sig.Group
	case "agent_task":
		m, ok := payload.(map[string]interface{})
		if !ok || !matchTask(sub, m) {
			return nil, ""
		}
		hostID, _ := m["host_id"].(string)
		return []*store.Event{{
			Title: sub.Name,
			Detail: map[string]interface{}{
				"任务ID": m["task_id"], "类型": m["type"],
				"结果": m["status"], "返回": m["result"],
				"时间": time.Now().Format("2006-01-02 15:04:05"),
			},
			HostID: &hostID,
		}}, hostID
	}
	return nil, ""
}

// eventGroup 决定同一订阅里「相同事件」的归并维度：优先 src_ip，其次资产 IP、主机名。
// 规则里 group_by 可指定任意字段名（含正则抽出的字段），留空时用默认顺序。
func eventGroup(sub *store.EventSubscription, en *store.LogEntry, extracted map[string]interface{}) string {
	if by := condStr(sub.Conditions, "group_by"); by != "" {
		if v, ok := extracted[by]; ok && toString(v) != "" { return toString(v) }
		if v, ok := en.Fields[by]; ok && toString(v) != "" { return toString(v) }
		switch by {
		case "host_ip": return en.HostIP
		case "hostname": return en.Hostname
		}
	}
	if ip, _ := en.Fields["src_ip"].(string); ip != "" { return ip }
	if en.HostIP != "" { return en.HostIP }
	return en.Hostname
}

func eventTitle(sub *store.EventSubscription, summary, message string) string {
	s := summary
	if s == "" {
		s = message
	}
	if len(s) > 80 {
		s = s[:80] + "…"
	}
	if s == "" {
		return sub.Name
	}
	return sub.Name + " · " + s
}

// ---------- 条件匹配 ----------

func strList(v interface{}) []string {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case []string:
		return x
	case []interface{}:
		out := []string{}
		for _, i := range x {
			if s, ok := i.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if x == "" {
			return nil
		}
		return strings.Split(x, ",")
	}
	return nil
}

func oneOf(list []string, val string) bool {
	if len(list) == 0 {
		return true
	}
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), val) {
			return true
		}
	}
	return false
}

func containsAny(text string, words []string) bool {
	for _, w := range words {
		if w != "" && strings.Contains(strings.ToLower(text), strings.ToLower(w)) {
			return true
		}
	}
	return false
}

func matchLog(sub *store.EventSubscription, en *store.LogEntry) bool {
	c := sub.Conditions
	// 统一条件引擎：event / severity / category / source / keyword / host_ip /
	// hostname / src_ip / risk_min / risk_max / window_s / fields（JSON 字段，支持多条件与比较符）。
	if !store.MatchLogConditions(c, en) {
		return false
	}
	// 兼容旧的单字段写法 {field:{key,value}}。
	if f, ok := c["field"].(map[string]interface{}); ok {
		key, _ := f["key"].(string)
		val, _ := f["value"].(string)
		if key != "" {
			got, exists := en.Fields[key]
			if !exists || toString(got) != val {
				return false
			}
		}
	}
	return true
}

func matchHost(sub *store.EventSubscription, h *store.Host) bool {
	v, _ := sub.Conditions["hostname"].(string)
	return v == "" || v == h.Hostname
}

func matchAsset(sub *store.EventSubscription, a *store.Asset) bool {
	c := sub.Conditions
	if v, _ := c["ip_prefix"].(string); v != "" && !strings.HasPrefix(a.IP, v) {
		return false
	}
	if v, _ := c["hostname"].(string); v != "" && v != a.Hostname {
		return false
	}
	return true
}

func matchTask(sub *store.EventSubscription, m map[string]interface{}) bool {
	v, _ := sub.Conditions["task_type"].(string)
	if v == "" {
		return true
	}
	t, _ := m["type"].(string)
	return t == v
}
