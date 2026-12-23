package event

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// 运维信号的种类。事件中心的内置订阅（kind=ops）按这些信号做条件匹配：
//
//	{"signal":"cpu","threshold":90}   CPU 使用率 ≥ 90%
//	{"signal":"monitor"}              在线但指标断流 = 监控失效
//
// 之所以不直接复用日志订阅：主机指标是数值序列，用「日志字段比较」写条件
// 会变成一串 fields 数组，运维同事没法维护；单独一类 ops 信号既能让内置项
// 一眼看懂，也能在阈值变化时只改一个数字。
const (
	SignalCPU       = "cpu"         // CPU 使用率
	SignalMem       = "mem"         // 内存使用率
	SignalDisk      = "disk"        // 分区使用率（取最满的那块）
	SignalMonitor   = "monitor"     // 监控失效：主机在线但指标断流
	SignalIfaceDown = "iface_down"  // 网卡异常关闭（物理网口 down）
	SignalHostState = "host_status" // 主机状态异常（失联）
)

// OpsSignal 是一条从主机实时状态推导出来的运维信号。
// 巡检只负责把「当前是什么状态」摊平，是否值得记一条事件由订阅条件决定。
type OpsSignal struct {
	Signal string
	Host   *store.Host
	Value  float64 // 数值型信号（cpu/mem/disk）的比较值，其余为 0
	Group  string  // 归并维度：同一主机同一信号的连续命中合并成一条事件
	Detail map[string]interface{}
}

// OpsOptions 巡检参数。
type OpsOptions struct {
	// MetricStale 指标断流阈值：在线主机最后一次采样早于该时长即视为监控失效。
	MetricStale time.Duration
	// OfflineAfter 心跳超时阈值，仅用于在事件详情里说明判定口径。
	OfflineAfter time.Duration
}

// OpsEnabled 判断是否还有启用的运维订阅，没有就整轮跳过（省掉每台一次的明细查询）。
func (e *Engine) OpsEnabled() (bool, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	any, needDetail := false, false
	for _, s := range e.subs {
		if !s.Enabled || s.Kind != "ops" {
			continue
		}
		any = true
		switch sigList(s.Conditions) {
		case nil: // 没写 signal 表示接受全部信号，用不到明细也要兜底查
			needDetail = true
		default:
			for _, name := range sigList(s.Conditions) {
				if name == SignalDisk || name == SignalIfaceDown || name == SignalMonitor {
					needDetail = true
				}
			}
		}
	}
	return any, needDetail
}

