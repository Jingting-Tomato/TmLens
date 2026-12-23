// Package forward 把入库的日志实时转发给第三方系统（SIEM、数据湖、Kafka）。
//
// 设计取舍：
//   - 转发是旁路，绝不能拖慢入库。入口 Push 只做一次非阻塞投递，
//     队列满就丢并计数 —— 丢转发比丢入库的代价小得多。
//   - 每个目标独立 goroutine + 独立队列，一个目标网络抖动不影响其他目标。
//   - 过滤放在目标自己的 goroutine 里做，主路径不承担任何判断成本。
package forward

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/store"
)

const (
	queueSize = 256 // 每个目标的待发批次上限
	batchMax  = 200 // 一次最多合并多少条
)

type counter struct {
	sent   int64
	failed int64
	err    string
}

// Manager 管理所有转发目标。
type Manager struct {
	st *store.Store

	mu    sync.RWMutex
	items []*runner
	state map[int64]*counter

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type runner struct {
	tgt *store.ForwardTarget
	ch  chan []*store.LogEntry
}

// New 创建转发器并启动后台协程。
func New(ctx context.Context, st *store.Store, targets []*store.ForwardTarget) *Manager {
	c, cancel := context.WithCancel(ctx)
	m := &Manager{st: st, state: map[int64]*counter{}, ctx: c, cancel: cancel}
	m.apply(targets)
	m.wg.Add(1)
	go m.loopFlushStats()
	return m
}

// Reload 目标变更后重建路由（页面保存时调用）。
func (m *Manager) Reload(targets []*store.ForwardTarget) {
	m.apply(targets)
}

// Push 把一批日志投递给所有启用中的目标，永不阻塞调用方。
func (m *Manager) Push(entries []*store.LogEntry) {
	if len(entries) == 0 {
		return
	}
	m.mu.RLock()
	items := m.items
	m.mu.RUnlock()
	if len(items) == 0 {
		return
	}
	for _, r := range items {
		select {
		case r.ch <- entries:
		default:
			// 队列满：这条目标已经跟不上了，计数后丢弃
			m.bump(r.tgt.ID, 0, int64(len(entries)), "发送队列已满，部分批次被丢弃")
		}
	}
}

// Stats 返回运行期统计（供接口展示实时情况）。
func (m *Manager) Stats() map[int64]map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[int64]map[string]interface{}{}
	for id, c := range m.state {
		out[id] = map[string]interface{}{"sent": c.sent, "failed": c.failed, "error": c.err}
	}
	return out
}

// Close 停止所有转发协程。
func (m *Manager) Close() {
	m.cancel()
	m.wg.Wait()
}

func (m *Manager) apply(targets []*store.ForwardTarget) {
	m.mu.Lock()
	m.items = m.items[:0]
	m.mu.Unlock()

	next := make([]*runner, 0, len(targets))
	for _, t := range targets {
		if !t.Enabled || t.Addr == "" {
			continue
		}
		r := &runner{tgt: t, ch: make(chan []*store.LogEntry, queueSize)}
		next = append(next, r)
		m.mu.Lock()
		if _, ok := m.state[t.ID]; !ok {
			m.state[t.ID] = &counter{}
		}
		m.mu.Unlock()
		m.wg.Add(1)
		go m.run(r)
	}
	m.mu.Lock()
	m.items = next
	m.mu.Unlock()
}

func (m *Manager) run(r *runner) {
	defer m.wg.Done()
	for {
		select {
		case <-m.ctx.Done():
			return
		case batch := <-r.ch:
			m.dispatch(r, batch)
		}
	}
}

func (m *Manager) dispatch(r *runner, entries []*store.LogEntry) {
	filtered := filterEntries(entries, r.tgt)
	if len(filtered) == 0 {
		return
	}
	if len(filtered) > batchMax {
		filtered = filtered[:batchMax]
	}

	ctx, cancel := context.WithTimeout(m.ctx, 8*time.Second)
	defer cancel()

	var err error
	var n int
	switch r.tgt.Kind {
	case "kafka":
		n, err = sendKafka(ctx, r.tgt, filtered)
	default:
		n, err = sendSyslog(ctx, r.tgt, filtered)
	}
	if err != nil {
		m.bump(r.tgt.ID, int64(n), int64(len(filtered)-n), err.Error())
		if !strings.Contains(err.Error(), "queue") {
			log.Printf("[forward] %s 发送失败: %v", r.tgt.Name, err)
		}
		return
	}
	m.bump(r.tgt.ID, int64(n), 0, "")
}

