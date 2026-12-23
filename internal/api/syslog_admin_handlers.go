package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

// syslog 接入管理：设备台账 + 匹配规则。
//
// 为什么要有这一层：交换机、防火墙装不了 Agent，只能靠 syslog 推日志。
// 一台设备在报文里可能叫 fw-01、FW-01、或者干脆没名字（ID 型设备），
// 靠解析结果直接当主机名，审计口径会碎成一地。台账负责"这台是谁"，
// 规则负责"这类报文要不要收、算哪一类"。

var syslogKinds = map[string]string{
	"firewall": "防火墙", "switch": "交换机", "router": "路由器",
	"server": "服务器", "storage": "存储", "wireless": "无线控制器",
	"loadbalancer": "负载均衡", "other": "其他",
}

// 设备类型可留空，留空即归为「其他」；列表和规则里不再出现空类型。
func normalizeDeviceType(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "其他"
	}
	return v
}

// 默认主机名：系统装好没改过 machine name（或容器里）时的取值。
// 它不标识资产身份，Agent 报这种名字时不要往资产台账里补一行。
func isDefaultHostname(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, ".")
	n = strings.TrimSuffix(n, ".localdomain")
	switch n {
	case "", "localhost", "localhost4", "localhost6", "ip6-localhost", "ip6-loopback",
		"127.0.0.1", "::1":
		return true
	}
	return strings.HasPrefix(n, "localhost.") || strings.HasPrefix(n, "ip6-localhost")
}

func normalizeKind(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	if _, ok := syslogKinds[k]; ok {
		return k
	}
	// 允许直接传中文
	for key, label := range syslogKinds {
		if label == k {
			return key
		}
	}
	if k == "" {
		return "other"
	}
	return "other"
}

func (s *Server) handleSyslogSources(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListSyslogSources(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取设备台账失败: "+err.Error())
		return
	}
	stats, err := s.Store.SyslogHostStats(r.Context())
	if err != nil {
		stats = nil
	}
	// 把「已经装 Agent 但还没登记进台账」的主机，作为虚拟资产补进清单。
	// 这样主机监控里看得到的主机，资产管理里也一定看得到，不用再手动「自 Agent 导入」。
	// 去重按「主机名」和「IP」双口径：Agent 报上来的 hostname 可能对不上人填的名字
	// （比如人填 Racky9、Agent 报 localhost.localdomain），但 IP 一致就是同一台物理机。
	knownName := map[string]bool{}
	knownIP := map[string]bool{}
	for _, it := range items {
		if it.Name != "" {
			knownName[strings.ToLower(it.Name)] = true
		}
		if ip := strings.TrimSpace(it.MatchIP); ip != "" {
			knownIP[ip] = true
		}
	}
	for _, h := range stats {
		if h.Mode != "agent" || h.Hostname == "" {
			continue
		}
		// 装完 Agent 没改过机器名的主机，报上来是 localhost / localhost.localdomain，
		// 这类默认名不是资产身份，补进台账只会多出一条看不懂的「自动」行；
		// 主机监控里照旧显示，资产清单等它登记真实主机名或人工录入后再出现。
		if isDefaultHostname(h.Hostname) {
			continue
		}
		if knownName[strings.ToLower(h.Hostname)] || knownIP[strings.TrimSpace(h.IP)] {
			continue
		}
		items = append(items, store.SyslogSource{
			ID: 0, // 0 表示尚未落库的虚拟资产，前端编辑时按新增处理
			// 沿用主机自己的编号：同一台机器在「资产台账」和「主机监控」必须是同一个号
			AssetCode:  h.AssetCode,
			Name:       h.Hostname,
			MatchIP:    h.IP,
			MatchHost:  h.Hostname,
			SourceType: "agent",
			Kind:       "server",
			Encoding:   "utf-8",
			LogEnabled: true,
			Enabled:    true,
			Note:       "由 Agent 自动登记，可补全厂商 / 位置 / 负责人",
		})
	}
	ok(w, map[string]interface{}{
		"sources": items, "hosts": stats, "kinds": syslogKinds,
		"charsets": logparse.Charsets, "types": assetTypes,
	})
}

