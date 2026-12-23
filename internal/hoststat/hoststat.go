// Package hoststat 采集「平台自身所在宿主机」的实时资源占用。
//
// 与 Agent 的 collector 不同，这里只需要 CPU / 内存 / 数据盘三项，
// 且每 5 秒被 Web 轮询一次，因此做了短周期缓存，避免多个浏览器标签页
// 同时打开时把 gopsutil 打爆。
package hoststat

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	netstat "github.com/shirou/gopsutil/v3/net"
)

type Stat struct {
	Hostname  string  `json:"hostname"`
	Platform  string  `json:"platform"`
	Cores     int     `json:"cores"`
	UptimeSec uint64  `json:"uptime_s"`
	Load1     float64 `json:"load1"`
	CPUPct    float64 `json:"cpu_pct"`
	MemTotal  uint64  `json:"mem_total"`
	MemUsed   uint64  `json:"mem_used"`
	MemPct    float64 `json:"mem_pct"`
	DiskMount string  `json:"disk_mount"`
	DiskTotal uint64  `json:"disk_total"`
	DiskUsed  uint64  `json:"disk_used"`
	DiskPct   float64 `json:"disk_pct"`
	// 磁盘 IO：数据盘实时读写速率（字节/秒）与按介质估算的参考上限。
	DiskReadBps  float64 `json:"disk_read_bps"`
	DiskWriteBps float64 `json:"disk_write_bps"`
	DiskRefBps   float64 `json:"disk_ref_bps"`  // 参考上限，0 表示无法判断
	DiskIOMedia  string  `json:"disk_io_media"` // HDD / SSD / NVMe / 未知
	DiskIOPct    float64 `json:"disk_io_pct"`   // (读+写)/参考上限，可能 >100
	NetPct    float64 `json:"net_pct"`
	NetRxBps  float64 `json:"net_rx_bps"`
	NetTxBps  float64 `json:"net_tx_bps"`
	TS        int64   `json:"ts"`
}

type Sampler struct {
	mu       sync.Mutex
	dataDir  string
	last     *Stat
	lastTime time.Time
	// 网络速率需要两次采样相减；首次调用只记基线，不产生百分比。
	lastRx, lastTx uint64
	lastNetAt      time.Time
	linkBps        float64
	// 磁盘 IO 速率同样需要两次采样相减。
	lastRead, lastWrite uint64
	lastDiskAt          time.Time
	diskRefBps          float64
	diskMedia           string
}

// New 创建采样器。dataDir 用来判断「数据盘」是哪一块（归档目录通常也在这块盘上）。
func New(dataDir string) *Sampler {
	return &Sampler{dataDir: dataDir}
}

// Snapshot 返回 2 秒内的缓存快照，首次调用无缓存时现场采集。
func (s *Sampler) Snapshot() Stat {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil && time.Since(s.lastTime) < 2*time.Second {
		return *s.last
	}
	st := s.collect()
	s.last, s.lastTime = &st, time.Now()
	return st
}

// linkBandwidth 从 sysfs 读取物理网卡标称速率（字节/秒）。
// 非 Linux 或读不到时按 1Gbps 估算，仅用于展示网络使用率。
func linkBandwidth() float64 {
	entries, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return 1e9
	}
	var total float64
	for _, e := range entries {
		name := e.Name()
		if name == "lo" || strings.HasPrefix(name, "veth") ||
			strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/sys/class/net", name, "speed"))
		if err != nil {
			continue
		}
		mbps, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err == nil && mbps > 0 {
			total += float64(mbps) * 1e6 / 8
		}
	}
	if total <= 0 {
		return 1e9
	}
	return total
}