// MonitorOps 由后台巡检（默认 30s 一次）调用：把主机当前状态摊成运维信号投递出去。
// 只投递，不写库——匹配与留痕仍由引擎的单线程 loop 完成，避免与日志链路抢锁。
func (e *Engine) MonitorOps(ctx context.Context, hosts []*store.Host, opt OpsOptions) {
	if e == nil || len(hosts) == 0 {
		return
	}
	any, needDetail := e.OpsEnabled()
	if !any {
		return
	}
	if opt.MetricStale <= 0 {
		opt.MetricStale = 5 * time.Minute
	}
	now := time.Now()

	for _, h := range hosts {
		if h == nil {
			continue
		}
		// 失联只对 Agent 主机成立：Agent 有持续心跳，超时未上报才算掉线；
		// syslog/SNMP 设备只在有日志时才活跃，静默一段时间不代表设备离线，
		// 否则会周期性刷出「主机状态异常」。
		if h.Status != "online" {
			if h.Mode != "agent" {
				continue
			}
			e.Handle("ops", &OpsSignal{
				Signal: SignalHostState, Host: h, Value: 1, Group: h.ID,
				Detail: map[string]interface{}{
					"主机": h.Hostname, "IP": h.IP,
					"状态": "离线（超过 " + humanDur(opt.OfflineAfter) + " 未收到心跳）",
					"最后心跳": timeText(h.LastSeen),
					"检测时间": now.Format("2006-01-02 15:04:05"),
				},
			})
			continue
		}
		// 指标类信号只对 Agent 主机有意义：syslog / snmp 资产本来就没有采样数据，
		// 拿它们算「监控失效」会天天误报。
		if h.Mode != "agent" {
			continue
		}
		sig := &OpsSignal{Host: h, Group: h.ID}
		if h.CPU > 0 {
			sig.Signal, sig.Value = SignalCPU, h.CPU
			sig.Detail = map[string]interface{}{
				"主机": h.Hostname, "IP": h.IP, "指标": "CPU 使用率",
				"当前值": pct(h.CPU), "检测时间": now.Format("2006-01-02 15:04:05"),
			}
			e.Handle("ops", sig)
		}
		if h.Mem > 0 {
			sig = &OpsSignal{Host: h, Group: h.ID, Signal: SignalMem, Value: h.Mem,
				Detail: map[string]interface{}{
					"主机": h.Hostname, "IP": h.IP, "指标": "内存使用率",
					"当前值": pct(h.Mem), "检测时间": now.Format("2006-01-02 15:04:05"),
				}}
			e.Handle("ops", sig)
		}
		if !needDetail {
			continue
		}
		details, lastTS, err := e.st.LatestDetails(ctx, h.ID)
		if err != nil {
			// 一次采样都没有：这就是「监控失效」，不该因为查询失败而漏报。
			e.Handle("ops", &OpsSignal{
				Signal: SignalMonitor, Host: h, Value: 0, Group: h.ID,
				Detail: map[string]interface{}{
					"主机": h.Hostname, "IP": h.IP, "问题": "从未收到性能采样",
					"最后心跳": timeText(h.LastSeen),
					"检测时间": now.Format("2006-01-02 15:04:05"),
				},
			})
			continue
		}
		// 磁盘：取最满的那块分区，比聚合的 disk_pct 更准确（一台机器多块盘时
		// 平均值会把写满的 /data 抹平）。
		if details != nil && len(details.Disks) > 0 {
			worst := details.Disks[0]
			for _, d := range details.Disks {
				if d.UsedPct > worst.UsedPct {
					worst = d
				}
			}
			if worst.UsedPct > 0 {
				e.Handle("ops", &OpsSignal{
					Signal: SignalDisk, Host: h, Value: worst.UsedPct, Group: h.ID + "|" + worst.Mount,
					Detail: map[string]interface{}{
						"主机": h.Hostname, "IP": h.IP, "分区": worst.Mount, "设备": worst.Device,
						"当前值": pct(worst.UsedPct), "容量": gib(worst.Total), "已用": gib(worst.Used),
						"检测时间": now.Format("2006-01-02 15:04:05"),
					},
				})
			}
		}
		// 网卡异常关闭：只看物理网口的 down 状态，虚拟网桥/隧道由 Agent 端过滤。
		if details != nil {
			for _, it := range details.Interfaces {
				if !strings.EqualFold(strings.TrimSpace(it.State), "down") {
					continue
				}
				e.Handle("ops", &OpsSignal{
					Signal: SignalIfaceDown, Host: h, Value: 1, Group: h.ID + "|" + it.Name,
					Detail: map[string]interface{}{
						"主机": h.Hostname, "IP": h.IP, "网口": it.Name, "状态": "down",
						"网口地址": strings.Join(it.Addrs, ", "),
						"检测时间": now.Format("2006-01-02 15:04:05"),
					},
				})
			}
		}
		// 监控失效：心跳还在（Agent 进程活着）但采样断了，说明采集链路出问题。
		if !lastTS.IsZero() && now.Sub(lastTS) > opt.MetricStale {
			e.Handle("ops", &OpsSignal{
				Signal: SignalMonitor, Host: h, Value: now.Sub(lastTS).Seconds(), Group: h.ID,
				Detail: map[string]interface{}{
					"主机": h.Hostname, "IP": h.IP,
					"最后采样": lastTS.Format("2006-01-02 15:04:05"),
					"断流时长": humanDur(now.Sub(lastTS)),
					"最后心跳": timeText(h.LastSeen),
					"检测时间": now.Format("2006-01-02 15:04:05"),
				},
			})
		}
	}
}

// matchOps 判断一条订阅是否接受这个运维信号。条件支持：
//
//	signal    信号名或名字数组（空 = 全部）
//	threshold 数值型信号的下限（cpu/mem/disk 使用率，单位 %）
//	hostname  只盯某台主机
func matchOps(sub *store.EventSubscription, sig *OpsSignal) bool {
	c := sub.Conditions
	if len(sigList(c)) > 0 {
		hit := false
		for _, name := range sigList(c) {
			if strings.EqualFold(strings.TrimSpace(name), sig.Signal) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	if v, _ := c["hostname"].(string); strings.TrimSpace(v) != "" && v != sig.Host.Hostname {
		return false
	}
	if th, ok := toFloat(c["threshold"]); ok && th > 0 {
		// 只有数值型信号参与阈值比较；监控失效/网卡 down 这类是「有即命中」。
		switch sig.Signal {
		case SignalCPU, SignalMem, SignalDisk:
			if sig.Value < th {
				return false
			}
		}
	}
	return true
}

// sigList 取条件里的 signal（兼容字符串与字符串数组两种写法）。
func sigList(c map[string]interface{}) []string {
	if c == nil {
		return nil
	}
	switch v := c["signal"].(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{v}
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func toFloat(v interface{}) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err == nil {
			return f, true
		}
	}
	return 0, false
}

func pct(v float64) string { return fmt.Sprintf("%.1f%%", v) }

func gib(v uint64) string {
	if v <= 0 {
		return "-"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(v)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i <= 1 {
		return fmt.Sprintf("%.0f%s", f, units[i])
	}
	return fmt.Sprintf("%.1f%s", f, units[i])
}

func humanDur(d time.Duration) string {
	if d <= 0 {
		return "0 秒"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	default:
		return fmt.Sprintf("%.1f 小时", d.Hours())
	}
}

func timeText(t *time.Time) string {
	if t == nil {
		return "无"
	}
	return t.Format("2006-01-02 15:04:05")
}
