package metriclog

import (
	"strings"
	"testing"
	"time"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

func host() *store.Host {
	return &store.Host{ID: "h-1", Hostname: "app-01", AgentVersion: "1.3.8", Mode: "agent"}
}

func sample(base time.Time, off int, cpu, mem, disk float64) *store.Metric {
	return &store.Metric{
		HostID: "h-1", TS: base.Add(time.Duration(off) * time.Second),
		CPUPct: cpu, MemPct: mem, SwapPct: 1, Load1: 0.5, Load5: 0.4, Load15: 0.3,
		DiskPct: disk, NetRxBps: 2048, NetTxBps: 512, ProcNum: 200,
		Details: &store.Details{
			CPUCount: 8, MemTotal: 16 << 30, UptimeSec: 86400, TCPConns: 42,
			Disks: []store.DiskInfo{{Mount: "/", UsedPct: 61.5}, {Mount: "/data", UsedPct: 88.0}},
		},
	}
}

// 一个窗口只产出一条汇总，平均值与峰值都要对，字段名必须是指标标准名。
func TestRollupProducesOneEntryPerWindow(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	s := NewSink(60 * time.Second)

	if e := s.Add(host(), sample(base, 0, 10, 40, 60)); e != nil {
		t.Fatalf("窗口没满就产出了日志：%v", e.Message)
	}
	if e := s.Add(host(), sample(base, 30, 20, 50, 61)); e != nil {
		t.Fatalf("窗口没满就产出了日志：%v", e.Message)
	}
	// 60s 边界：窗口填满后应产出，且包含前面累积的两个点
	e := s.Add(host(), sample(base, 60, 30, 60, 62))
	if e == nil {
		t.Fatal("窗口已满却没有产出汇总日志")
	}
	if e.Category != Category || e.Event != EventSnapshot || e.Source != Source {
		t.Errorf("分类/事件/来源不对：%s %s %s", e.Category, e.Event, e.Source)
	}
	if e.Severity != "info" || e.Level != 6 {
		t.Errorf("采样日志级别应为 info/6，实际 %s/%d", e.Severity, e.Level)
	}
	if e.Risk != logparse.RiskDebug {
		t.Errorf("采样日志风险应为调试档 %d，实际 %d", logparse.RiskDebug, e.Risk)
	}
	if e.Hostname != "app-01" || e.HostID != "h-1" {
		t.Errorf("资产信息丢失：%s %s", e.Hostname, e.HostID)
	}

	want := map[string]float64{
		"cpu_pct": 20, "cpu_max_pct": 30,
		"mem_pct": 50, "mem_max_pct": 60,
		"disk_pct": 62, "disk_max_pct": 62,
		"disk_mount_pct": 88,
	}
	for k, v := range want {
		got, ok := e.Fields[k].(float64)
		if !ok {
			t.Errorf("字段 %s 缺失或不是数值：%#v", k, e.Fields[k])
			continue
		}
		if got != v {
			t.Errorf("字段 %s = %v，期望 %v", k, got, v)
		}
	}
	if n, _ := e.Fields["sample_count"].(int); n != 3 {
		t.Errorf("sample_count = %v，期望 3", e.Fields["sample_count"])
	}
	if w, _ := e.Fields["window_s"].(int); w != 60 {
		t.Errorf("window_s = %v，期望 60", e.Fields["window_s"])
	}
	// 峰值分区要选最满的那块盘，不能被平均值盖掉
	if m, _ := e.Fields["disk_mount"].(string); m != "/data" {
		t.Errorf("disk_mount = %v，期望 /data（最满的分区）", e.Fields["disk_mount"])
	}
	if !strings.Contains(e.Message, "CPU") || !strings.Contains(e.Message, "峰值") {
		t.Errorf("摘要不好读：%s", e.Message)
	}
	// 产出一条后窗口要清空，下一批重新计数
	if e2 := s.Add(host(), sample(base, 61, 5, 30, 60)); e2 != nil {
		t.Errorf("窗口未重置：紧接着又产出了日志")
	}
}

// 多台主机的窗口互不干扰，否则 A 的采样会被算进 B 的汇总。
func TestWindowsArePerHost(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	s := NewSink(60 * time.Second)
	h1, h2 := host(), &store.Host{ID: "h-2", Hostname: "db-01"}

	s.Add(h1, sample(base, 0, 90, 40, 60))
	m := sample(base, 10, 10, 10, 10)
	m.HostID = "h-2"
	s.Add(h2, m)

	if e := s.Add(h1, sample(base, 60, 90, 40, 60)); e == nil || e.Hostname != "app-01" {
		t.Fatalf("h-1 的窗口没有独立产出：%v", e)
	}
	// h-2 的窗口只跨了 35 秒，不该被 h-1 的产出带走
	m2 := sample(base, 45, 10, 10, 10)
	m2.HostID = "h-2"
	if e := s.Add(h2, m2); e != nil {
		t.Fatalf("h-2 只攒了 2 个点、窗口未满，不该产出：%v", e)
	}
}

// 关掉功能时 NewSink 返回 nil，调用点不需要写 if：nil 接收者直接返回空。
func TestSinkCanBeDisabled(t *testing.T) {
	s := NewSink(0)
	if s != nil {
		t.Fatal("interval=0 应返回 nil 表示关闭")
	}
	if e := s.Add(host(), sample(time.Now(), 0, 1, 1, 1)); e != nil {
		t.Error("关闭状态下不应产出日志")
	}
	if got := s.Flush(); len(got) != 0 {
		t.Error("关闭状态下 Flush 应返回空")
	}
}