func (s *Sampler) collect() Stat {
	st := Stat{TS: time.Now().Unix()}

	if hi, err := host.Info(); err == nil {
		st.Hostname = hi.Hostname
		st.Platform = strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion)
		st.UptimeSec = hi.Uptime
	}
	if n, err := cpu.Counts(true); err == nil {
		st.Cores = n
	}
	if p, err := cpu.Percent(0, false); err == nil && len(p) > 0 {
		st.CPUPct = round1(p[0])
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		st.MemTotal, st.MemUsed, st.MemPct = vm.Total, vm.Used, round1(vm.UsedPercent)
	}
	if avg, err := load.Avg(); err == nil {
		st.Load1 = round1(avg.Load1)
	}

	// 网络使用率：取所有物理网卡的合计吞吐，除以网卡标称带宽。
	// 首次采样只记基线，之后按两次采样间隔算出每秒收发字节。
	var rx, tx uint64
	if cs, err := netstat.IOCounters(true); err == nil {
		for _, c := range cs {
			if c.Name == "lo" || strings.HasPrefix(c.Name, "lo") ||
				strings.HasPrefix(c.Name, "veth") || strings.HasPrefix(c.Name, "docker") ||
				strings.HasPrefix(c.Name, "br-") {
				continue
			}
			rx += c.BytesRecv
			tx += c.BytesSent
		}
	}
	now := time.Now()
	if !s.lastNetAt.IsZero() && s.lastRx <= rx && s.lastTx <= tx {
		if sec := now.Sub(s.lastNetAt).Seconds(); sec >= 0.2 {
			st.NetRxBps = round1(float64(rx-s.lastRx) / sec)
			st.NetTxBps = round1(float64(tx-s.lastTx) / sec)
		}
	}
	if s.linkBps <= 0 {
		s.linkBps = linkBandwidth()
	}
	if s.linkBps > 0 {
		st.NetPct = round1((st.NetRxBps + st.NetTxBps) / s.linkBps * 100)
		if st.NetPct > 100 {
			st.NetPct = 100
		}
	}
	s.lastRx, s.lastTx, s.lastNetAt = rx, tx, now

	// 数据盘：找挂载点最长且是数据目录前缀的那一块，找不到就退回根分区
	mount := longestMount(s.dataDir)
	if u, err := disk.Usage(mount); err == nil && u.Total > 0 {
		st.DiskMount = mount
		st.DiskTotal, st.DiskUsed, st.DiskPct = u.Total, u.Used, round1(u.UsedPercent)
	} else if u, err := disk.Usage("/"); err == nil && u.Total > 0 {
		st.DiskMount = "/"
		st.DiskTotal, st.DiskUsed, st.DiskPct = u.Total, u.Used, round1(u.UsedPercent)
	}

	// 磁盘 IO：合计所有真实磁盘（排除回环/内存盘）的读写字节，两次采样相减算速率。
	var read, write uint64
	if cs, err := disk.IOCounters(); err == nil {
		for _, c := range cs {
			n := strings.ToLower(c.Name)
			if strings.HasPrefix(n, "lo") || strings.HasPrefix(n, "ram") ||
				strings.HasPrefix(n, "tmpfs") || n == "sr0" {
				continue
			}
			read += c.ReadBytes
			write += c.WriteBytes
		}
	}
	ioNow := time.Now()
	if !s.lastDiskAt.IsZero() && s.lastRead <= read && s.lastWrite <= write {
		if sec := ioNow.Sub(s.lastDiskAt).Seconds(); sec >= 0.2 {
			st.DiskReadBps = round1(float64(read-s.lastRead) / sec)
			st.DiskWriteBps = round1(float64(write-s.lastWrite) / sec)
		}
	}
	s.lastRead, s.lastWrite, s.lastDiskAt = read, write, ioNow
	if s.diskMedia == "" {
		s.diskMedia, s.diskRefBps = diskMediaAndRef(st.DiskMount)
	}
	st.DiskIOMedia, st.DiskRefBps = s.diskMedia, s.diskRefBps
	if st.DiskRefBps > 0 {
		st.DiskIOPct = round1((st.DiskReadBps + st.DiskWriteBps) / st.DiskRefBps * 100)
	}
	return st
}

// diskMediaAndRef 按介质类型给一个参考吞吐上限（字节/秒），用于把实时 IO 折算成水位百分比。
// 这是估算基准而非实测上限：虚拟机/云盘读不到硬件标称值，只能按介质给出量级参考。
// 优先级：NVMe > SSD > HDD；rotational=0 视为 SSD，=1 视为机械盘。
func diskMediaAndRef(mount string) (string, float64) {
	media, ref := "", 0.0
	dev := diskBackingDevice(mount)
	if dev != "" {
		rotPath := filepath.Join("/sys/block", dev, "queue", "rotational")
		if b, err := os.ReadFile(rotPath); err == nil {
			if strings.TrimSpace(string(b)) == "0" {
				// NVMe 设备名以 nvme 开头，其余非旋转盘按 SATA SSD 估。
				if strings.HasPrefix(dev, "nvme") {
					media, ref = "NVMe SSD", 2000*1024*1024
				} else {
					media, ref = "SSD", 550*1024*1024
				}
			} else {
				media, ref = "机械盘", 180*1024*1024
			}
		}
	}
	if media == "" {
		media, ref = "未知", 0
	}
	return media, ref
}

// diskBackingDevice 把挂载点映射到 /sys/block 下的设备名（处理 LVM dm-* 与分区）。
func diskBackingDevice(mount string) string {
	if mount == "" {
		return ""
	}
	parts, err := disk.Partitions(false)
	if err != nil {
		return ""
	}
	dev := ""
	for _, p := range parts {
		if strings.TrimRight(p.Mountpoint, "/") == strings.TrimRight(mount, "/") {
			dev = strings.TrimSpace(p.Device)
			break
		}
	}
	if dev == "" {
		return ""
	}
	base := filepath.Base(dev)
	// LVM 设备 dm-0 本身就是 /sys/block 下的名字，直接返回。
	if strings.HasPrefix(base, "dm-") {
		return base
	}
	// /dev/sda1 -> sda；/dev/nvme0n1p1 -> nvme0n1
	if strings.HasPrefix(base, "nvme") {
		return regexp.MustCompile(`p\d+$`).ReplaceAllString(base, "")
	}
	return regexp.MustCompile(`\d+$`).ReplaceAllString(base, "")
}

func longestMount(dir string) string {
	if dir == "" {
		return "/"
	}
	dir = strings.TrimRight(dir, "/")
	parts, err := disk.Partitions(false)
	if err != nil {
		return "/"
	}
	best := "/"
	for _, p := range parts {
		m := strings.TrimRight(p.Mountpoint, "/")
		if m == "" {
			m = "/"
		}
		// Windows 盘符不区分大小写
		if strings.HasPrefix(strings.ToLower(dir), strings.ToLower(m)) &&
			len(m) >= len(best) {
			best = m
		}
	}
	if best == "" {
		return "/"
	}
	return best
}

func round1(f float64) float64 {
	return float64(int64(f*10+0.5)) / 10
}
