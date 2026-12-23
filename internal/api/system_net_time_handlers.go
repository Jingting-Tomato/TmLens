package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 平台管理「网络设置」与服务状态「时间设置」的后端。
// 所有可能改动宿主机的操作都通过 sudoers 白名单里的 /usr/local/bin/tmlens-sysops 执行，
// 脚本内部对参数做二次校验；本文件只负责权限、参数、状态合并与审计。

const (
	sysopsBin = "/usr/local/bin/tmlens-sysops"
	// netmapFile 由安装时的 tmlens-netnames.sh 生成，内容 {"旧名":"eth0",...}。
	// 网卡改成 eth0/eth1 后，已保存的网口属性（按旧名存）要按它迁移。
	netmapFile = "/etc/loglens/netname-map.json"
)

// loadNetNameMap 读取旧名→新名映射；文件不存在或格式错误时返回空表。
func loadNetNameMap() map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(netmapFile)
	if err != nil {
		return out
	}
	var m map[string]string
	if json.Unmarshal(b, &m) == nil {
		for k, v := range m {
			if k != "" && v != "" {
				out[k] = v
			}
		}
	}
	return out
}

// migrateIfaceName 把保存的旧网卡名换成当前生效的新名。
func migrateIfaceName(name string, nameMap map[string]string) string {
	if v, ok := nameMap[name]; ok {
		return v
	}
	return name
}

