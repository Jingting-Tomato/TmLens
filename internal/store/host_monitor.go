package store

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
)

// ErrInvalidMonitorKind 默认项类型只能是 disk / iface。
var ErrInvalidMonitorKind = errors.New("invalid monitor default kind")

// SetHostMonitorDefault 分别设置默认磁盘挂载点或默认网口；value 为空表示恢复自识别。
// 只更新对应字段，避免设置网口时把已保存的磁盘配置清掉。
func (s *Store) SetHostMonitorDefault(ctx context.Context, hostID, kind, value string) error {
	var q string
	switch kind {
	case "disk":
		q = `INSERT INTO host_monitor_defaults(host_id, disk_mount, disk_manual, updated_at)
			VALUES($1::uuid, $2, ($2 <> ''), now())
			ON CONFLICT (host_id) DO UPDATE SET
				disk_mount = EXCLUDED.disk_mount,
				disk_manual = EXCLUDED.disk_manual,
				updated_at = now()`
	case "iface":
		q = `INSERT INTO host_monitor_defaults(host_id, iface_name, iface_manual, updated_at)
			VALUES($1::uuid, $2, ($2 <> ''), now())
			ON CONFLICT (host_id) DO UPDATE SET
				iface_name = EXCLUDED.iface_name,
				iface_manual = EXCLUDED.iface_manual,
				updated_at = now()`
	default:
		return ErrInvalidMonitorKind
	}
	_, err := s.Pool.Exec(ctx, q, hostID, value)
	return err
}

// ApplyMonitorDisplay 按默认项（手动优先、否则自识别）重算主机列表 / 概况里
// 展示的磁盘使用率与网络吞吐。Agent 上报的原始值保留在指标表里，用于告警。
func ApplyMonitorDisplay(h *Host, rawDetails []byte) {
	if len(rawDetails) == 0 {
		return
	}
	var d Details
	if err := json.Unmarshal(rawDetails, &d); err != nil {
		return
	}
	mount, diskManual := pickDefaultDisk(&d, h.MonitorDefaults.DiskMount)
	iface, ifaceManual := pickDefaultIface(&d, h.MonitorDefaults.IfaceName)
	h.MonitorDefaults = MonitorDefaults{
		DiskMount: mount, IfaceName: iface,
		DiskManual: diskManual, IfaceManual: ifaceManual,
	}
	for _, x := range d.Disks {
		if x.Mount == mount {
			h.Disk = x.UsedPct
			break
		}
	}
	for _, x := range d.Interfaces {
		if x.Name == iface {
			h.NetRx, h.NetTx = x.RxBps, x.TxBps
			break
		}
	}
}

func pickDefaultDisk(d *Details, preferred string) (string, bool) {
	if preferred != "" {
		return preferred, true
	}
	if len(d.Disks) == 0 {
		return "", false
	}
	for _, x := range d.Disks {
		if x.Mount == "/" {
			return "/", false
		}
	}
	best := d.Disks[0]
	for _, x := range d.Disks[1:] {
		if x.Total > best.Total {
			best = x
		}
	}
	return best.Mount, false
}

func pickDefaultIface(d *Details, preferred string) (string, bool) {
	if preferred != "" {
		return preferred, true
	}
	if len(d.Interfaces) == 0 {
		return "", false
	}
	for _, x := range d.Interfaces {
		if isPhysicalIface(x.Name) && x.State == "up" && hasRoutableAddr(x.Addrs) {
			return x.Name, false
		}
	}
	for _, x := range d.Interfaces {
		if isPhysicalIface(x.Name) && x.State == "up" {
			return x.Name, false
		}
	}
	for _, x := range d.Interfaces {
		if isPhysicalIface(x.Name) {
			return x.Name, false
		}
	}
	return d.Interfaces[0].Name, false
}

func isPhysicalIface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	for _, p := range []string{
		"lo", "docker", "veth", "br-", "virbr", "flannel", "cni",
		"tun", "tap", "dummy", "sit", "vboxnet", "vmnet", "kube-ipvs",
	} {
		if strings.HasPrefix(n, p) {
			return false
		}
	}
	return true
}

func hasRoutableAddr(addrs []string) bool {
	for _, a := range addrs {
		ip := net.ParseIP(strings.SplitN(a, "/", 2)[0])
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			continue
		}
		return true
	}
	return false
}
