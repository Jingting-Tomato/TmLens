// Package settings 定义 Agent 的采集配置与熔断保护参数。
// 服务端（默认配置 / 下发指令 / 安装脚本）与 Agent 端共用同一份结构，
// 避免两边字段名漂移导致"配置发出去了但没生效"。
package settings

import "encoding/json"

// Breaker 熔断保护：任一指标超过阈值即暂停日志上报，指标降频采集，
// 持续 HoldSec 秒后重新评估，指标回落后自动恢复。
type Breaker struct {
	Enabled    bool    `json:"enabled"`
	CPUPct     float64 `json:"cpu_pct"`      // CPU 使用率阈值（%）
	MemPct     float64 `json:"mem_pct"`      // 内存使用率阈值（%）
	NetPct     float64 `json:"net_pct"`      // 网络使用率阈值（%，相对参考带宽）
	NetRefMbps float64 `json:"net_ref_mbps"` // 参考带宽（Mbps），用于把收发速率折算成百分比
	HoldSec    int     `json:"hold_sec"`     // 熔断最短保持时长（秒）
	SlowSec    int     `json:"slow_sec"`     // 熔断期间指标采集间隔（秒）
}

// Journal 读取 systemd journal 的配置。
type Journal struct {
	Enabled bool     `json:"enabled"`
	Units   []string `json:"units"`
}

// Agent 是可由平台统一下发的采集配置集合。
type Agent struct {
	IntervalSec   int      `json:"interval_sec"`
	HeartbeatSec  int      `json:"heartbeat_sec"`
	LogPaths      []string `json:"log_paths"`
	Journal       Journal  `json:"journal"`
	WindowsEvents []string `json:"windows_events"`
	Breaker       Breaker  `json:"breaker"`
	// 主机监控采集白名单：非空时只采集列出的挂载点 / 网口；
	// 空切片表示采集全部（默认行为，兼容老配置）。
	DiskMounts []string `json:"disk_mounts"`
	Interfaces []string `json:"interfaces"`
}

// Defaults 是平台未做任何配置时的出厂值：10 秒指标、30 秒心跳，
// 熔断默认开启，CPU / 内存 90%、网络 80%，熔断后指标降到 30 秒一次。
func Defaults() Agent {
	return Agent{
		IntervalSec:   10,
		HeartbeatSec:  30,
		LogPaths:      []string{},
		Journal:       Journal{Enabled: false, Units: []string{}},
		WindowsEvents: []string{},
		DiskMounts:    []string{}, // 空=采集所有分区
		Interfaces:    []string{}, // 空=采集所有网口
		Breaker: Breaker{
			Enabled: true, CPUPct: 90, MemPct: 90, NetPct: 80,
			NetRefMbps: 1000, HoldSec: 120, SlowSec: 30,
		},
	}
}

// Normalize 把越界值收回到合理区间，避免误填 0 或负数把 Agent 卡死。
func (a *Agent) Normalize() {
	if a.IntervalSec < 2 {
		a.IntervalSec = 10
	}
	if a.IntervalSec > 3600 {
		a.IntervalSec = 3600
	}
	if a.HeartbeatSec < 10 {
		a.HeartbeatSec = 30
	}
	if a.HeartbeatSec > 3600 {
		a.HeartbeatSec = 3600
	}
	if a.LogPaths == nil {
		a.LogPaths = []string{}
	}
	if a.WindowsEvents == nil {
		a.WindowsEvents = []string{}
	}
	if a.Journal.Units == nil {
		a.Journal.Units = []string{}
	}
	if a.DiskMounts == nil {
		a.DiskMounts = []string{}
	}
	if a.Interfaces == nil {
		a.Interfaces = []string{}
	}
	b := &a.Breaker
	if b.CPUPct <= 0 || b.CPUPct > 100 {
		b.CPUPct = 90
	}
	if b.MemPct <= 0 || b.MemPct > 100 {
		b.MemPct = 90
	}
	if b.NetPct <= 0 || b.NetPct > 100 {
		b.NetPct = 80
	}
	if b.NetRefMbps <= 0 {
		b.NetRefMbps = 1000
	}
	if b.HoldSec < 10 {
		b.HoldSec = 120
	}
	if b.HoldSec > 3600 {
		b.HoldSec = 3600
	}
	if b.SlowSec < 5 {
		b.SlowSec = 30
	}
	if b.SlowSec > 3600 {
		b.SlowSec = 3600
	}
	if b.SlowSec < a.IntervalSec {
		b.SlowSec = a.IntervalSec
	}
}

// Payload 转成下发指令用的 map，和 AgentPanel 手工下发的结构完全一致。
func (a Agent) Payload() map[string]any {
	raw, _ := json.Marshal(a)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}