// sysops 以 root 权限运行受控脚本；参数由调用方构造，脚本自身再做白名单校验。
func sysops(args ...string) (string, error) {
	cmd := exec.Command("sudo", append([]string{"-n", sysopsBin}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// ---------- 网络设置 ----------

type netIFace struct {
	Name    string   `json:"name"`
	MAC     string   `json:"mac"`
	State   string   `json:"state"`
	Speed   int      `json:"speed"`
	Duplex  string   `json:"duplex"`  // 双工模式：full / half / -
	Port    string   `json:"port"`    // 端口类型：电口 (RJ45) / 光口 (SFP) / unknown（已不在界面展示）
	IPs     string   `json:"ips"`
	Kind    string   `json:"kind"`    // bond / ethernet，用于界面区分链路聚合
	Roles   []string `json:"roles"` // 可多选：mgmt 管理口 / biz 业务口，允许两者同时存在
	Role    string   `json:"role"`  // 兼容旧前端：取第一个属性
	Default bool     `json:"default"`
	Enabled bool     `json:"enabled"` // 接口开关，缺省为开启
}

// netBond 是一条链路聚合配置（bond）。IP 配置存在 bond 自己的 netplan 文件里，
// 与普通网口分开维护：bonds 与 ethernets 是 netplan 的两个段，混在一起会互相覆盖。
type netBond struct {
	Name    string   `json:"name"`
	Mode    string   `json:"mode"`
	Members []string `json:"members"`
	Addr    string   `json:"addr"` // dhcp 或 CIDR
	State   string   `json:"state"`
	IPs     string   `json:"ips"`
}

type netPolicyRoute struct {
	From  string `json:"from"`  // 源网段 CIDR，空 = 任意
	To    string `json:"to"`    // 目的网段 CIDR，空 = default
	Via   string `json:"via"`   // 下一跳 IP
	Iface string `json:"iface"` // 出接口
	Table int    `json:"table"` // 路由表编号
}

type netSettings struct {
	Roles   map[string][]string `json:"roles"`   // iface -> [mgmt, biz]
	Default string              `json:"default"` // 默认网口名
	Enabled map[string]bool     `json:"enabled"` // iface -> 是否启用，缺省视为启用
	Routes  []netPolicyRoute    `json:"routes"`  // 策略路由
}

func roleHas(v []string, want string) bool {
	for _, x := range v {
		if x == want {
			return true
		}
	}
	return false
}

// 兼容旧数据：早期一个网口只存一个字符串（"mgmt"/"biz"），现在存数组。
// 同时兼容 {"v": {...}} 包裹写法。
func netSettingsFromRaw(raw []byte) (netSettings, bool) {
	var wrap struct{ V json.RawMessage `json:"v"` }
	if jsonUnmarshal(raw, &wrap) == nil && len(wrap.V) > 0 {
		raw = wrap.V
	}
	var obj struct {
		Roles   map[string]json.RawMessage `json:"roles"`
		Default string                     `json:"default"`
		Enabled map[string]bool            `json:"enabled"`
		Routes  []netPolicyRoute           `json:"routes"`
	}
	if jsonUnmarshal(raw, &obj) != nil || obj.Roles == nil {
		return netSettings{}, false
	}
	out := netSettings{Roles: map[string][]string{}, Default: obj.Default, Enabled: obj.Enabled, Routes: obj.Routes}
	for k, v := range obj.Roles {
		var arr []string
		if jsonUnmarshal(v, &arr) == nil {
			for _, x := range arr {
				if x == "mgmt" || x == "biz" {
					out.Roles[k] = append(out.Roles[k], x)
				}
			}
			continue
		}
		var s string
		if jsonUnmarshal(v, &s) == nil && (s == "mgmt" || s == "biz") {
			out.Roles[k] = []string{s}
		}
	}
	return out, true
}

func (s *Server) netSettings(ctx context.Context) netSettings {
	cfg := netSettings{Roles: map[string][]string{}}
	if raw, err := s.Store.GetSetting(ctx, "network_ports"); err == nil {
		if v, ok := netSettingsFromRaw(raw); ok {
			cfg = v
		}
	}
	// 网卡被规范化为 eth0/eth1 后，迁移已保存的旧网卡名属性。
	nameMap := loadNetNameMap()
	if len(nameMap) > 0 {
		roles := map[string][]string{}
		for k, v := range cfg.Roles {
			roles[migrateIfaceName(k, nameMap)] = v
		}
		cfg.Roles = roles
		cfg.Default = migrateIfaceName(cfg.Default, nameMap)
		if len(cfg.Enabled) > 0 {
			en := map[string]bool{}
			for k, v := range cfg.Enabled {
				en[migrateIfaceName(k, nameMap)] = v
			}
			cfg.Enabled = en
		}
	}
	return cfg
}

// 默认属性：默认网口视作管理口，其余业务口；用户保存后以保存值为准。
func defaultRoleFor(name, def string) []string {
	if name == def {
		return []string{"mgmt"}
	}
	return []string{"biz"}
}

// listBonds 读取受控脚本登记的 bond 配置（每行：名称|模式|成员|地址|状态|IP）。
func listBonds() []netBond {
	out := []netBond{}
	raw, err := sysops("net-bond-list")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(raw, "\n") {
		p := strings.Split(strings.TrimSpace(line), "|")
		if len(p) < 4 || p[0] == "" {
			continue
		}
		b := netBond{Name: p[0], Mode: p[1], Addr: p[3]}
		for _, m := range strings.Split(p[2], ",") {
			if m = strings.TrimSpace(m); m != "" {
				b.Members = append(b.Members, m)
			}
		}
		if len(p) > 4 {
			b.State = p[4]
		}
		if len(p) > 5 {
			b.IPs = p[5]
		}
		out = append(out, b)
	}
	return out
}

func (s *Server) handleNetworkGet(w http.ResponseWriter, r *http.Request) {
	cfg := s.netSettings(r.Context())
	outRaw, err := sysops("net-list")
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取网卡失败: "+outRaw)
		return
	}
	bonds := listBonds()
	bondName := map[string]bool{}
	for _, b := range bonds {
		bondName[b.Name] = true
	}
	ifaces := []netIFace{}
	nameMap := loadNetNameMap()
	for _, line := range strings.Split(outRaw, "\n") {
		p := strings.Split(line, "|")
		if len(p) < 5 {
			continue
		}
		speed := 0
		fmt.Sscanf(p[3], "%d", &speed)
		// 兼容旧版 5 段输出：duplex/port 缺省时留空。
		duplex, port := "", ""
		if len(p) >= 6 {
			duplex = p[5]
		}
		if len(p) >= 7 {
			port = p[6]
		}
		name := migrateIfaceName(p[0], nameMap)
		roles := cfg.Roles[name]
		if len(roles) == 0 {
			roles = defaultRoleFor(name, cfg.Default)
		}
		enabled := true
		if v, ok := cfg.Enabled[name]; ok {
			enabled = v
		}
		kind := "ethernet"
		if bondName[name] {
			kind = "bond"
		}
		ifaces = append(ifaces, netIFace{
			Name: name, MAC: p[1], State: p[2], Speed: speed, Duplex: duplex, Port: port, IPs: p[4],
			Kind: kind, Roles: roles, Role: roles[0], Default: cfg.Default == name, Enabled: enabled,
		})
	}
	sort.Slice(ifaces, func(i, j int) bool { return ifaces[i].Name < ifaces[j].Name })
	plan, _ := sysops("net-plan")
	ok(w, map[string]interface{}{
		"interfaces": ifaces,
		"bonds":      bonds,
		"bond_modes": bondModes,
		"plan":       plan,
		"roles":      cfg.Roles,
		"default":    cfg.Default,
		"enabled":    cfg.Enabled,
		"routes":     cfg.Routes,
	})
}

var (
	reCIDR     = regexp.MustCompile(`^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$`)
	reIPv4     = regexp.MustCompile(`^([0-9]{1,3}\.){3}[0-9]{1,3}$`)
	reIf       = regexp.MustCompile(`^(eth|ens|eno|enp|enx|wlan|wl|bond|br|vlan)[A-Za-z0-9_.-]{0,20}$`)
	reBondName = regexp.MustCompile(`^bond[0-9]{1,3}$`)
)

// bond 模式白名单：与受控脚本保持一致，避免把未知参数写进 netplan。
var bondModes = map[string]string{
	"active-backup": "主备（一块断另一块立刻接管）",
	"802.3ad":       "动态聚合（LACP，需交换机配合）",
	"balance-rr":    "轮询（逐包轮流发送）",
	"balance-xor":   "异或均衡（按源/目的地址散列）",
	"balance-tlb":   "发送负载均衡（无需交换机配置）",
	"balance-alb":   "自适应负载均衡",
	"broadcast":     "广播（所有成员同时发，容错）",
}

func validBondMode(m string) bool {
	_, ok := bondModes[m]
	return ok
}

func validDNSServer(v string) bool {
	return reIPv4.MatchString(v) || regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`).MatchString(v)
}

// POST /api/system/network —— 保存角色/默认网口，或执行改 IP / 改 DHCP / 应用配置。
func (s *Server) handleNetworkPost(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Fnos {
		fail(w, http.StatusForbidden, "飞牛版由飞牛系统管理网络，应用内不可修改")
		return
	}
	var in struct {
		Action  string                     `json:"action"`  // save | set-ip | set-dhcp | apply | reset
		Roles   map[string]json.RawMessage `json:"roles"`   // iface -> ["mgmt","biz"]，兼容旧的单字符串
		Default string                     `json:"default"` // 默认网口
		Enabled map[string]bool            `json:"enabled"` // 接口开关
		Routes  []netPolicyRoute           `json:"routes"`  // 策略路由
		Iface   string                     `json:"iface"`
		CIDR    string                     `json:"cidr"`
		Gateway string                     `json:"gateway"`
		DNS     []string                   `json:"dns"`
		// bond（链路聚合）：action=bond-create 时用 Name/Mode/Members/BondAddr
		Name     string   `json:"name"`
		Mode     string   `json:"mode"`
		Members  []string `json:"members"`
		BondAddr string   `json:"bond_addr"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	ctx := r.Context()
	user := currentUser(r).Username
	ip := clientIP(r)

	// save：只存角色/默认网口，不碰系统网络
	if in.Action == "" || in.Action == "save" {
		roles := map[string][]string{}
		for k, v := range in.Roles {
			if !reIf.MatchString(k) {
				fail(w, http.StatusBadRequest, "网口角色参数不合法")
				return
			}
			var arr []string
			if jsonUnmarshal(v, &arr) == nil {
				for _, x := range arr {
					if x != "mgmt" && x != "biz" {
						fail(w, http.StatusBadRequest, "网口属性只能是管理或业务")
						return
					}
					if !roleHas(roles[k], x) {
						roles[k] = append(roles[k], x)
					}
				}
				continue
			}
			// 兼容旧版单选字符串
			var one string
			if jsonUnmarshal(v, &one) != nil || (one != "mgmt" && one != "biz") {
				fail(w, http.StatusBadRequest, "网口属性只能是管理或业务")
				return
			}
			roles[k] = []string{one}
		}
		if in.Default != "" && !roleHas(roles[in.Default], "mgmt") {
			fail(w, http.StatusBadRequest, "默认网口必须是管理口")
			return
		}
		hasMgmt := false
		for _, v := range roles {
			if roleHas(v, "mgmt") {
				hasMgmt = true
				break
			}
		}
		if !hasMgmt {
			fail(w, http.StatusBadRequest, "至少保留一个管理口，避免无法登录设备")
			return
		}
		// 接口开关：缺省视为开启；校验只接受合法网卡名，避免构造出注入脚本的参数。
		enabled := map[string]bool{}
		for k, v := range in.Enabled {
			if !reIf.MatchString(k) {
				fail(w, http.StatusBadRequest, "接口开关参数不合法")
				return
			}
			enabled[k] = v
		}
		// 策略路由：逐条校验后交给受控脚本写 netplan，失败不写库，避免界面与实际配置不一致。
		routes := in.Routes
		reCIDRFull := regexp.MustCompile(`^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$`)
		for _, rt := range routes {
			if rt.From != "" && !reCIDRFull.MatchString(rt.From) {
				fail(w, http.StatusBadRequest, "源网段格式不正确: "+rt.From)
				return
			}
			if rt.To != "" && !reCIDRFull.MatchString(rt.To) {
				fail(w, http.StatusBadRequest, "目的网段格式不正确: "+rt.To)
				return
			}
			if rt.Via != "" && !reIPv4.MatchString(rt.Via) {
				fail(w, http.StatusBadRequest, "下一跳地址不合法: "+rt.Via)
				return
			}
			if rt.Iface != "" && !reIf.MatchString(rt.Iface) {
				fail(w, http.StatusBadRequest, "出接口不合法: "+rt.Iface)
				return
			}
			if rt.Table < 0 || rt.Table > 65535 {
				fail(w, http.StatusBadRequest, "路由表编号不合法")
				return
			}
		}
		args := []string{"net-routes"}
		if len(routes) == 0 {
			args = append(args, "EMPTY")
		} else {
			for _, rt := range routes {
				args = append(args, fmt.Sprintf("%s|%s|%s|%s|%d", rt.From, rt.To, rt.Via, rt.Iface, rt.Table))
			}
		}
		if outRaw, err := sysops(args...); err != nil {
			fail(w, http.StatusBadGateway, "写入策略路由失败: "+outRaw)
			return
		}
		// 应用接口开关：禁止关闭默认口或任何管理口，避免把自己锁在外面。
		for k, v := range enabled {
			if !v && (k == in.Default || roleHas(roles[k], "mgmt")) {
				fail(w, http.StatusBadRequest, "管理口与默认网口不能关闭")
				return
			}
		}
		cfg := netSettings{Roles: roles, Default: in.Default, Enabled: enabled, Routes: routes}
		if err := s.Store.SetSetting(ctx, "network_ports", cfg); err != nil {
			fail(w, http.StatusInternalServerError, "保存网口属性失败: "+err.Error())
			return
		}
		// 保存后逐个应用开关；失败只告警不回滚配置（配置本身有效，可再次应用）。
		for k, v := range enabled {
			mode := "off"
			if v { mode = "on" }
			if outRaw, err := sysops("net-toggle", k, mode); err != nil {
				message := "接口 " + k + " 开关应用失败: " + outRaw
				s.Store.Audit(ctx, user, "system.network.toggle_fail", ip, map[string]interface{}{"iface": k, "error": message})
			}
		}
		s.Store.Audit(ctx, user, "system.network.save", ip, map[string]interface{}{
			"roles": roles, "default": in.Default, "enabled": enabled, "routes": routes,
		})
		ok(w, map[string]interface{}{"message": "网口属性与策略路由已保存，点「应用配置」生效"})
		return
	}

	// bond（链路聚合）：单独处理，因为它的地址不在 99-loglens.yaml 里。
	if in.Action == "bond-create" || in.Action == "bond-delete" {
		if !reBondName.MatchString(in.Name) {
			fail(w, http.StatusBadRequest, "bond 名称不合法（形如 bond0）")
			return
		}
		args := []string{}
		if in.Action == "bond-delete" {
			args = []string{"net-bond-delete", in.Name}
		} else {
			if !validBondMode(in.Mode) {
				fail(w, http.StatusBadRequest, "不支持的 bond 模式: "+in.Mode)
				return
			}
			members := []string{}
			seen := map[string]bool{}
			for _, m := range in.Members {
				m = strings.TrimSpace(m)
				if m == "" {
					continue
				}
				if !reIf.MatchString(m) || strings.HasPrefix(m, "bond") {
					fail(w, http.StatusBadRequest, "成员网口不合法: "+m)
					return
				}
				if seen[m] {
					fail(w, http.StatusBadRequest, "成员网口重复: "+m)
					return
				}
				seen[m] = true
				members = append(members, m)
			}
			if len(members) < 2 {
				fail(w, http.StatusBadRequest, "bond 至少需要两个成员网口")
				return
			}
			addr := strings.TrimSpace(in.BondAddr)
			if addr == "" {
				addr = "dhcp"
			}
			if addr != "dhcp" && !reCIDR.MatchString(addr) {
				fail(w, http.StatusBadRequest, "bond 地址需为 dhcp 或 CIDR 格式，如 10.0.0.28/24")
				return
			}
			if in.Gateway != "" && !reIPv4.MatchString(in.Gateway) {
				fail(w, http.StatusBadRequest, "网关地址不合法")
				return
			}
			dns := []string{}
			for _, d := range in.DNS {
				if d = strings.TrimSpace(d); d == "" {
					continue
				}
				if !validDNSServer(d) {
					fail(w, http.StatusBadRequest, "DNS 地址不合法: "+d)
					return
				}
				dns = append(dns, d)
			}
			args = append([]string{"net-bond-save", in.Name, in.Mode, strings.Join(members, ","), addr, in.Gateway}, dns...)
		}
		outRaw, err := sysops(args...)
		if err != nil {
			fail(w, http.StatusBadGateway, "写入 bond 配置失败: "+outRaw)
			return
		}
		s.Store.Audit(ctx, user, "system.network."+in.Action, ip, map[string]interface{}{
			"name": in.Name, "mode": in.Mode, "members": in.Members, "addr": in.BondAddr,
		})
		ok(w, map[string]interface{}{"message": outRaw, "output": outRaw})
		return
	}

	// 以下动作都会改动系统网络：必须带合法网卡名
	if !reIf.MatchString(in.Iface) {
		fail(w, http.StatusBadRequest, "网卡名不合法")
		return
	}
	args := []string{}
	switch in.Action {
	case "set-ip":
		if !reCIDR.MatchString(in.CIDR) {
			fail(w, http.StatusBadRequest, "IP 需使用 CIDR 格式，如 10.0.0.28/24")
			return
		}
		if in.Gateway != "" && !reIPv4.MatchString(in.Gateway) {
			fail(w, http.StatusBadRequest, "网关地址不合法")
			return
		}
		dns := []string{}
		for _, d := range in.DNS {
			d = strings.TrimSpace(d)
			if d == "" {
				continue
			}
			if !validDNSServer(d) {
				fail(w, http.StatusBadRequest, "DNS 地址不合法: "+d)
				return
			}
			dns = append(dns, d)
		}
		args = append([]string{"net-ip", in.Iface, in.CIDR, in.Gateway}, dns...)
	case "set-dhcp":
		args = []string{"net-dhcp", in.Iface}
	case "apply":
		args = []string{"net-apply"}
	case "reset":
		args = []string{"net-dhcp", in.Iface}
	default:
		fail(w, http.StatusBadRequest, "不支持的操作")
		return
	}
	out, err := sysops(args...)
	if err != nil {
		fail(w, http.StatusBadGateway, "系统指令执行失败: "+out)
		return
	}
	s.Store.Audit(ctx, user, "system.network."+in.Action, ip, map[string]interface{}{
		"iface": in.Iface, "cidr": in.CIDR, "gateway": in.Gateway, "dns": in.DNS,
	})
	ok(w, map[string]interface{}{"message": out, "output": out})
}

// ---------- 网络探测（Ping / Telnet / 抓包） ----------

var (
	reProbeHost = regexp.MustCompile(`^[A-Za-z0-9._-]{1,253}$`)
	reProbeFilter = regexp.MustCompile(`^[A-Za-z0-9_.=:/() -]{0,200}$`)
	rePacketLoss = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)% packet loss`)
	rePingAvg    = regexp.MustCompile(`rtt min/avg/max/mdev = [0-9.]+/([0-9.]+)/`)
)

// POST /api/system/network/probe —— 只读探测，不改动网络配置。
// 真正的命令仍走 sudo 白名单脚本，后端只做参数白名单校验和结果解析。
func (s *Server) handleNetworkProbe(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Fnos {
		fail(w, http.StatusForbidden, "飞牛版由飞牛系统管理网络，应用内不可修改")
		return
	}
	var in struct {
		Mode    string `json:"mode"`    // ping | telnet | capture
		Host    string `json:"host"`
		Port    int    `json:"port"`
		Iface   string `json:"iface"`
		Count   int    `json:"count"`
		Timeout int    `json:"timeout"`
		Seconds int    `json:"seconds"`
		Filter  string `json:"filter"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	args := []string{}
	meta := map[string]interface{}{"mode": in.Mode}
	switch in.Mode {
	case "ping":
		if !reProbeHost.MatchString(in.Host) {
			fail(w, http.StatusBadRequest, "目标地址不合法")
			return
		}
		if in.Count <= 0 { in.Count = 4 }
		if in.Count > 10 { in.Count = 10 }
		if in.Timeout <= 0 { in.Timeout = 2 }
		if in.Timeout > 10 { in.Timeout = 10 }
		args = []string{"net-probe-ping", in.Host, itoaI(in.Count), itoaI(in.Timeout)}
		meta["host"] = in.Host
	case "telnet":
		if !reProbeHost.MatchString(in.Host) {
			fail(w, http.StatusBadRequest, "目标地址不合法")
			return
		}
		if in.Port < 1 || in.Port > 65535 {
			fail(w, http.StatusBadRequest, "端口需在 1-65535 之间")
			return
		}
		if in.Timeout <= 0 { in.Timeout = 3 }
		if in.Timeout > 15 { in.Timeout = 15 }
		args = []string{"net-probe-telnet", in.Host, itoaI(in.Port), itoaI(in.Timeout)}
		meta["host"], meta["port"] = in.Host, in.Port
	case "capture":
		if !reIf.MatchString(in.Iface) {
			fail(w, http.StatusBadRequest, "网卡名不合法")
			return
		}
		if in.Count <= 0 { in.Count = 50 }
		if in.Count > 500 { in.Count = 500 }
		if in.Seconds <= 0 { in.Seconds = 10 }
		if in.Seconds > 60 { in.Seconds = 60 }
		in.Filter = strings.TrimSpace(in.Filter)
		if !reProbeFilter.MatchString(in.Filter) {
			fail(w, http.StatusBadRequest, "过滤表达式含有不支持的字符")
			return
		}
		args = []string{"net-probe-capture", in.Iface, itoaI(in.Count), itoaI(in.Seconds), in.Filter}
		meta["iface"], meta["filter"] = in.Iface, in.Filter
	default:
		fail(w, http.StatusBadRequest, "不支持的探测方式")
		return
	}

	raw, err := sysops(args...)
	if err != nil && !strings.Contains(raw, "result=") {
		fail(w, http.StatusBadGateway, "探测指令执行失败: "+raw)
		return
	}
	result := "unknown"
	output := raw
	lines := []string{}
	for _, l := range strings.Split(raw, "\n") {
		if strings.HasPrefix(l, "result=") {
			result = strings.TrimPrefix(l, "result=")
			continue
		}
		if strings.HasPrefix(l, "banner=") {
			meta["banner"] = strings.TrimPrefix(l, "banner=")
			continue
		}
		lines = append(lines, l)
	}
	output = strings.TrimSpace(strings.Join(lines, "\n"))
	stats := map[string]string{}
	if in.Mode == "ping" {
		if m := rePacketLoss.FindStringSubmatch(output); len(m) > 1 {
			stats["loss"] = m[1] + "%"
		}
		if m := rePingAvg.FindStringSubmatch(output); len(m) > 1 {
			stats["avg"] = m[1] + " ms"
		}
	}
	if in.Mode == "capture" {
		stats["lines"] = itoaI(len(lines))
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "system.network.probe", clientIP(r), meta)
	ok(w, map[string]interface{}{
		"mode": in.Mode, "result": result, "output": output,
		"banner": meta["banner"], "stats": stats,
	})
}

func itoaI(v int) string {
	return fmt.Sprintf("%d", v)
}

// ---------- 时间设置 ----------

func (s *Server) handleTimeGet(w http.ResponseWriter, r *http.Request) {
	out, err := sysops("time-show")
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取系统时间失败: "+out)
		return
	}
	res := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if i := strings.IndexByte(line, '='); i > 0 {
			res[line[:i]] = line[i+1:]
		}
	}
	res["browser"] = time.Now().Format("2006-01-02 15:04:05")
	ok(w, res)
}