type syslogSourceIn struct {
	Name      string `json:"name"`
	MatchIP   string `json:"match_ip"`
	MatchHost string `json:"match_host"`
	Kind      string `json:"kind"`
	Vendor    string `json:"vendor"`
	// 资产标识：前端从「资产标识库」取候选，允许写库外的值，所以一律按字符串收。
	DeviceType   string           `json:"device_type"`
	DeviceNode   string           `json:"device_node"`
	OSName       string           `json:"os_name"`
	DBName       string           `json:"db_name"`
	Category     string           `json:"category"`
	Note         string           `json:"note"`
	SourceType   string           `json:"source_type"`
	Encoding     string           `json:"encoding"`
	Model        string           `json:"model"`
	Location     string           `json:"location"`
	RoomLocation string           `json:"room_location"`
	RackLocation string           `json:"rack_location"`
	Owner        string           `json:"owner"`
	Enabled      *bool            `json:"enabled"`
	CollectModes flexStringList   `json:"collect_modes"`
	CollectItems flexCollectItems `json:"collect_items"` // 结构化采集项：每条自带编码/端口/参数
	// 日志审计开关。用指针是为了区分「没传」和「传了 false」：
	// 老客户端 / CSV 不带这一列时按打开处理，不能因为缺字段把日志静默收掉。
	LogEnabled     *bool  `json:"log_enabled"`
	MonitorEnabled bool   `json:"monitor_enabled"`
	MonitorMode    string `json:"monitor_mode"`
	MonitorConfig  string `json:"monitor_config"`
}

// collectItem 是一条独立的采集配置：方式 + 该方式自己的编码与参数。
// Config 是方式相关的键值（如 api 的 endpoint/token、syslog 的 port/proto），
// 以 JSON 字符串落到 collect_items 列里。
type collectItem struct {
	Mode     string                 `json:"mode"`
	Encoding string                 `json:"encoding"`
	Config   map[string]interface{} `json:"config,omitempty"`
}

// flexStringList 同时接受 ["syslog"] 和 "syslog,kafka" 两种写法。
// 台账列表把库里的 collect_modes（逗号串）原样传回来做「只改一个开关」的整体更新，
// 严格数组解析会让这种请求直接 400——「启用」开关点一下报「请求参数错误」就是这么来的。
type flexStringList []string

