package store

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrNotFound = errors.New("not found")

// 只有装了 Agent 或启用 SNMP 的资产才具备主机监控能力。
// syslog / Kafka / 扫描发现的资产只参与日志审计，不应该出现在主机监控列表里。
func IsMonitorMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "agent", "snmp":
		return true
	default:
		return false
	}
}

type queryRows interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func splitMatchers(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';' || r == ' ' || r == '\t'
	})
}

// sourceHostScore 判断资产台账里的匹配条件是否指向这台主机。
// 分数只用于消歧：精确 IP / 精确主机名优先于网段和通配符。
func sourceHostScore(src SyslogSource, hostName, hostIP string) int {
	score := 0
	if src.Name != "" && strings.EqualFold(src.Name, hostName) {
		score = 100
	}
	if hostIP != "" {
		for _, expr := range splitMatchers(src.MatchIP) {
			if expr == hostIP {
				if score < 90 {
					score = 90
				}
				continue
			}
			if _, cidr, err := net.ParseCIDR(expr); err == nil {
				if ip := net.ParseIP(hostIP); ip != nil && cidr.Contains(ip) && score < 60 {
					score = 60
				}
			}
		}
	}
	if hostName != "" {
		for _, expr := range splitMatchers(src.MatchHost) {
			if strings.EqualFold(expr, hostName) {
				if score < 80 {
					score = 80
				}
				continue
			}
			if ok, _ := path.Match(strings.ToLower(expr), strings.ToLower(hostName)); ok && score < 50 {
				score = 50
			}
		}
	}
	return score
}

// matchingHostIDs 找出一条资产记录当前关联的主机。资产改名后，旧的 match_host
// 仍然是回溯关系的重要依据，因此这里同时用 name / match_ip / match_host 比对。
func (s *Store) matchingHostIDs(ctx context.Context, q queryRows, src SyslogSource) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT id::text, hostname, ip FROM hosts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id, hostName, hostIP string
		if err := rows.Scan(&id, &hostName, &hostIP); err != nil {
			return nil, err
		}
		if sourceHostScore(src, hostName, hostIP) > 0 {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// AssetIPs 以资产台账为准返回 host_id -> IP。
// 日志行里只有 hostname，没有 IP；详情/接口要能直接给出「这条日志是哪台机器、
// 什么地址」，用台账里的当前地址补，比让调用方再查一次台账省事。
func (s *Store) AssetIPs(ctx context.Context) (map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, COALESCE(ip, '') FROM hosts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, ip string
		if err := rows.Scan(&id, &ip); err != nil {
			return nil, err
		}
		if ip != "" {
			out[id] = ip
		}
	}
	return out, rows.Err()
}

