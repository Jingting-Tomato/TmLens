// 机器指纹：许可申请与授权绑定的唯一依据。
//
// 取值优先级刻意做成「越稳定越靠前」：
//  1. Linux 的 /etc/machine-id（装系统时生成，重装才变）
//  2. DMI 产品 UUID（物理机/虚拟机都稳定）
//  3. 主机名 + 物理网卡 MAC（兜底，Windows/macOS 走这条）
//
// 不使用容器 ID、内网 IP 这类一重启就变的信息，否则客户每次重启都要重新申请授权。
package license

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"sort"
	"strings"
)

// MachineCode 返回形如 ABCD-1234-5678-9ABC 的本机指纹。
func MachineCode() string {
	seed := ""

	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id", "/sys/class/dmi/id/product_uuid"} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if v := strings.TrimSpace(string(b)); v != "" {
			seed = "id:" + v
			break
		}
	}

	if seed == "" {
		h, _ := os.Hostname()
		seed = "host:" + strings.ToLower(h)
		if macs := physicalMACs(); len(macs) > 0 {
			seed += "|" + strings.Join(macs, ",")
		}
	}

	sum := sha256.Sum256([]byte(seed))
	s := strings.ToUpper(hex.EncodeToString(sum[:8]))
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// SerialNumber 返回对外使用的短序列号，格式 TMLXXXXXXXX（11 位，无分隔符）。
//
// 它由机器码再做一次 SHA256 派生（加固定盐，避免与机器码直接互推），
// 取 40 bit 用 Crockford Base32 编码成 8 位：去掉了 I/L/O/U，避免人工抄写时认错。
// 机器码变了序列号才会变；同一台机器每次结果一致。
// 序列号只用于工单和许可对账，不参与验签，因此格式调整不影响已签发的许可。
func SerialNumber() string {
	sum := sha256.Sum256([]byte("tmlens-serial:" + MachineCode()))
	v := uint64(sum[0])<<32 | uint64(sum[1])<<24 | uint64(sum[2])<<16 |
		uint64(sum[3])<<8 | uint64(sum[4])
	var out [8]byte
	for i := 7; i >= 0; i-- {
		out[i] = serialAlphabet[v&31]
		v >>= 5
	}
	return "TML" + string(out[:])
}

// Crockford Base32：去掉 I、L、O、U，避免 0/O、1/I/L 混淆。
const serialAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// physicalMACs 取物理网卡地址并排序，保证同一台机器每次得到相同顺序。
// 虚拟网卡（docker / veth / br- / tap / tun）会在重启后换地址，必须排除。
func physicalMACs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, it := range ifaces {
		if it.Flags&net.FlagLoopback != 0 || len(it.HardwareAddr) == 0 {
			continue
		}
		n := strings.ToLower(it.Name)
		if strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "veth") ||
			strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "virbr") ||
			strings.HasPrefix(n, "tap") || strings.HasPrefix(n, "tun") ||
			strings.HasPrefix(n, "zt") || strings.HasPrefix(n, "wg") {
			continue
		}
		out = append(out, it.HardwareAddr.String())
	}
	sort.Strings(out)
	return out
}