func (f *flexStringList) UnmarshalJSON(b []byte) error {
	var arr []string
	if err := json.Unmarshal(b, &arr); err == nil {
		*f = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	out := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	*f = out
	return nil
}

// flexCollectItems 同理：既接受数组，也接受「JSON 字符串形式的数组」。
type flexCollectItems []collectItem

func (f *flexCollectItems) UnmarshalJSON(b []byte) error {
	var arr []collectItem
	if err := json.Unmarshal(b, &arr); err == nil {
		*f = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if strings.TrimSpace(s) == "" {
		*f = nil
		return nil
	}
	var out []collectItem
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return err
	}
	*f = out
	return nil
}

// normalizeCollectItems 过滤非法方式、归一编码，序列化为 JSON 字符串；
// 同时返回逗号分隔的 mode 列表，写回 collect_modes 供旧查询/搜索使用。
func normalizeCollectItems(items []collectItem) (string, string) {
	out := []map[string]interface{}{}
	modes := []string{}
	seen := map[string]bool{}
	for _, it := range items {
		m := strings.ToLower(strings.TrimSpace(it.Mode))
		switch m {
		case "file", "ftp", "sftp":
			m = "remotefile" // 旧的本地/ftp/sftp 配置统一收敛到「远程文件读取」
		case "syslog", "api", "kafka", "agent", "remotefile":
		default:
			continue
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		row := map[string]interface{}{
			"mode":     m,
			"encoding": logparse.NormalizeCharset(it.Encoding),
		}
		if row["encoding"] == "" {
			row["encoding"] = "utf-8"
		}
		if len(it.Config) > 0 {
			row["config"] = it.Config
		}
		out = append(out, row)
		modes = append(modes, m)
	}
	b, _ := json.Marshal(out)
	if len(out) == 0 {
		return "", ""
	}
	return string(b), strings.Join(modes, ",")
}

// assetTypes 是资产管理页「接入方式」的下拉项。
// syslog/kafka 会真的参与接收链路，network/app/other 只用于资产盘点。
var assetTypes = []map[string]string{
	{"key": "syslog", "label": "syslog 上报"},
	{"key": "kafka", "label": "Kafka 采集"},
	{"key": "agent", "label": "Agent 采集"},
	{"key": "snmp", "label": "SNMP 采集"},
	{"key": "network", "label": "网络设备（仅盘点）"},
	{"key": "app", "label": "业务系统（仅盘点）"},
	{"key": "other", "label": "其他"},
}

// normalizeCollectModes 过滤掉前端多选框之外的脏值，避免把自由文本写进资产台账。
func normalizeCollectModes(modes []string) string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range modes {
		m := strings.ToLower(strings.TrimSpace(v))
		switch m {
		case "syslog", "api", "kafka", "agent", "file", "ftp", "sftp", "remotefile":
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return strings.Join(out, ",")
}

func monitorMode(v string) string {
	m := strings.ToLower(strings.TrimSpace(v))
	if m == "agent" || m == "snmp" || m == "api" {
		return m
	}
	return ""
}

func (in *syslogSourceIn) toModel() *store.SyslogSource {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	typ := strings.ToLower(strings.TrimSpace(in.SourceType))
	switch typ {
	case "syslog", "kafka", "agent", "snmp", "network", "app", "other":
	default:
		typ = "syslog"
	}
	// 新的结构化采集项优先；旧客户端只传 collect_modes 时，用全局编码派生出等价的 items，
	// 保证升级过程中已有资产不会被清空。
	logOn := true
	if in.LogEnabled != nil {
		logOn = *in.LogEnabled
	}
	itemsJSON, modes := normalizeCollectItems([]collectItem(in.CollectItems))
	if itemsJSON == "" && len(in.CollectModes) > 0 {
		fallback := make([]collectItem, 0, len(in.CollectModes))
		for _, m := range in.CollectModes {
			fallback = append(fallback, collectItem{Mode: m, Encoding: in.Encoding})
		}
		itemsJSON, modes = normalizeCollectItems(fallback)
	}
	return &store.SyslogSource{
		Name:           strings.TrimSpace(in.Name),
		MatchIP:        strings.TrimSpace(in.MatchIP),
		MatchHost:      strings.TrimSpace(in.MatchHost),
		Kind:           normalizeKind(in.Kind),
		Vendor:         strings.TrimSpace(in.Vendor),
		// 设备类型留空统一归到「其他」，列表与规则判定不再出现空类型。
		DeviceType:     normalizeDeviceType(in.DeviceType),
		DeviceNode:     strings.TrimSpace(in.DeviceNode),
		OSName:         strings.TrimSpace(in.OSName),
		DBName:         strings.TrimSpace(in.DBName),
		Category:       strings.TrimSpace(in.Category),
		Note:           strings.TrimSpace(in.Note),
		SourceType:     typ,
		Encoding:       logparse.NormalizeCharset(in.Encoding),
		Model:          strings.TrimSpace(in.Model),
		Location:       strings.TrimSpace(in.Location),
		RoomLocation:   strings.TrimSpace(in.RoomLocation),
		RackLocation:   strings.TrimSpace(in.RackLocation),
		Owner:          strings.TrimSpace(in.Owner),
		Enabled:        enabled,
		CollectModes:   modes,
		CollectItems:   itemsJSON,
		LogEnabled:     logOn,
		MonitorEnabled: in.MonitorEnabled,
		MonitorMode:    monitorMode(in.MonitorMode),
		MonitorConfig:  strings.TrimSpace(in.MonitorConfig),
	}
}

func (s *Server) handleSyslogSourceCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in syslogSourceIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	m := in.toModel()
	if m.Name == "" {
		fail(w, http.StatusBadRequest, "设备名不能为空（入库时作为主机名使用）")
		return
	}
	if m.MatchIP == "" && m.MatchHost == "" {
		fail(w, http.StatusBadRequest, "至少填一个匹配条件：源地址/网段 或 报文主机名")
		return
	}
	// 新增即启用的资产占用一个名额；额度不足直接拒绝并给出购买提示。
	if m.Enabled && !s.canEnableAssets(r.Context(), 1) {
		fail(w, http.StatusForbidden, assetQuotaMsg)
		return
	}
	// API / Kafka 采集项真实落成采集接口与采集源，并把地址回写到配置。
	if err := s.syncAssetCollect(r.Context(), m, requestOrigin(r)); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	it, err := s.Store.SaveSyslogSource(r.Context(), m)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.source.create", clientIP(r), map[string]interface{}{"name": it.Name, "ip": it.MatchIP})
	ok(w, it)
}

func (s *Server) handleSyslogSourceUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		fail(w, http.StatusBadRequest, "参数错误")
		return
	}
	var in syslogSourceIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	m := in.toModel()
	m.ID = id
	if m.Name == "" {
		fail(w, http.StatusBadRequest, "设备名不能为空")
		return
	}
	// 从「停用」改为「启用」才算占用一个新名额；其它字段的编辑不受额度限制。
	// 额度按当前启用的台账数实时计算，停用的资产不计入。
	if m.Enabled {
		if all, err := s.Store.ListSyslogSources(r.Context()); err == nil {
			wasEnabled := false
			for _, x := range all {
				if x.ID == id {
					wasEnabled = x.Enabled
					break
				}
			}
			if !wasEnabled && !s.canEnableAssets(r.Context(), 1) {
				fail(w, http.StatusForbidden, assetQuotaMsg)
				return
			}
		}
	}
	// API / Kafka 采集项真实落成采集接口与采集源，并把地址回写到配置。
	if err := s.syncAssetCollect(r.Context(), m, requestOrigin(r)); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	it, err := s.Store.SaveSyslogSource(r.Context(), m)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.source.update", clientIP(r), map[string]interface{}{"name": it.Name})
	ok(w, it)
}

