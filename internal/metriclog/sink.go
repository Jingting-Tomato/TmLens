// Package metriclog 把 Agent 的性能采样汇总成标准日志，写进日志流。
//
// 为什么不直接把 10s 一条的采样当日志写：
//   - 一台机器一天 8640 条，100 台就是 86 万条，日志列表会被指标淹没，
//     而指标曲线本来就有 host_metrics + 主机监控页在管；
//   - 「日志」的语义是离散事件，采样点是有序的数值序列，混在一起后
//     按时间翻日志会变成翻指标，真正的事件反而找不到了。
//
// 所以这里做一级汇总：默认每 60 秒把这段窗口的采样压成一条
// event=metric.snapshot 的日志，保留平均值 + 峰值 + 窗口长度。
// 这样一条日志既能看出「这台机器这段时间什么状态」，又足够稀疏，
// 可以和数据面日志放在同一条时间线上对照。
//
// 字段名与 host_metrics 列名、主机监控页的曲线口径保持一致，
// 事件中心以后要做「CPU 持续高于 90%」这类定制事件时可以直接引用。
package metriclog

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

const (
	// Category 是性能采样日志的技术域，与 security/system/app/network 并列。
	Category = "metric"
	// EventSnapshot 是汇总事件名；后续如果加单独的突增/恢复事件，另起 metric.* 名字。
	EventSnapshot = "metric.snapshot"
	// Source 前缀用 agent: 与文件尾随（/var/log/...）、journald、syslog 区分开，
	// 界面上显示为「Agent 指标」，一眼能看出不是设备推上来的报文。
	Source = "agent:metrics"
)

// Sink 是汇总器。按 host 维护一个累加窗口，窗口满了产出一条日志。
//
// 有意不为每次采样都写库：写库动作由调用方在拿到返回值后统一做，
// 这样入库失败只影响这一批汇总，不会把采样链路拖住。
type Sink struct {
	interval time.Duration

	mu   sync.Mutex
	accs map[string]*acc
}

type acc struct {
	hostID   string
	hostname string
	version  string
	mode     string

	start, last time.Time
	n           int

	cpuSum, memSum, swapSum, diskSum float64
	cpuMax, memMax, diskMax          float64
	load1, load5, load15             float64
	rxSum, txSum                     float64
	procMax, procSum                 int
	connMax                          int

	// 详情快照：取窗口内最后一次上报的静态信息与最忙的分区
	cpuCount   int
	memTotal   int64
	uptime     uint64
	diskMount  string
	diskMountP float64
	disks      []store.DiskInfo // 窗口内最后一次上报的全部分区，供详情卡逐块展示
	// 窗口内最后一次上报的网口明细：详情卡要按网口显示上下行速率，
	// 只有总量（net_rx_bps/net_tx_bps）看不出是哪张网卡在跑流量。
	ifaces []store.IfaceInfo
}

// NewSink 创建汇总器；interval 为 0 或负值表示关闭（返回 nil）。
func NewSink(interval time.Duration) *Sink {
	if interval <= 0 {
		return nil
	}
	return &Sink{interval: interval, accs: map[string]*acc{}}
}

