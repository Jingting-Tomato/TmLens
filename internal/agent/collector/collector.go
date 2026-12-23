// Package collector 采集宿主机 CPU / 内存 / 磁盘 / 网卡接口 / 负载 / 进程等指标。
// 依赖 gopsutil，同一份代码可运行在 Linux / Windows / macOS。
package collector

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	gnet "github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
)

type Sample struct {
	TS       float64   `json:"ts"`
	CPUPct   float64   `json:"cpu_pct"`
	MemPct   float64   `json:"mem_pct"`
	SwapPct  float64   `json:"swap_pct"`
	Load1    float64   `json:"load1"`
	Load5    float64   `json:"load5"`
	Load15   float64   `json:"load15"`
	DiskPct  float64   `json:"disk_pct"`
	NetRxBps float64   `json:"net_rx_bps"`
	NetTxBps float64   `json:"net_tx_bps"`
	ProcNum  int       `json:"proc_count"`
	Details  *Details  `json:"details"`
}

type Details struct {
	CPUCount   int         `json:"cpu_count"`
	MemTotal   uint64      `json:"mem_total"`
	MemUsed    uint64      `json:"mem_used"`
	SwapTotal  uint64      `json:"swap_total"`
	UptimeSec  uint64      `json:"uptime_s"`
	BootTime   int64       `json:"boot_time"`
	CorePct    []float64   `json:"core_pct"`
	Disks      []DiskInfo  `json:"disks"`
	Interfaces []IfaceInfo `json:"interfaces"`
	TopProcs   []ProcInfo  `json:"top_procs"`
	TCPConns   int         `json:"tcp_conns"`
}

type DiskInfo struct {
	Device  string  `json:"device"`
	Mount   string  `json:"mount"`
	FSType  string  `json:"fstype"`
	Total   uint64  `json:"total"`
	Used    uint64  `json:"used"`
	UsedPct float64 `json:"used_pct"`
}

type IfaceInfo struct {
	Name    string   `json:"name"`
	MAC     string   `json:"mac"`
	MTU     int      `json:"mtu"`
	State   string   `json:"state"`
	Addrs   []string `json:"addrs"`
	RxBytes uint64   `json:"rx_bytes"`
	TxBytes uint64   `json:"tx_bytes"`
	RxBps   float64  `json:"rx_bps"`
	TxBps   float64  `json:"tx_bps"`
}

type ProcInfo struct {
	PID  int32   `json:"pid"`
	Name string  `json:"name"`
	CPU  float64 `json:"cpu"`
	RSS  uint64  `json:"rss"`
	User string  `json:"user"`
}

type Collector struct {
	mu       sync.Mutex
	lastNet  map[string]gnet.IOCountersStat
	lastTime time.Time
	// 分区挂载点 / 网口白名单：空表示采集全部。
	diskFilter map[string]bool
	ifaceFilter map[string]bool
}

func New() *Collector {
	return &Collector{
		lastNet:     map[string]gnet.IOCountersStat{},
		diskFilter:  map[string]bool{},
		ifaceFilter: map[string]bool{},
	}
}

// SetFilter 设置采集白名单。空切片=采集全部（默认），非空时只保留列出的挂载点/网口。
// 主指标（disk_pct / net_rx_bps / net_tx_bps）也按过滤后的项计算，保证概况与明细一致。
func (c *Collector) SetFilter(diskMounts, ifaces []string) {
	c.diskFilter = map[string]bool{}
	for _, m := range diskMounts {
		if m = strings.TrimSpace(m); m != "" {
			c.diskFilter[m] = true
		}
	}
	c.ifaceFilter = map[string]bool{}
	for _, n := range ifaces {
		if n = strings.TrimSpace(n); n != "" {
			c.ifaceFilter[n] = true
		}
	}
}

func (c *Collector) wantDisk(mount string) bool {
	return len(c.diskFilter) == 0 || c.diskFilter[mount]
}

func (c *Collector) wantIface(name string) bool {
	return len(c.ifaceFilter) == 0 || c.ifaceFilter[name]
}