func (s *Server) handleSyslogSourceDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		fail(w, http.StatusBadRequest, "虚拟资产（未登记）不能删除")
		return
	}
	if err := s.Store.DeleteSyslogSource(r.Context(), id); err != nil {
		fail(w, http.StatusBadRequest, "删除失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.source.delete", clientIP(r), map[string]interface{}{"id": id})
	ok(w, map[string]interface{}{"deleted": id})
}

// assetQuotaMsg 是额度不足时的统一提示文案，资产启用、批量启用、新增都走这里。
const assetQuotaMsg = "您的许可剩余资产授权不足，请购买授权！"

// canEnableAssets 判断再启用 n 台资产是否会超出当前授权额度。
// 已停用的资产不占名额（实时口径），所以只看「当前启用数 + 本次新增数」。
func (s *Server) canEnableAssets(ctx context.Context, additional int) bool {
	used, err := s.Store.CountEnabledSources(ctx)
	if err != nil {
		return false
	}
	return used+additional <= s.Lic.Current().MaxHosts
}

// enforceAssetQuota 按资产编号顺序收敛到授权额度：保留前 max 台已启用资产，
// 其余停用（不删除台账、不停归档、不删历史数据），返回被停用的台数。
// 用于授权降级 / 到期 / 清除后的自动对齐。
func (s *Server) enforceAssetQuota(ctx context.Context, max int) int {
	n, err := s.Store.DisableSourcesOverQuota(ctx, max)
	if err != nil {
		log.Printf("[warn] 按授权额度收敛资产失败: %v", err)
		return 0
	}
	if n > 0 {
		log.Printf("[info] 授权额度 %d 台，已按资产编号顺序停用 %d 台超出资产（数据保留）", max, n)
	}
	return n
}

// syncExpiredLicense 检查运行中的授权是否已到期；到期即回退社区版并收敛资产与留存。
// 鉴权请求与后台任务都会调用，保证运维页面看到的状态和实际执行口径一致。
func (s *Server) syncExpiredLicense(ctx context.Context) {
	if !s.Lic.DowngradeIfExpired() {
		return
	}
	max := s.Lic.Current().MaxHosts
	s.enforceAssetQuota(ctx, max)
	s.persistClampedRetention(ctx)
}

// SyncExpiredLicense 供服务启动与后台任务调用，检查运行中授权是否到期。
func (s *Server) SyncExpiredLicense(ctx context.Context) { s.syncExpiredLicense(ctx) }