// Add 累积一条采样，窗口满时返回一条待入库的汇总日志（否则返回 nil）。
func (s *Sink) Add(h *store.Host, m *store.Metric) *store.LogEntry {
	if s == nil || h == nil || m == nil {
		return nil
	}
	ts := m.TS
	if ts.IsZero() {
		ts = time.Now()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	a := s.accs[h.ID]
	if a == nil {
		if len(s.accs) > 5000 {
			s.pruneLocked(ts)
		}
		a = &acc{hostID: h.ID, hostname: h.Hostname, start: ts}
		s.accs[h.ID] = a
	}
	// 主机改名/升级后，汇总里的标识用最新的
	a.hostname = h.Hostname
	a.version = h.AgentVersion
	a.mode = h.Mode
	if a.last.Before(ts) {
		a.last = ts
	}

	a.n++
	a.cpuSum += m.CPUPct
	a.memSum += m.MemPct
	a.swapSum += m.SwapPct
	a.diskSum += m.DiskPct
	a.cpuMax = math.Max(a.cpuMax, m.CPUPct)
	a.memMax = math.Max(a.memMax, m.MemPct)
	a.diskMax = math.Max(a.diskMax, m.DiskPct)
	a.load1, a.load5, a.load15 = m.Load1, m.Load5, m.Load15
	a.rxSum += m.NetRxBps
	a.txSum += m.NetTxBps
	a.procSum += m.ProcNum
	a.procMax = maxInt(a.procMax, m.ProcNum)
	if m.Details != nil {
		a.cpuCount = m.Details.CPUCount
		if m.Details.MemTotal > 0 {
			a.memTotal = int64(m.Details.MemTotal)
		}
		if m.Details.UptimeSec > 0 {
			a.uptime = m.Details.UptimeSec
		}
		a.connMax = maxInt(a.connMax, m.Details.TCPConns)
		// 保留全部分区：详情卡要逐块列出 /、/boot、/data 的使用率，
		// 不能只留一个「最满分区」（早期只写一个，用户会以为机器只有一块盘）。
		if len(m.Details.Disks) > 0 {
			a.disks = m.Details.Disks
		}
		if len(m.Details.Interfaces) > 0 {
			a.ifaces = m.Details.Interfaces
		}
		for _, d := range m.Details.Disks {
			if d.UsedPct > a.diskMountP {
				a.diskMountP, a.diskMount = d.UsedPct, d.Mount
			}
		}
	}

	if a.last.Sub(a.start) < s.interval {
		return nil
	}
	delete(s.accs, h.ID)
	return buildEntry(a)
}

// Flush 把仍在窗口内的累加结果全部产出（进程退出或切换配置时用）。
func (s *Sink) Flush() []*store.LogEntry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*store.LogEntry, 0, len(s.accs))
	for k, a := range s.accs {
		if a.n > 0 {
			out = append(out, buildEntry(a))
		}
		delete(s.accs, k)
	}
	return out
}

// pruneLocked 清掉长时间没上报的主机，避免下线机器把内存占着。
func (s *Sink) pruneLocked(now time.Time) {
	cut := now.Add(-10 * time.Minute)
	for k, a := range s.accs {
		if a.last.Before(cut) {
			delete(s.accs, k)
		}
	}
}