func (m *Manager) bump(id int64, sent, failed int64, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.state[id]
	if !ok {
		c = &counter{}
		m.state[id] = c
	}
	c.sent += sent
	c.failed += failed
	if errMsg != "" {
		c.err = errMsg
	} else if sent > 0 {
		c.err = ""
	}
}

// loopFlushStats 每 30 秒把计数写回数据库，避免每批都写库。
func (m *Manager) loopFlushStats() {
	defer m.wg.Done()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			m.flush()
			return
		case <-t.C:
			m.flush()
		}
	}
}

func (m *Manager) flush() {
	m.mu.Lock()
	sent := map[int64]int64{}
	failed := map[int64]int64{}
	errs := map[int64]string{}
	for id, c := range m.state {
		if c.sent > 0 {
			sent[id] = c.sent
		}
		if c.failed > 0 {
			failed[id] = c.failed
		}
		if c.err != "" {
			errs[id] = c.err
		}
		c.sent, c.failed = 0, 0
	}
	m.mu.Unlock()
	if len(sent) == 0 && len(failed) == 0 && len(errs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.st.BumpForwardStats(ctx, sent, failed, errs); err != nil {
		log.Printf("[forward] 统计写库失败: %v", err)
	}
}

// ---------- 过滤与格式化 ----------

var sevRank = map[string]int{
	"emergency": 0, "alert": 1, "critical": 2, "error": 3,
	"warning": 4, "notice": 5, "info": 6, "debug": 7,
}

func filterEntries(entries []*store.LogEntry, t *store.ForwardTarget) []*store.LogEntry {
	cats := map[string]bool{}
	for _, c := range strings.Split(t.FilterCategory, ",") {
		if c = strings.TrimSpace(c); c != "" {
			cats[c] = true
		}
	}
	minRank := 99
	if t.FilterMinSev != "" {
		if r, ok := sevRank[t.FilterMinSev]; ok {
			minRank = r
		}
	}
	if len(cats) == 0 && minRank == 99 {
		return entries
	}
	out := make([]*store.LogEntry, 0, len(entries))
	for _, e := range entries {
		if len(cats) > 0 && !cats[e.Category] {
			continue
		}
		if r, ok := sevRank[e.Severity]; ok && r > minRank {
			continue
		}
		out = append(out, e)
	}
	return out
}

// formatLine 按目标配置生成一条待发送内容（不含结尾换行）。
func formatLine(t *store.ForwardTarget, e *store.LogEntry) string {
	switch strings.ToLower(t.Format) {
	case "rfc5424":
		host := e.Hostname
		if host == "" {
			host = "-"
		}
		app := e.App
		if app == "" {
			app = "-"
		}
		msg := strings.ReplaceAll(e.Message, "\n", " ")
		return fmt.Sprintf("<%d>1 %s %s %s - - - %s",
			facilityPRI(e), e.TS.Format(time.RFC3339), host, app, msg)
	case "raw":
		return e.Raw
	default: // json
		return toJSON(e)
	}
}

func facilityPRI(e *store.LogEntry) int {
	fac := 1 // user
	if e.Facility != "" {
		switch strings.ToLower(e.Facility) {
		case "kern":
			fac = 0
		case "user":
			fac = 1
		case "mail":
			fac = 2
		case "daemon":
			fac = 3
		case "auth", "security":
			fac = 4
		case "syslog":
			fac = 5
		case "local0":
			fac = 16
		case "local1":
			fac = 17
		case "local2":
			fac = 18
		case "local3":
			fac = 19
		case "local4":
			fac = 20
		case "local5":
			fac = 21
		case "local6":
			fac = 22
		case "local7":
			fac = 23
		}
	}
	lv := e.Level
	if lv < 0 || lv > 7 {
		lv = 6
	}
	return fac*8 + lv
}