// handleSyslogSourcesBulk 批量操作资产：delete / enable / disable / category。
func (s *Server) handleSyslogSourcesBulk(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		Action   string  `json:"action"`
		IDs      []int64 `json:"ids"`
		Category string  `json:"category"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if len(in.IDs) == 0 {
		fail(w, http.StatusBadRequest, "请先选择要操作的资产")
		return
	}
	user := currentUser(r).Username
	ip := clientIP(r)

	// 批量启用只把「当前处于停用」的条目算作新增名额，已启用的重复点不算。
	if in.Action == "enable" {
		additional := 0
		if all, err := s.Store.ListSyslogSources(r.Context()); err == nil {
			on := map[int64]bool{}
			for _, x := range all {
				on[x.ID] = x.Enabled
			}
			for _, id := range in.IDs {
				if !on[id] {
					additional++
				}
			}
		}
		if additional > 0 && !s.canEnableAssets(r.Context(), additional) {
			fail(w, http.StatusForbidden, assetQuotaMsg)
			return
		}
	}

	var n int64
	var err error
	switch in.Action {
	case "delete":
		n, err = s.Store.DeleteSyslogSources(r.Context(), in.IDs)
	case "enable", "disable":
		n, err = s.Store.SetSyslogSourcesEnabled(r.Context(), in.IDs, in.Action == "enable")
	case "category":
		n, err = s.Store.SetSyslogSourcesCategory(r.Context(), in.IDs, in.Category)
	default:
		fail(w, http.StatusBadRequest, "不支持的批量操作: "+in.Action)
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "批量操作失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), user, "syslog.source.bulk."+in.Action, ip, map[string]interface{}{"count": n, "ids": in.IDs})
	ok(w, map[string]interface{}{"affected": n})
}

// handleSyslogSourceImport 接受 CSV / 制表符文本，批量登记设备，
// 解决"一次接 30 台交换机不想点 30 次"的问题。
func (s *Server) handleSyslogSourceImport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		CSV  string `json:"csv"`
		Mode string `json:"mode"` // 空/merge：同名更新；replace：先清空
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.CSV) == "" {
		fail(w, http.StatusBadRequest, "请提供要导入的内容")
		return
	}
	rows, err := parseTable(in.CSV)
	if err != nil {
		fail(w, http.StatusBadRequest, "解析失败: "+err.Error())
		return
	}
	if len(rows) == 0 {
		fail(w, http.StatusBadRequest, "没有解析到数据行，请检查表头（name/match_ip/match_host/kind/vendor/category/encoding/note）")
		return
	}

	existing, _ := s.Store.ListSyslogSources(r.Context())
	byName := map[string]*store.SyslogSource{}
	for i := range existing {
		byName[strings.ToLower(existing[i].Name)] = &existing[i]
	}
	if in.Mode == "replace" {
		for _, e := range existing {
			_ = s.Store.DeleteSyslogSource(r.Context(), e.ID)
		}
		byName = map[string]*store.SyslogSource{}
	}

	imported, updated := 0, 0
	var errs []string
	for i, row := range rows {
		name := strings.TrimSpace(row["name"])
		if name == "" {
			errs = append(errs, "第 "+strconv.Itoa(i+2)+" 行缺少设备名")
			continue
		}
		enabled := true
		if v, ok := row["enabled"]; ok && v != "" {
			enabled = !(v == "0" || strings.EqualFold(v, "false") || v == "否")
		}
		typ := strings.ToLower(strings.TrimSpace(row["source_type"]))
		if typ == "" {
			typ = "syslog"
		}
		mon := false
		if v, ok := row["monitor_enabled"]; ok && v != "" {
			mon = !(v == "0" || strings.EqualFold(v, "false") || v == "否")
		}
		// 日志审计开关：CSV 不带这一列时默认打开（迁移期不能把日志静默关掉）
		logOn := true
		if v, ok := row["log_enabled"]; ok && v != "" {
			logOn = !(v == "0" || strings.EqualFold(v, "false") || v == "否")
		}
		m := &store.SyslogSource{
			Name: name, MatchIP: strings.TrimSpace(row["match_ip"]),
			MatchHost: strings.TrimSpace(row["match_host"]),
			Kind:      normalizeKind(row["kind"]), Vendor: strings.TrimSpace(row["vendor"]),
			DeviceType: normalizeDeviceType(row["device_type"]),
			DeviceNode: strings.TrimSpace(row["device_node"]),
			OSName:     strings.TrimSpace(row["os_name"]),
			DBName:     strings.TrimSpace(row["db_name"]),
			Category:   strings.TrimSpace(row["category"]), Note: strings.TrimSpace(row["note"]),
			SourceType:     typ,
			Encoding:       logparse.NormalizeCharset(row["encoding"]),
			Model:          strings.TrimSpace(row["model"]),
			Location:       strings.TrimSpace(row["location"]),
			RoomLocation:   strings.TrimSpace(row["room_location"]),
			RackLocation:   strings.TrimSpace(row["rack_location"]),
			Owner:          strings.TrimSpace(row["owner"]),
			CollectModes:   normalizeCollectModes(strings.Split(row["collect_modes"], ",")),
			CollectItems:   strings.TrimSpace(row["collect_items"]),
			LogEnabled:     logOn,
			MonitorEnabled: mon,
			MonitorMode:    monitorMode(row["monitor_mode"]),
			MonitorConfig:  strings.TrimSpace(row["monitor_config"]),
			Enabled:        enabled,
		}
		if old, found := byName[strings.ToLower(name)]; found {
			m.ID = old.ID
			updated++
		} else {
			imported++
		}
		if _, err := s.Store.SaveSyslogSource(r.Context(), m); err != nil {
			errs = append(errs, name+": "+err.Error())
		}
	}
	s.reloadSyslogRules()
	// 导入可能一次带进大量启用资产，按编号顺序收敛到授权额度，台账与历史数据都保留。
	closed := s.enforceAssetQuota(r.Context(), s.Lic.Current().MaxHosts)
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.source.import", clientIP(r),
		map[string]interface{}{"imported": imported, "updated": updated, "closed": closed})
	msg := ""
	if closed > 0 {
		msg = fmt.Sprintf("已按资产编号顺序停用 %d 台超出授权额度的资产（数据保留）", closed)
	}
	ok(w, map[string]interface{}{"imported": imported, "updated": updated, "errors": errs, "message": msg})
}

func (s *Server) handleSyslogSourceExport(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListSyslogSources(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF") // BOM：Excel 直接打开不乱码
	cw := csv.NewWriter(&buf)
	// 资产编号放第一列：导出的台账可直接当资产清单交给别人对账。
	// 导入时该列会被忽略（编号只由平台发号，不允许外部指定）。
	_ = cw.Write([]string{"asset_code", "name", "match_ip", "match_host", "source_type", "kind",
		"device_type", "device_node", "vendor", "model", "os_name", "db_name",
		"encoding", "category", "location", "room_location", "rack_location",
		"owner", "note", "enabled",
		"collect_modes", "collect_items", "log_enabled", "monitor_enabled", "monitor_mode", "monitor_config"})
	for _, it := range items {
		en := "true"
		if !it.Enabled {
			en = "false"
		}
		mon := "false"
		if it.MonitorEnabled {
			mon = "true"
		}
		logOn := "false"
		if it.LogEnabled {
			logOn = "true"
		}
		_ = cw.Write([]string{it.AssetCode, it.Name, it.MatchIP, it.MatchHost, it.SourceType, it.Kind,
			it.DeviceType, it.DeviceNode, it.Vendor, it.Model, it.OSName, it.DBName,
		it.Encoding, it.Category, it.Location, it.RoomLocation, it.RackLocation,
		it.Owner, it.Note, en,
		it.CollectModes, it.CollectItems, logOn, mon, it.MonitorMode, it.MonitorConfig})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="syslog-sources.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// ---------- 规则 ----------

func (s *Server) handleSyslogRules(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListSyslogRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取规则失败: "+err.Error())
		return
	}
	ok(w, map[string]interface{}{
		"rules": items,
		"error": s.syslogRuleError(),
	})
}

type syslogRuleIn struct {
	Seq         int    `json:"seq"`
	MatchType   string `json:"match_type"`
	Pattern     string `json:"pattern"`
	Action      string `json:"action"`
	SetName     string `json:"set_name"`
	SetKind     string `json:"set_kind"`
	SetVendor   string `json:"set_vendor"`
	SetCategory string `json:"set_category"`
	SetSeverity string `json:"set_severity"`
	Note        string `json:"note"`
	Enabled     *bool  `json:"enabled"`
}

func (in *syslogRuleIn) toModel() (*store.SyslogRule, string) {
	mt := strings.ToLower(strings.TrimSpace(in.MatchType))
	if mt != "ip" && mt != "hostname" && mt != "regex" {
		mt = "ip"
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "drop" {
		action = "accept"
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	seq := in.Seq
	if seq <= 0 {
		seq = 100
	}
	m := &store.SyslogRule{
		Seq: seq, MatchType: mt, Pattern: strings.TrimSpace(in.Pattern), Action: action,
		SetName: strings.TrimSpace(in.SetName), SetKind: normalizeKind(in.SetKind),
		SetVendor: strings.TrimSpace(in.SetVendor), SetCategory: strings.TrimSpace(in.SetCategory),
		SetSeverity: strings.TrimSpace(in.SetSeverity), Note: strings.TrimSpace(in.Note), Enabled: enabled,
	}
	if m.SetKind == "other" && strings.TrimSpace(in.SetKind) == "" {
		m.SetKind = ""
	}
	if m.Pattern == "" {
		return m, "匹配内容不能为空"
	}
	return m, ""
}

func (s *Server) handleSyslogRuleCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in syslogRuleIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	m, msg := in.toModel()
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	it, err := s.Store.SaveSyslogRule(r.Context(), m)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.rule.create", clientIP(r), map[string]interface{}{"seq": it.Seq, "pattern": it.Pattern})
	ok(w, it)
}

func (s *Server) handleSyslogRuleUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in syslogRuleIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	m, msg := in.toModel()
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	m.ID = id
	it, err := s.Store.SaveSyslogRule(r.Context(), m)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.rule.update", clientIP(r), map[string]interface{}{"id": id})
	ok(w, it)
}

func (s *Server) handleSyslogRuleDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteSyslogRule(r.Context(), id); err != nil {
		fail(w, http.StatusBadRequest, "删除失败: "+err.Error())
		return
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.rule.delete", clientIP(r), map[string]interface{}{"id": id})
	ok(w, map[string]interface{}{"deleted": id})
}

func (s *Server) handleSyslogRuleImport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		CSV string `json:"csv"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.CSV) == "" {
		fail(w, http.StatusBadRequest, "请提供要导入的内容")
		return
	}
	rows, err := parseTable(in.CSV)
	if err != nil {
		fail(w, http.StatusBadRequest, "解析失败: "+err.Error())
		return
	}
	n := 0
	var errs []string
	for i, row := range rows {
		pattern := strings.TrimSpace(row["pattern"])
		if pattern == "" {
			errs = append(errs, "第 "+strconv.Itoa(i+2)+" 行缺少匹配内容")
			continue
		}
		seq := 100
		if v := strings.TrimSpace(row["seq"]); v != "" {
			if n2, err := strconv.Atoi(v); err == nil {
				seq = n2
			}
		}
		enabled := true
		if v, ok := row["enabled"]; ok && v != "" {
			enabled = !(v == "0" || strings.EqualFold(v, "false") || v == "否")
		}
		m := &store.SyslogRule{
			Seq: seq, MatchType: strings.TrimSpace(row["match_type"]), Pattern: pattern,
			Action: strings.TrimSpace(row["action"]), SetName: strings.TrimSpace(row["set_name"]),
			SetKind: normalizeKind(row["set_kind"]), SetVendor: strings.TrimSpace(row["set_vendor"]),
			SetCategory: strings.TrimSpace(row["set_category"]),
			SetSeverity: strings.TrimSpace(row["set_severity"]),
			Note:        strings.TrimSpace(row["note"]), Enabled: enabled,
		}
		if m.MatchType == "" {
			m.MatchType = "ip"
		}
		if m.Action == "" {
			m.Action = "accept"
		}
		if m.SetKind == "other" && strings.TrimSpace(row["set_kind"]) == "" {
			m.SetKind = ""
		}
		if _, err := s.Store.SaveSyslogRule(r.Context(), m); err != nil {
			errs = append(errs, pattern+": "+err.Error())
			continue
		}
		n++
	}
	s.reloadSyslogRules()
	s.Store.Audit(r.Context(), currentUser(r).Username, "syslog.rule.import", clientIP(r), map[string]interface{}{"count": n})
	ok(w, map[string]interface{}{"imported": n, "errors": errs})
}