func buildEntry(a *acc) *store.LogEntry {
	n := float64(a.n)
	cpu := a.cpuSum / n
	mem := a.memSum / n
	swap := a.swapSum / n
	disk := math.Max(a.diskSum/n, a.diskMax)
	rx := a.rxSum / n
	tx := a.txSum / n
	window := int(a.last.Sub(a.start).Seconds())
	if window <= 0 {
		window = 1
	}

	fields := map[string]interface{}{
		// —— 与 host_metrics 同名的标准指标 ——
		"cpu_pct":    round1(cpu),
		"mem_pct":    round1(mem),
		"swap_pct":   round1(swap),
		"load1":      round2(a.load1),
		"load5":      round2(a.load5),
		"load15":     round2(a.load15),
		"disk_pct":   round1(disk),
		"net_rx_bps": round0(rx),
		"net_tx_bps": round0(tx),
		"proc_count": int(math.Round(float64(a.procSum) / n)),
		// —— 峰值：平均值会把 3 秒的尖刺抹平，定制事件要看峰值 ——
		"cpu_max_pct":  round1(a.cpuMax),
		"mem_max_pct":  round1(a.memMax),
		"disk_max_pct": round1(a.diskMax),
		"proc_max":     a.procMax,
		// —— 窗口元信息：让人知道这条统计覆盖了多久、几个点 ——
		"window_s":     window,
		"sample_count": a.n,
	}
	// 静态信息有就带，缺了不占位（老版本 Agent 不报 details）
	if a.cpuCount > 0 {
		fields["cpu_count"] = a.cpuCount
	}
	if a.memTotal > 0 {
		fields["mem_total_mb"] = a.memTotal / 1024 / 1024
	}
	if a.uptime > 0 {
		fields["uptime_s"] = a.uptime
	}
	if a.connMax > 0 {
		fields["tcp_conns"] = a.connMax
	}
	if a.diskMount != "" {
		fields["disk_mount"] = a.diskMount
		fields["disk_mount_pct"] = round1(a.diskMountP)
	}
	// 全部分区明细：每块盘单独的使用率与容量，供详情卡逐块展示。
	// 用 JSON 字符串存一个字段，避免给动态 fields 引入嵌套数组类型。
	if len(a.disks) > 0 {
		parts := make([]map[string]interface{}, 0, len(a.disks))
		for _, d := range a.disks {
			parts = append(parts, map[string]interface{}{
				"mount": d.Mount, "device": d.Device, "fstype": d.FSType,
				"total": d.Total, "used": d.Used, "pct": round1(d.UsedPct),
			})
		}
		if b, err := json.Marshal(parts); err == nil {
			fields["disk_parts"] = string(b)
		}
	}
	// 网口明细：逐口上下行速率，详情卡按网口展示（总量之外能看出是哪张卡在跑）。
	// 和 disk_parts 一样用 JSON 字符串，避免给动态 fields 引入嵌套数组。
	if len(a.ifaces) > 0 {
		list := make([]map[string]interface{}, 0, len(a.ifaces))
		for _, it := range a.ifaces {
			list = append(list, map[string]interface{}{
				"name": it.Name, "state": it.State, "addr": ifaceAddr(it.Addrs),
				"rx_bps": round0(it.RxBps), "tx_bps": round0(it.TxBps),
			})
		}
		if b, err := json.Marshal(list); err == nil {
			fields["net_ifaces"] = string(b)
		}
	}
	if a.version != "" {
		fields["agent_version"] = a.version
	}
	if a.mode != "" {
		fields["agent_mode"] = a.mode
	}

	msg := fmt.Sprintf("CPU %s（峰值 %s）· 内存 %s · 磁盘 %s%s · 负载 %s · 网络 ↓%s ↑%s · 进程 %d · %d 点/%ds",
		pct(cpu), pct(a.cpuMax), pct(mem), pct(disk),
		mountSuffix(a.diskMount), num(a.load1, 2),
		rate(rx), rate(tx), int(math.Round(float64(a.procSum)/n)), a.n, window)

	return &store.LogEntry{
		TS:       a.last,
		HostID:   a.hostID,
		Hostname: a.hostname,
		Source:   Source,
		Category: Category,
		// 采样本身是例行数据，不是设备报的错：级别压到「1 调试」，
		// 默认列表里不会盖过真正的事件（severity 仍按 info 存，供溯源）。
		Severity: "info",
		Level:    6,
		Risk:     logparse.RiskDebug,
		App:      "loglens-agent",
		Event:    EventSnapshot,
		Message:  msg,
		Summary:  msg,
		Fields:   fields,
	}
}

func pct(v float64) string { return fmt.Sprintf("%.1f%%", v) }

func mountSuffix(m string) string {
	if m == "" {
		return ""
	}
	return "(" + m + ")"
}

func num(v float64, p int) string {
	return fmt.Sprintf("%.*f", p, v)
}

// rate 把 bps 换成按量级自适应的 B/s、KB/s、MB/s，避免接口里一串 0。
func rate(bps float64) string {
	switch {
	case bps >= 1024*1024:
		return fmt.Sprintf("%.1fMB/s", bps/1024/1024)
	case bps >= 1024:
		return fmt.Sprintf("%.1fKB/s", bps/1024)
	default:
		return fmt.Sprintf("%.0fB/s", bps)
	}
}

func round0(f float64) float64 { return math.Round(f) }
func round1(f float64) float64 { return math.Round(f*10) / 10 }
func round2(f float64) float64 { return math.Round(f*100) / 100 }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ifaceAddr 取网口的首个地址。部分 Agent 上报的 addrs 元素本身是
// `{"addr":"10.0.0.28/24"}` 这样的 JSON 文本（gopsutil 地址对象的二次编码），
// 直接塞进字段里会出现嵌套转义，这里拆出真正的地址文本。
func ifaceAddr(addrs []string) string {
	if len(addrs) == 0 {
		return ""
	}
	a := addrs[0]
	if strings.HasPrefix(strings.TrimSpace(a), "{") {
		var o struct {
			Addr string `json:"addr"`
		}
		if err := json.Unmarshal([]byte(a), &o); err == nil && o.Addr != "" {
			return o.Addr
		}
	}
	return a
}