func (s *Server) handleTimePost(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Fnos {
		fail(w, http.StatusForbidden, "飞牛版由飞牛系统管理时间与时区，应用内不可修改")
		return
	}
	var in struct {
		Action   string `json:"action"` // set | timezone | ntp | ntp-server | hwclock
		Time     string `json:"time"`   // set: YYYY-MM-DD HH:MM:SS
		Mode     string `json:"mode"`   // ntp: on/off
		Server   string `json:"server"` // ntp-server: 主机名/IP
		Timezone string `json:"timezone"` // timezone: Asia/Shanghai
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	var args []string
	detail := map[string]interface{}{}
	switch in.Action {
	case "set":
		// 接受浏览器的 ISO 字符串与手动输入的秒级时间
		t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(in.Time), time.Local)
		if err != nil {
			t, err = time.Parse(time.RFC3339, strings.TrimSpace(in.Time))
		}
		if err != nil {
			fail(w, http.StatusBadRequest, "时间格式不正确（应为 YYYY-MM-DD HH:MM:SS）")
			return
		}
		args = []string{"time-set", t.Format("2006-01-02 15:04:05")}
		detail["time"] = in.Time
	case "timezone":
		tz := strings.TrimSpace(in.Timezone)
		if tz == "" || !regexp.MustCompile(`^[A-Za-z0-9_./+-]{1,80}$`).MatchString(tz) {
			fail(w, http.StatusBadRequest, "时区格式不合法")
			return
		}
		args = []string{"time-tz", tz}
		detail["timezone"] = tz
	case "ntp":
		if in.Mode != "on" && in.Mode != "off" {
			fail(w, http.StatusBadRequest, "NTP 参数只能是 on 或 off")
			return
		}
		args = []string{"time-ntp", in.Mode}
		detail["mode"] = in.Mode
	case "ntp-server":
		host := strings.TrimSpace(in.Server)
		if host == "" {
			fail(w, http.StatusBadRequest, "请填写 NTP 服务器地址")
			return
		}
		if !reIPv4.MatchString(host) && !regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`).MatchString(host) {
			fail(w, http.StatusBadRequest, "NTP 服务器地址不合法")
			return
		}
		args = []string{"time-server", host}
		detail["server"] = host
	case "hwclock":
		args = []string{"hwclock-save"}
	default:
		fail(w, http.StatusBadRequest, "不支持的操作")
		return
	}
	out, err := sysops(args...)
	if err != nil {
		fail(w, http.StatusBadGateway, "系统指令执行失败: "+out)
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "system.time."+in.Action, clientIP(r), detail)
	ok(w, map[string]interface{}{"message": out, "output": out})
}