// Collect 采集一次快照。首次调用时网络速率会返回 0。
func (c *Collector) Collect() *Sample {
	now := time.Now()
	s := &Sample{TS: float64(now.UnixNano()) / 1e9, Details: &Details{}}

	if n, err := cpu.Counts(true); err == nil {
		s.Details.CPUCount = n
	}
	if p, err := cpu.Percent(0, false); err == nil && len(p) > 0 {
		s.CPUPct = round2(p[0])
	}
	if per, err := cpu.Percent(0, true); err == nil {
		for _, v := range per {
			s.Details.CorePct = append(s.Details.CorePct, round2(v))
		}
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		s.MemPct = round2(vm.UsedPercent)
		s.Details.MemTotal = vm.Total
		s.Details.MemUsed = vm.Used
	}
	if sw, err := mem.SwapMemory(); err == nil && sw.Total > 0 {
		s.SwapPct = round2(sw.UsedPercent)
		s.Details.SwapTotal = sw.Total
	}
	if avg, err := load.Avg(); err == nil {
		s.Load1, s.Load5, s.Load15 = round2(avg.Load1), round2(avg.Load5), round2(avg.Load15)
	}
	if hi, err := host.Info(); err == nil {
		s.Details.UptimeSec = hi.Uptime
		s.Details.BootTime = int64(hi.BootTime)
	}
	if cnt, err := process.Processes(); err == nil {
		s.ProcNum = len(cnt)
	}
	if conns, err := gnet.Connections("tcp"); err == nil {
		s.Details.TCPConns = len(conns)
	}

	// 磁盘：过滤虚拟文件系统，取使用率最高的作为主指标
	if parts, err := disk.Partitions(false); err == nil {
		maxPct := 0.0
		for _, p := range parts {
			if skipFS(p.Fstype) || !c.wantDisk(p.Mountpoint) {
				continue
			}
			u, err := disk.Usage(p.Mountpoint)
			if err != nil || u.Total == 0 {
				continue
			}
			s.Details.Disks = append(s.Details.Disks, DiskInfo{
				Device: p.Device, Mount: p.Mountpoint, FSType: p.Fstype,
				Total: u.Total, Used: u.Used, UsedPct: round2(u.UsedPercent),
			})
			if u.UsedPercent > maxPct {
				maxPct = u.UsedPercent
			}
		}
		s.DiskPct = round2(maxPct)
	}

	// 网卡接口：地址、状态、累计流量与实时速率
	c.mu.Lock()
	elapsed := now.Sub(c.lastTime).Seconds()
	ifaces, _ := gnet.Interfaces()
	counters, _ := gnet.IOCounters(true)
	counterMap := map[string]gnet.IOCountersStat{}
	for _, ct := range counters {
		counterMap[ct.Name] = ct
	}
	var rxTotal, txTotal float64
	for _, ifc := range ifaces {
		state := ifaceState(ifc.Flags)
		// 没有地址的网口通常是 docker/veth 之类的虚拟设备，历史上直接跳过。
		// 但物理网口被关掉（down）时也没有地址，而那恰恰是「网卡异常关闭」
		// 要报的情况——所以物理网口的 down 状态必须上报，否则平台永远看不到。
		if len(ifc.Addrs) == 0 && !(state == "down" && isPhysicalIface(ifc.Name, ifc.HardwareAddr)) {
			continue
		}
		if !c.wantIface(ifc.Name) {
			continue
		}
		addrs := make([]string, 0, len(ifc.Addrs))
		for _, a := range ifc.Addrs {
			addrs = append(addrs, a.String())
		}
		info := IfaceInfo{
			Name: ifc.Name, MAC: ifc.HardwareAddr, MTU: ifc.MTU,
			State: state, Addrs: addrs,
		}
		if ct, ok := counterMap[ifc.Name]; ok {
			info.RxBytes, info.TxBytes = ct.BytesRecv, ct.BytesSent
			if prev, ok2 := c.lastNet[ifc.Name]; ok2 && elapsed > 0 {
				info.RxBps = round2(float64(ct.BytesRecv-prev.BytesRecv) / elapsed)
				info.TxBps = round2(float64(ct.BytesSent-prev.BytesSent) / elapsed)
			}
			rxTotal += info.RxBps
			txTotal += info.TxBps
		}
		s.Details.Interfaces = append(s.Details.Interfaces, info)
	}
	c.lastNet = counterMap
	c.lastTime = now
	c.mu.Unlock()
	s.NetRxBps = round2(rxTotal)
	s.NetTxBps = round2(txTotal)

	s.Details.TopProcs = topProcs(10)
	return s
}