func (s *Server) reloadSyslogRules() {
	if s.Syslog != nil {
		s.Syslog.ReloadRules()
	}
	// 解析规则的定向生效依赖日志源快照，资产改动后一起刷新。
	s.ReloadParsers(context.Background())
}

func (s *Server) syslogRuleError() string {
	if s.Syslog == nil {
		return ""
	}
	return s.Syslog.RuleError()
}

// parseTable 兼容 CSV（, 分隔）与从 Excel 直接粘贴的制表符文本，
// 表头按中英文别名映射，列顺序不敏感。
func parseTable(text string) ([]map[string]string, error) {
	text = strings.TrimPrefix(text, "\xEF\xBB\xBF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	firstLine := text
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		firstLine = text[:i]
	}
	comma := strings.NewReader(firstLine)
	rd := csv.NewReader(comma)
	rd.LazyQuotes = true
	rd.FieldsPerRecord = -1
	head, err := rd.Read()
	if err != nil && len(head) == 0 {
		return nil, err
	}
	sep := ','
	if len(head) == 1 && strings.Contains(firstLine, "\t") {
		sep = '\t'
	}
	rd = csv.NewReader(strings.NewReader(text))
	rd.Comma = sep
	rd.LazyQuotes = true
	rd.FieldsPerRecord = -1
	rd.TrimLeadingSpace = true
	recs, err := rd.ReadAll()
	if err != nil && len(recs) == 0 {
		return nil, err
	}
	if len(recs) < 2 {
		return nil, nil
	}
	alias := map[string]string{
		"name": "name", "设备名": "name", "名称": "name", "主机名": "name",
		"match_ip": "match_ip", "ip": "match_ip", "源地址": "match_ip", "来源ip": "match_ip", "地址": "match_ip",
		"match_host": "match_host", "报文主机名": "match_host", "hostname": "match_host",
		"kind": "kind", "类型": "kind", "历史类型": "kind",
		"device_type": "device_type", "设备类型": "device_type", "资产类型": "device_type",
		"device_node": "device_node", "设备子项": "device_node", "子类型": "device_node", "设备子类型": "device_node",
		"os_name": "os_name", "系统": "os_name", "操作系统": "os_name",
		"db_name": "db_name", "数据库": "db_name",
		"vendor": "vendor", "厂商": "vendor", "品牌": "vendor",
		"model": "model", "型号": "model",
		"source_type": "source_type", "接入方式": "source_type",
		"encoding": "encoding", "编码": "encoding", "上报编码": "encoding",
			"location": "location", "位置": "location", "地理位置": "location",
			"room_location": "room_location", "机房位置": "room_location", "机房": "room_location",
			"rack_location": "rack_location", "上架位置": "rack_location", "机柜位置": "rack_location",
			"owner": "owner", "负责人": "owner", "资产负责人": "owner",
		"collect_modes": "collect_modes", "采集方式": "collect_modes",
		"category": "category", "分类": "category", "默认分类": "category",
		"note": "note", "备注": "note", "说明": "note",
		"enabled": "enabled", "启用": "enabled",
		"log_enabled": "log_enabled", "日志审计": "log_enabled", "采集日志": "log_enabled",
		"seq": "seq", "顺序": "seq", "优先级": "seq",
		"match_type": "match_type", "匹配方式": "match_type",
		"pattern": "pattern", "匹配内容": "pattern", "匹配值": "pattern",
		"action": "action", "动作": "action",
		"set_name": "set_name", "重命名": "set_name",
		"set_kind": "set_kind", "设为类型": "set_kind",
		"set_vendor": "set_vendor", "设为厂商": "set_vendor",
		"set_category": "set_category", "设为分类": "set_category",
		"set_severity": "set_severity", "设为级别": "set_severity",
	}
	cols := make([]string, len(recs[0]))
	for i, h := range head {
		key := strings.ToLower(strings.TrimSpace(h))
		key = strings.ReplaceAll(key, " ", "")
		if v, ok := alias[key]; ok {
			cols[i] = v
		}
	}
	out := make([]map[string]string, 0, len(recs)-1)
	for _, rec := range recs[1:] {
		row := map[string]string{}
		empty := true
		for i, cell := range rec {
			if i >= len(cols) || cols[i] == "" {
				continue
			}
			row[cols[i]] = strings.TrimSpace(cell)
			if strings.TrimSpace(cell) != "" {
				empty = false
			}
		}
		if !empty {
			out = append(out, row)
		}
	}
	return out, nil
}
