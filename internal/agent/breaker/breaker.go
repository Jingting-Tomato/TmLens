// Package breaker 实现 Agent 端的熔断保护：
// CPU / 内存 / 网络使用率任一超过阈值就进入熔断，暂停日志上报、把指标采集降频，
// 指标回落后再保持 HoldSec 秒才恢复，避免在临界点反复开关。
package breaker

import (
	"math"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/agent/settings"
)

type Guard struct {
	mu      sync.Mutex
	cfg     settings.Breaker
	open    bool
	reason  string
	value   float64
	limit   float64
	since   time.Time
	until   time.Time
	dropped int64
}

func New(cfg settings.Breaker) *Guard {
	return &Guard{cfg: cfg}
}

// Open 熔断中返回 true，日志通道据此丢弃新日志。
func (g *Guard) Open() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

// AddDropped 累计熔断期间丢弃的日志条数，随心跳上报。
func (g *Guard) AddDropped(n int) {
	if n <= 0 {
		return
	}
	g.mu.Lock()
	g.dropped += int64(n)
	g.mu.Unlock()
}

// Observe 用最新一次采集结果评估熔断状态，返回 "opened" / "closed" 表示状态切换。
func (g *Guard) Observe(cpuPct, memPct, netBps float64) string {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()
	if !g.cfg.Enabled {
		if g.open {
			g.reset()
			return "closed"
		}
		return ""
	}

	netPct := 0.0
	if g.cfg.NetRefMbps > 0 {
		netPct = netBps * 8 / (g.cfg.NetRefMbps * 1e6) * 100
	}

	reason, value, limit := "", 0.0, 0.0
	switch {
	case cpuPct >= g.cfg.CPUPct:
		reason, value, limit = "cpu", cpuPct, g.cfg.CPUPct
	case memPct >= g.cfg.MemPct:
		reason, value, limit = "mem", memPct, g.cfg.MemPct
	case netPct >= g.cfg.NetPct:
		reason, value, limit = "net", netPct, g.cfg.NetPct
	}

	if reason != "" {
		was := g.open
		if !was {
			g.since = now
		}
		g.open = true
		g.reason, g.value, g.limit = reason, round1(value), limit
		g.until = now.Add(time.Duration(g.cfg.HoldSec) * time.Second)
		if !was {
			return "opened"
		}
		return ""
	}

	// 指标已回落：仍要等最短保持时长结束，避免抖动；期间继续观察。
	if g.open && now.Before(g.until) {
		return ""
	}
	if g.open {
		g.reset()
		return "closed"
	}
	return ""
}

func (g *Guard) reset() {
	g.open = false
	g.reason = ""
	g.value = 0
	g.limit = 0
	g.since = time.Time{}
	g.until = time.Time{}
}

// State 供心跳上报，服务端据此在主机列表 / Agent 管理里显示熔断状态。
func (g *Guard) State() map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := map[string]any{
		"enabled":      g.cfg.Enabled,
		"open":         g.open,
		"reason":       g.reason,
		"value":        g.value,
		"limit":        g.limit,
		"cpu_pct":      g.cfg.CPUPct,
		"mem_pct":      g.cfg.MemPct,
		"net_pct":      g.cfg.NetPct,
		"net_ref_mbps": g.cfg.NetRefMbps,
		"hold_sec":     g.cfg.HoldSec,
		"slow_sec":     g.cfg.SlowSec,
		"dropped":      g.dropped,
		"checked_at":   time.Now().Unix(),
	}
	if !g.since.IsZero() {
		st["since"] = g.since.Unix()
		st["until"] = g.until.Unix()
	}
	return st
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
