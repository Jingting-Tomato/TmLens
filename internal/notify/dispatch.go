package notify

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// Dispatcher 按「级别 + 日志 JSON 字段条件」挑选外送策略，把事件/告警送到配置的渠道，
// 并逐渠道记录结果（详细报告页读它）。事件引擎与告警引擎都只调 Dispatch 一个入口。
type Dispatcher struct {
	st *store.Store

	mu        sync.RWMutex
	policies  []*store.NotifyPolicy
	channels  map[int64]*store.NotifyChannel
	templates map[string]store.NotifyTemplate // 协议默认模板
	fired     map[string]time.Time            // 策略冷却：policyID|source|sourceID
}

func NewDispatcher(st *store.Store) *Dispatcher {
	return &Dispatcher{st: st, channels: map[int64]*store.NotifyChannel{}, fired: map[string]time.Time{}}
}

func (d *Dispatcher) Reload(ctx context.Context) {
	ps, err := d.st.ListNotifyPolicies(ctx)
	if err != nil {
		log.Printf("[notify] 读取外送策略失败: %v", err)
		return
	}
	cs, err := d.st.ListNotifyChannels(ctx)
	if err != nil {
		log.Printf("[notify] 读取通知渠道失败: %v", err)
		return
	}
	tpls, err := d.st.ListNotifyTemplates(ctx)
	if err != nil {
		log.Printf("[notify] 读取协议模板失败: %v", err)
		return
	}
	cm := map[int64]*store.NotifyChannel{}
	for _, c := range cs {
		cm[c.ID] = c
	}
	tm := map[string]store.NotifyTemplate{}
	for _, t := range tpls {
		tm[t.Protocol] = *t
	}
	d.mu.Lock()
	d.policies, d.channels, d.templates = ps, cm, tm
	d.mu.Unlock()
}

// Dispatch 同步执行（引擎在 goroutine 里调它），返回本次尝试的渠道数。
// fields 是解析后的日志字段（事件/告警 detail），用于字段条件匹配。
func (d *Dispatcher) Dispatch(ctx context.Context, source string, sourceID int64, m Message, fields map[string]interface{}) int {
	d.mu.RLock()
	policies := append([]*store.NotifyPolicy(nil), d.policies...)
	channels := d.channels
	templates := d.templates
	d.mu.RUnlock()

	tries := 0
	for _, p := range policies {
		if !p.Enabled || (p.Source != "both" && p.Source != source) {
			continue
		}
		if p.MinLevel >= 0 && m.Level < p.MinLevel {
			continue
		}
		if len(p.Conditions) > 0 && !matchFields(p.Conditions, fields) {
			continue
		}
		key := itoa(p.ID) + "|" + source + "|" + itoa(sourceID)
		if !d.cooldownOK(key, p.CooldownS) {
			continue
		}
		for _, cid := range p.ChannelIDs {
			c := channels[cid]
			if c == nil || !c.Enabled {
				continue
			}
			tries++
			status, errText := "sent", ""
			body, subject := TemplateFor(p, c.Type, templates)
			ch := NewChannel(c.Type, c.Config)
			if err := ch.Send(m, body, subject); err != nil {
				status, errText = "failed", err.Error()
				log.Printf("[notify] 策略 %s → 渠道 %s 失败: %v", p.Name, c.Name, err)
			}
			payload := Render(body, m)
			if len(payload) > 20000 {
				payload = payload[:20000]
			}
			rec := &store.NotifyDelivery{
				PolicyID: p.ID, ChannelID: cid, Source: source, SourceID: sourceID,
				Title: m.Title, Level: m.Level, Hostname: m.Host,
				Status: status, Error: errText, Payload: payload,
			}
			if err := d.st.AddNotifyDelivery(ctx, rec); err != nil {
				log.Printf("[notify] 写入外送记录失败: %v", err)
			}
		}
	}
	return tries
}

func (d *Dispatcher) cooldownOK(key string, cd int) bool {
	if cd <= 0 {
		return true
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if last, ok := d.fired[key]; ok && now.Sub(last) < time.Duration(cd)*time.Second {
		return false
	}
	d.fired[key] = now
	if len(d.fired) > 20000 {
		for k, t := range d.fired {
			if now.Sub(t) > 24*time.Hour {
				delete(d.fired, k)
			}
		}
	}
	return true
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// matchFields 用统一的日志条件引擎匹配事件/告警 detail。
// detail 里的键是「摘要 / 消息 / 资产IP」这些中文名，同时也有解析后的字段；
// 构造一个 LogEntry 把两边都放进去，用户就能用 fields 条件写 src_ip、user 这类标准字段。
func matchFields(cond map[string]interface{}, detail map[string]interface{}) bool {
	if len(cond) == 0 {
		return true
	}
	e := &store.LogEntry{Fields: map[string]interface{}{}}
	for k, v := range detail {
		e.Fields[k] = v
	}
	for k, v := range detail {
		switch k {
		case "事件":
			e.Event = strOf(v)
		case "分类":
			e.Category = strOf(v)
		case "级别":
			e.Severity = strOf(v)
		case "摘要":
			e.Summary = strOf(v)
		case "消息", "原始日志":
			e.Message = strOf(v)
		case "资产IP":
			e.HostIP = strOf(v)
		case "主机":
			e.Hostname = strOf(v)
		case "来源":
			e.Source = strOf(v)
		}
	}
	return store.MatchLogConditions(cond, e)
}

func strOf(v interface{}) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