func skipFS(fs string) bool {
	switch strings.ToLower(fs) {
	case "tmpfs", "devtmpfs", "overlay", "squashfs", "proc", "sysfs", "cgroup", "cgroup2",
		"devpts", "ramfs", "autofs", "nsfs", "iso9660", "fuse.gvfsd-fuse":
		return true
	}
	return false
}

// isPhysicalIface 判断是不是一块「应该报状态」的物理网口。
// 判据只有两条：有 MAC 地址，且名字不是常见的虚拟设备前缀
// （docker/veth/br-/virbr/tun/tap/kube 这些即使没有地址也一直存在，
// 把它们当网卡异常关闭报出去只会制造噪音）。
func isPhysicalIface(name, mac string) bool {
	if mac == "" {
		return false
	}
	lower := strings.ToLower(name)
	for _, p := range []string{"lo", "docker", "veth", "br-", "virbr", "vnet", "tun",
		"tap", "ip6tnl", "sit", "flannel", "cni", "kube", "nodelocaldns", "cali"} {
		if strings.HasPrefix(lower, p) {
			return false
		}
	}
	return true
}

func ifaceState(flags []string) string {
	for _, f := range flags {
		switch strings.ToLower(f) {
		case "up":
			return "up"
		case "down":
			return "down"
		}
	}
	return "unknown"
}

func topProcs(n int) []ProcInfo {
	procs, err := process.Processes()
	if err != nil {
		return nil
	}
	out := make([]ProcInfo, 0, len(procs))
	for _, p := range procs {
		name, err := p.Name()
		if err != nil || name == "" {
			continue
		}
		cpuPct, _ := p.CPUPercent()
		memInfo, _ := p.MemoryInfo()
		var rss uint64
		if memInfo != nil {
			rss = memInfo.RSS
		}
		user, _ := p.Username()
		out = append(out, ProcInfo{PID: p.Pid, Name: name, CPU: round2(cpuPct), RSS: rss, User: user})
	}
	// 前端可切换 CPU/内存排序并展开 Top10，因此两种维度都要各取前 n 再按 PID 合并去重，
	// 否则只上报 CPU 前 n 时，切到内存排序拿到的是“CPU 前 n 里内存最高的”，并不是真正的内存榜。
	byCPU := append([]ProcInfo(nil), out...)
	sort.Slice(byCPU, func(i, j int) bool { return byCPU[i].CPU > byCPU[j].CPU })
	byMem := append([]ProcInfo(nil), out...)
	sort.Slice(byMem, func(i, j int) bool { return byMem[i].RSS > byMem[j].RSS })

	seen := make(map[int32]bool, n*2)
	res := make([]ProcInfo, 0, n*2)
	for _, list := range [][]ProcInfo{byCPU, byMem} {
		for i, p := range list {
			if i >= n {
				break
			}
			if seen[p.PID] {
				continue
			}
			seen[p.PID] = true
			res = append(res, p)
		}
	}
	return res
}

// HostInfo 返回注册所需的静态信息。
func HostInfo() map[string]string {
	hi, err := host.Info()
	if err != nil {
		return map[string]string{"os": "linux", "os_name": "", "arch": "", "kernel": ""}
	}
	return map[string]string{
		"hostname": hi.Hostname,
		"os":       hi.OS,
		"os_name":  strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion),
		"arch":     hi.KernelArch,
		"kernel":   hi.KernelVersion,
	}
}

func round2(f float64) float64 {
	return float64(int64(f*100+0.5)) / 100
}