// AssetDeviceInfo 以资产台账为准返回 host_id -> 一级设备类型 + 设备子项。
// 设备类型登记在资产（syslog_sources），日志行只有 host_id，所以按
// AssetDisplayNames 同一套打分规则把主机对到资产上再取，主机名/IP 变了也不会错位。
func (s *Store) AssetDeviceInfo(ctx context.Context) (map[string]AssetDevice, error) {
	sources, err := s.ListSyslogSources(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text, hostname, COALESCE(ip, '') FROM hosts`)
	if err != nil {
		return nil, err
	}
	type hostRef struct{ id, name, ip string }
	hosts := []hostRef{}
	for rows.Next() {
		var h hostRef
		if err := rows.Scan(&h.id, &h.name, &h.ip); err != nil {
			rows.Close()
			return nil, err
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	out := map[string]AssetDevice{}
	for _, h := range hosts {
		best, bestScore := AssetDevice{}, 0
		for _, src := range sources {
			if src.DeviceType == "" && src.DeviceNode == "" {
				continue
			}
			if score := sourceHostScore(src, h.name, h.ip); score > bestScore {
				best = AssetDevice{Type: src.DeviceType, Node: src.DeviceNode}
				bestScore = score
			}
		}
		if bestScore > 0 {
			out[h.id] = best
		}
	}
	return out, nil
}

// AssetDisplayNames 以资产台账为准返回主机显示名。
// 主机监控与资产管理是同一份资产，不能因为 Agent 上报的机器名不同就显示成两台。
func (s *Store) AssetDisplayNames(ctx context.Context) (map[string]string, error) {
	sources, err := s.ListSyslogSources(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text, hostname, ip FROM hosts`)
	if err != nil {
		return nil, err
	}
	type hostRef struct{ id, name, ip string }
	hosts := []hostRef{}
	for rows.Next() {
		var h hostRef
		if err := rows.Scan(&h.id, &h.name, &h.ip); err != nil {
			rows.Close()
			return nil, err
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	out := map[string]string{}
	for _, h := range hosts {
		best, bestScore := "", 0
		for _, src := range sources {
			if src.Name == "" {
				continue
			}
			if score := sourceHostScore(src, h.name, h.ip); score > bestScore {
				best, bestScore = src.Name, score
			}
		}
		if best != "" {
			out[h.id] = best
		}
	}
	return out, nil
}

// ApplyAssetDisplayNames 把资产台账里的登记名覆盖到主机对象上。
func (s *Store) ApplyAssetDisplayNames(ctx context.Context, hosts []*Host) error {
	names, err := s.AssetDisplayNames(ctx)
	if err != nil {
		return err
	}
	for _, h := range hosts {
		if name := names[h.ID]; name != "" {
			h.Hostname = name
		}
	}
	return nil
}

func (s *Store) CountHosts(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM hosts`).Scan(&n)
	return n, err
}

type HostInput struct {
	Hostname     string
	IP           string
	OS           string
	OSName       string
	Arch         string
	Kernel       string
	AgentVersion string
	Mode         string
}

// EnrollHost 注册主机：同一 hostname 重复注册视为幂等（返回原 token）。
func (s *Store) EnrollHost(ctx context.Context, in HostInput) (*Host, error) {
	if in.Mode == "" {
		in.Mode = "agent"
	}
	var h Host
	var labels []byte
	// 台账里先登记过这台资产时，注册主机沿用它的编号，保证两侧是同一个号。
	adopted := s.adoptAssetCodeForHost(ctx, in.Hostname, in.IP)
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO hosts(hostname, asset_code, ip, os, os_name, arch, kernel, agent_version, mode, agent_token, status, last_seen)
		VALUES($1, COALESCE(NULLIF($2::text, ''), 'TML-' || to_char(now(), 'YYYY') || '-' ||
		                     lpad(nextval('asset_code_seq')::text, 6, '0')),
		       $3,$4,$5,$6,$7,$8,$9,$10,'online',now())
		ON CONFLICT (hostname) DO UPDATE SET
			ip = EXCLUDED.ip, os = EXCLUDED.os, os_name = EXCLUDED.os_name,
			arch = EXCLUDED.arch, kernel = EXCLUDED.kernel,
			agent_version = EXCLUDED.agent_version, last_seen = now(), status = 'online'
		RETURNING id::text, asset_code, hostname, ip, os, os_name, arch, kernel, agent_version, mode, labels, status, first_seen, last_seen`,
		in.Hostname, adopted, in.IP, in.OS, in.OSName, in.Arch, in.Kernel, in.AgentVersion, in.Mode, NewToken(24),
	).Scan(&h.ID, &h.AssetCode, &h.Hostname, &h.IP, &h.OS, &h.OSName, &h.Arch, &h.Kernel, &h.AgentVersion,
		&h.Mode, &labels, &h.Status, &h.FirstSeen, &h.LastSeen)
	if err != nil {
		return nil, err
	}
	h.Labels = decodeLabels(labels)
	return &h, nil
}

// adoptAssetCodeForHost 取一个可借用的台账编号：按主机名或 IP 命中资产，
// 且该编号还没被别的主机占用。返回空串表示新发号。
func (s *Store) adoptAssetCodeForHost(ctx context.Context, hostname, ip string) string {
	var code string
	err := s.Pool.QueryRow(ctx, `
		SELECT s.asset_code FROM syslog_sources s
		WHERE s.asset_code <> ''
		  AND (lower(s.name) = lower($1) OR ($2 <> '' AND s.match_ip LIKE '%' || $2 || '%'))
		  AND NOT EXISTS (SELECT 1 FROM hosts h WHERE h.asset_code = s.asset_code)
		ORDER BY (lower(s.name) = lower($1)) DESC
		LIMIT 1`, hostname, ip).Scan(&code)
	if err != nil {
		return ""
	}
	return code
}

func (s *Store) AgentToken(ctx context.Context, hostID string) (string, error) {
	var tok string
	err := s.Pool.QueryRow(ctx, `SELECT agent_token FROM hosts WHERE id = $1::uuid`, hostID).Scan(&tok)
	return tok, err
}

// hostCoreSelect 是按令牌取主机用的字段集。Agent 的每次心跳、指标、日志上报都走这条查询，
// 所以不带 hostSelect 里那几条指标 JOIN；但「开关 / 运行状态」必须带上——
// 少一列，Host 结构里对应的布尔字段就是零值 false，日志和指标会被当成
// 「采集已关闭」整批丢弃，而接口仍回 200，现场只看到「Agent 在线却没数据」。
const hostCoreSelect = `
	SELECT h.id::text, h.asset_code, h.hostname, h.ip, h.os, h.os_name, h.arch, h.kernel,
	       h.agent_version, h.mode, h.labels, h.status, h.first_seen, h.last_seen,
	       COALESCE(h.agent_enabled, TRUE), COALESCE(h.agent_state, '{}'::jsonb)
	FROM hosts h`

func (s *Store) HostByToken(ctx context.Context, token string) (*Host, error) {
	var h Host
	var labels, rawAgentState []byte
	err := s.Pool.QueryRow(ctx, hostCoreSelect+` WHERE h.agent_token = $1`, token).
		Scan(&h.ID, &h.AssetCode, &h.Hostname, &h.IP, &h.OS, &h.OSName, &h.Arch, &h.Kernel,
			&h.AgentVersion, &h.Mode, &labels, &h.Status, &h.FirstSeen, &h.LastSeen,
			&h.AgentEnabled, &rawAgentState)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	h.Labels = decodeLabels(labels)
	h.AgentState = decodeAgentState(rawAgentState)
	return &h, nil
}

const hostSelect = `
	SELECT h.id::text, h.asset_code, h.hostname, h.ip, h.os, h.os_name, h.arch, h.kernel, h.agent_version,
	       h.mode, h.labels, h.status, h.first_seen, h.last_seen,
	       COALESCE(m.cpu_pct,0), COALESCE(m.mem_pct,0), COALESCE(m.disk_pct,0),
	       COALESCE(m.net_rx_bps,0), COALESCE(m.net_tx_bps,0),
	       COALESCE((m.details->>'uptime_s')::float8, 0),
	       GREATEST(COALESCE((m.details->>'cpu_count')::int, 0),
	                jsonb_array_length(COALESCE(m.details->'core_pct', '[]'::jsonb))),
	       COALESCE((m.details->>'mem_total')::bigint, 0),
	       COALESCE((m.details->>'boot_time')::bigint, 0),
	       COALESCE(m.details, '{}'::jsonb),
	       COALESCE(mp.disk_mount, ''), COALESCE(mp.iface_name, ''),
	       COALESCE(mp.disk_manual, FALSE), COALESCE(mp.iface_manual, FALSE),
	       COALESCE(h.agent_state, '{}'::jsonb), COALESCE(h.agent_enabled, TRUE)
	FROM hosts h
	LEFT JOIN host_monitor_defaults mp ON mp.host_id = h.id
	LEFT JOIN LATERAL (
		SELECT cpu_pct, mem_pct, disk_pct, net_rx_bps, net_tx_bps, details
		FROM host_metrics WHERE host_id = h.id ORDER BY ts DESC LIMIT 1
	) m ON TRUE`

func scanHost(row pgx.Row) (*Host, error) {
	var h Host
	var labels []byte
	var rawDetails []byte
	var rawAgentState []byte
	var diskMount, ifaceName string
	var diskManual, ifaceManual bool
	if err := row.Scan(&h.ID, &h.AssetCode, &h.Hostname, &h.IP, &h.OS, &h.OSName, &h.Arch, &h.Kernel,
		&h.AgentVersion, &h.Mode, &labels, &h.Status, &h.FirstSeen, &h.LastSeen,
		&h.CPU, &h.Mem, &h.Disk, &h.NetRx, &h.NetTx, &h.UptimeSec,
		&h.CPUCount, &h.MemTotal, &h.BootTime, &rawDetails,
		&diskMount, &ifaceName, &diskManual, &ifaceManual, &rawAgentState, &h.AgentEnabled); err != nil {
		return nil, err
	}
	h.Labels = decodeLabels(labels)
	h.AgentState = decodeAgentState(rawAgentState)
	h.MonitorDefaults = MonitorDefaults{
		DiskMount: diskMount, IfaceName: ifaceName,
		DiskManual: diskManual, IfaceManual: ifaceManual,
	}
	// 列表、概况里的磁盘和网络指标统一按默认项重新计算，未配置时走自识别。
	ApplyMonitorDisplay(&h, rawDetails)
	return &h, nil
}

// ListHosts 只返回具备主机监控能力的主机（Agent / SNMP）。
// syslog、Kafka、纯网络资产只在日志审计与资产台账里出现。
func (s *Store) ListHosts(ctx context.Context) ([]*Host, error) {
	return s.listHosts(ctx, hostSelect+` WHERE h.mode IN ('agent','snmp') ORDER BY h.status DESC, h.hostname`)
}

// ListHostsAllModes 返回资产台账里的全部主机，不按采集方式过滤。
// 日志分析页的资产筛选要用它：只发 syslog 的防火墙/交换机也必须能选到。
func (s *Store) ListHostsAllModes(ctx context.Context) ([]*Host, error) {
	return s.listHosts(ctx, hostSelect+` ORDER BY h.status DESC, h.hostname`)
}

func (s *Store) listHosts(ctx context.Context, sql string) ([]*Host, error) {
	rows, err := s.Pool.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Host{}
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SetHostAgentEnabled 打开/关闭某台主机的 Agent 采集开关。
// 关闭后服务端不再接收这台主机的日志与指标（Agent 端进程不受影响，仍可心跳）。
func (s *Store) SetHostAgentEnabled(ctx context.Context, id string, on bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE hosts SET agent_enabled = $2 WHERE id = $1::uuid`, id, on)
	return err
}

// HostMonitored 判断这台主机的「主机监控」开关是否打开。
// 判定以资产台账为准：按资产编号、名称、源地址/网段匹配到的资产里，
// 只要有一条开了监控就视为开启；完全没有对应资产的新 Agent 按开启处理，
// 免得刚装完还没登记就被静默丢掉指标。
func (s *Store) HostMonitored(ctx context.Context, h *Host) (bool, error) {
	if h == nil {
		return false, nil
	}
	sources, err := s.ListSyslogSources(ctx)
	if err != nil {
		return false, err
	}
	matched := false
	for _, src := range sources {
		score := sourceHostScore(src, h.Hostname, h.IP)
		if h.AssetCode != "" && src.AssetCode == h.AssetCode {
			score = 100
		}
		if score == 0 {
			continue
		}
		matched = true
		if src.MonitorEnabled {
			return true, nil
		}
	}
	return !matched, nil
}

// FilterMonitored 只保留打开了主机监控的主机，供主机监控页使用。
func (s *Store) FilterMonitored(ctx context.Context, hosts []*Host) ([]*Host, error) {
	out := make([]*Host, 0, len(hosts))
	for _, h := range hosts {
		on, err := s.HostMonitored(ctx, h)
		if err != nil {
			return nil, err
		}
		if on {
			out = append(out, h)
		}
	}
	return out, nil
}

func (s *Store) GetHost(ctx context.Context, id string) (*Host, error) {
	h, err := scanHost(s.Pool.QueryRow(ctx, hostSelect+` WHERE h.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

func (s *Store) HostByHostname(ctx context.Context, hostname string) (*Host, error) {
	h, err := scanHost(s.Pool.QueryRow(ctx, hostSelect+` WHERE h.hostname = $1`, hostname))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

func (s *Store) TouchHost(ctx context.Context, id string) error {
	var prev string
	_ = s.Pool.QueryRow(ctx, `SELECT status FROM hosts WHERE id = $1::uuid`, id).Scan(&prev)
	_, err := s.Pool.Exec(ctx, `UPDATE hosts SET last_seen = now(), status = 'online' WHERE id = $1::uuid`, id)
	if err == nil && prev == "offline" {
		if h, e2 := s.GetHost(ctx, id); e2 == nil {
			s.fireEvent("host_online", h)
		}
	}
	return err
}

// UpdateAgentVersion 回写心跳里上报的 Agent 版本，让页面能看到升级是否生效。
func (s *Store) UpdateAgentVersion(ctx context.Context, id, version string) error {
	if version == "" {
		return nil
	}
	_, err := s.Pool.Exec(ctx, `UPDATE hosts SET agent_version = $2 WHERE id = $1::uuid`, id, version)
	return err
}

// MarkStaleOffline 把心跳超时的主机标记为离线，返回本次新离线的主机。
func (s *Store) MarkStaleOffline(ctx context.Context, olderThan time.Duration) ([]*Host, error) {
	// 只有 Agent 主机会持续心跳，断线才能判定为离线；syslog/SNMP 设备没有心跳，
	// 把「一段时间没发日志」当成离线会周期性误报主机状态异常。
	rows, err := s.Pool.Query(ctx, `
		UPDATE hosts SET status = 'offline'
		WHERE status = 'online' AND mode = 'agent'
		  AND (last_seen IS NULL OR last_seen < now() - make_interval(secs => $1))
		RETURNING id::text, hostname, ip, last_seen`, int(olderThan.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Host
	for rows.Next() {
		h := &Host{OS: "linux"}
		if err := rows.Scan(&h.ID, &h.Hostname, &h.IP, &h.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, h := range out {
		s.fireEvent("host_offline", h)
	}
	return out, nil
}

func (s *Store) SetHostLabels(ctx context.Context, id string, labels map[string]string) error {
	b, _ := json.Marshal(labels)
	_, err := s.Pool.Exec(ctx, `UPDATE hosts SET labels = $2::jsonb WHERE id = $1::uuid`, id, string(b))
	return err
}

func (s *Store) DeleteHost(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM hosts WHERE id = $1::uuid`, id)
	return err
}

// HostByIP 按来源 IP 找主机，用于 syslog 报文归属识别。
func (s *Store) HostByIP(ctx context.Context, ip string) (*Host, error) {
	if ip == "" {
		return nil, ErrNotFound
	}
	h, err := scanHost(s.Pool.QueryRow(ctx, hostSelect+` WHERE h.ip = $1 LIMIT 1`, ip))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

// EnsureSyslogHost 为 syslog 来源登记主机（幂等）。
// 已存在的同名主机只刷新 IP/last_seen，绝不把 agent 主机的 mode 覆盖成 syslog，
// 否则同机 rsyslog 转发会让详情页误判为"无 Agent"。
func (s *Store) EnsureSyslogHost(ctx context.Context, hostname, ip string) (*Host, error) {
	if hostname == "" {
		hostname = ip
	}
	if hostname == "" {
		return nil, ErrNotFound
	}
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO hosts(hostname, asset_code, ip, mode, os, os_name, agent_token, status, last_seen)
		VALUES($1, 'TML-' || to_char(now(), 'YYYY') || '-' || lpad(nextval('asset_code_seq')::text, 6, '0'),
		       $2, 'syslog', '', '', $3, 'online', now())
		ON CONFLICT (hostname) DO UPDATE SET
			ip = CASE WHEN hosts.ip = '' OR hosts.ip IS NULL THEN EXCLUDED.ip ELSE hosts.ip END,
			status = 'online',
			last_seen = now()
		RETURNING id::text`, hostname, ip, NewToken(20)).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.GetHost(ctx, id)
}

// CountHostsByMode 统计各接入方式的主机数（agent / syslog / agentless）。
func (s *Store) CountHostsByMode(ctx context.Context) (map[string]int, error) {
	rows, err := s.Pool.Query(ctx, `SELECT mode, count(*) FROM hosts GROUP BY mode`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return nil, err
		}
		out[m] = n
	}
	return out, rows.Err()
}

func decodeLabels(b []byte) map[string]string {
	out := map[string]string{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// decodeAgentState 解析 hosts.agent_state；空值返回 nil，前端按"未上报"处理。
func decodeAgentState(b []byte) map[string]interface{} {
	if len(b) == 0 {
		return nil
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(b, &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// SetAgentState 保存 Agent 心跳里上报的运行状态（熔断原因、阈值、丢弃条数等）。
func (s *Store) SetAgentState(ctx context.Context, id string, state []byte) error {
	_, err := s.Pool.Exec(ctx, `UPDATE hosts SET agent_state = $2::jsonb WHERE id = $1::uuid`, id, string(state))
	return err
}

func NormOS(osName string) string {
	v := strings.ToLower(osName)
	switch {
	case strings.Contains(v, "windows"):
		return "windows"
	case strings.Contains(v, "darwin"), strings.Contains(v, "mac"):
		return "darwin"
	default:
		return "linux"
	}
}
