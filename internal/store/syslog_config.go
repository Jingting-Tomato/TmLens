package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// SyslogSource 是一台 syslog 上报设备的登记信息。
// 存在的意义：设备只能按 IP/主机名识别，而这两者都可能变（DHCP、换机、汇聚器改名），
// 登记表是把「审计口径」固定下来的地方。
//
// 这张表同时充当「资产台账」：资产管理页维护的型号、位置、负责人、上报编码
// 与 syslog 匹配所用的 match_ip/match_host 存在同一行，避免两边各维护一份而对不上。
type SyslogSource struct {
	ID        int64  `json:"id"`
	AssetCode string `json:"asset_code"` // 资产编号：TML-YYYY-NNNNNN，自动分配、全局唯一、不可修改
	Name      string `json:"name"`
	MatchIP   string `json:"match_ip"`
	MatchHost string `json:"match_host"`
	Kind      string `json:"kind"`
	Vendor    string `json:"vendor"`
	// 资产标识：设备类型（一级）/ 设备子项 / 系统 / 数据库。
	// 候选项来自「资产标识库」，但存的是名称而不是库里的 id——
	// 标识库删条目、改名不该把已有资产的身份打空；现场也可以直接写库外的值。
	DeviceType   string `json:"device_type"`
	DeviceNode   string `json:"device_node"`
	OSName       string `json:"os_name"`
	DBName       string `json:"db_name"`
	Category     string `json:"category"`
	Note         string `json:"note"`
	SourceType   string `json:"source_type"`
	Encoding     string `json:"encoding"`
	Model        string `json:"model"`
	Location     string `json:"location"`      // 地理位置
	RoomLocation string `json:"room_location"` // 机房位置
	RackLocation string `json:"rack_location"` // 上架位置
	Owner        string `json:"owner"`
	CollectModes string `json:"collect_modes"`
	CollectItems string `json:"collect_items"`
	// LogEnabled 是「日志审计」开关。关掉后这台资产的日志在接收环节直接丢弃
	// （syslog 报文、Agent 上报都算），和主机监控完全独立：
	// 只想要指标的机器可以关掉日志，只想要日志的机器可以关掉监控。
	LogEnabled     bool      `json:"log_enabled"`
	MonitorEnabled bool      `json:"monitor_enabled"`
	MonitorMode    string    `json:"monitor_mode"`
	MonitorConfig  string    `json:"monitor_config"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SyslogRule 是入库前的匹配规则。
type SyslogRule struct {
	ID          int64     `json:"id"`
	Seq         int       `json:"seq"`
	MatchType   string    `json:"match_type"` // ip | hostname | regex
	Pattern     string    `json:"pattern"`
	Action      string    `json:"action"` // accept | drop
	SetName     string    `json:"set_name"`
	SetKind     string    `json:"set_kind"`
	SetVendor   string    `json:"set_vendor"`
	SetCategory string    `json:"set_category"`
	SetSeverity string    `json:"set_severity"`
	Enabled     bool      `json:"enabled"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"created_at"`
}

const sourceCols = `id, asset_code, name, match_ip, match_host, kind, vendor, category, note,
	source_type, encoding, model, location, room_location, rack_location, owner, collect_modes,
	collect_items, log_enabled, monitor_enabled, monitor_mode, monitor_config, enabled,
	created_at, updated_at, device_type, device_node, os_name, db_name`

func scanSource(row interface {
	Scan(...any) error
}) (*SyslogSource, error) {
	var s SyslogSource
	err := row.Scan(&s.ID, &s.AssetCode, &s.Name, &s.MatchIP, &s.MatchHost, &s.Kind, &s.Vendor,
		&s.Category, &s.Note, &s.SourceType, &s.Encoding, &s.Model, &s.Location, &s.RoomLocation,
		&s.RackLocation, &s.Owner, &s.CollectModes, &s.CollectItems, &s.LogEnabled,
		&s.MonitorEnabled, &s.MonitorMode, &s.MonitorConfig, &s.Enabled, &s.CreatedAt, &s.UpdatedAt,
		&s.DeviceType, &s.DeviceNode, &s.OSName, &s.DBName)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// ListSyslogSources 返回全部登记设备（按名字排序，方便对照）。
func (s *Store) ListSyslogSources(ctx context.Context) ([]SyslogSource, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+sourceCols+` FROM syslog_sources ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyslogSource{}
	for rows.Next() {
		it, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

// CountEnabledSources 统计当前启用的资产台账条目数。
// 授权额度按「实时启用的资产」计算：停用不计额度、重新计入即占名额，
// 不用 hosts 表的累计注册数（主机会因离线、改名反复出现，台账才是唯一台账）。
func (s *Store) CountEnabledSources(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM syslog_sources WHERE enabled`).Scan(&n)
	return n, err
}

// DisableSourcesOverQuota 按资产编号顺序保留前 limit 个已启用资产，
// 其余停用并归还名额。limit <= 0 时不处理。
// 排序用 asset_code（编号里含年份+序号），同一编号再按 id，保证结果稳定可预期。
func (s *Store) DisableSourcesOverQuota(ctx context.Context, limit int) (int, error) {
	if limit < 0 {
		limit = 0
	}
	tag, err := s.Pool.Exec(ctx, `
		WITH ranked AS (
			SELECT id, row_number() OVER (ORDER BY asset_code, id) AS rn
			FROM syslog_sources WHERE enabled
		)
		UPDATE syslog_sources s SET enabled = FALSE
		FROM ranked r WHERE s.id = r.id AND r.rn > $1`, limit)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// SaveSyslogSource 新增或更新（ID == 0 视为新增）。
// 资产台账是资产名称的唯一来源；保存后同步刷新关联主机的显示名，
// 避免「资产管理改名了，主机监控还叫旧名字」。
func (s *Store) SaveSyslogSource(ctx context.Context, in *SyslogSource) (*SyslogSource, error) {
	if in.SourceType == "" {
		in.SourceType = "syslog"
	}
	if in.Encoding == "" {
		in.Encoding = "utf-8"
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var old *SyslogSource
	if in.ID > 0 {
		old, err = scanSource(tx.QueryRow(ctx, `SELECT `+sourceCols+` FROM syslog_sources WHERE id=$1`, in.ID))
		if err != nil {
			return nil, err
		}
	}

	var it *SyslogSource
	if in.ID > 0 {
		row := tx.QueryRow(ctx, `UPDATE syslog_sources SET
			name=$2, match_ip=$3, match_host=$4, kind=$5, vendor=$6,
			category=$7, note=$8, source_type=$9, encoding=$10, model=$11,
			location=$12, room_location=$13, rack_location=$14, owner=$15,
			collect_modes=$16, collect_items=$17, log_enabled=$18,
			monitor_enabled=$19, monitor_mode=$20, monitor_config=$21, enabled=$22,
			device_type=$23, device_node=$24, os_name=$25, db_name=$26,
			updated_at=now()
			WHERE id=$1 RETURNING `+sourceCols,
			in.ID, in.Name, in.MatchIP, in.MatchHost, in.Kind, in.Vendor, in.Category, in.Note,
			in.SourceType, in.Encoding, in.Model, in.Location, in.RoomLocation, in.RackLocation, in.Owner,
			in.CollectModes, in.CollectItems, in.LogEnabled, in.MonitorEnabled, in.MonitorMode,
			in.MonitorConfig, in.Enabled,
			in.DeviceType, in.DeviceNode, in.OSName, in.DBName)
		it, err = scanSource(row)
	} else {
		// 资产编号：若这台资产已经有对应的主机（Agent 先注册），沿用主机编号，
		// 避免同一个机器在「资产台账」和「主机监控」显示成两个号；否则按序列新发一个。
		adopted, err := s.adoptAssetCode(ctx, tx, *in)
		if err != nil {
			return nil, err
		}
		row := tx.QueryRow(ctx, `INSERT INTO syslog_sources
			(asset_code, name, match_ip, match_host, kind, vendor, category, note,
			 source_type, encoding, model, location, room_location, rack_location, owner,
			 collect_modes, collect_items, log_enabled, monitor_enabled, monitor_mode, monitor_config, enabled,
			 device_type, device_node, os_name, db_name)
			VALUES(COALESCE(NULLIF($1::text, ''), 'TML-' || to_char(now(), 'YYYY') || '-' ||
			         lpad(nextval('asset_code_seq')::text, 6, '0')),
			       $2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,
			       $23,$24,$25,$26) RETURNING `+sourceCols,
			adopted, in.Name, in.MatchIP, in.MatchHost, in.Kind, in.Vendor, in.Category, in.Note,
			in.SourceType, in.Encoding, in.Model, in.Location, in.RoomLocation, in.RackLocation, in.Owner,
			in.CollectModes, in.CollectItems, in.LogEnabled, in.MonitorEnabled, in.MonitorMode,
			in.MonitorConfig, in.Enabled,
			in.DeviceType, in.DeviceNode, in.OSName, in.DBName)
		it, err = scanSource(row)
	}
	if err != nil {
		return nil, err
	}
	if err := s.syncHostAssetName(ctx, tx, old, it); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return it, nil
}

// adoptAssetCode 尝试沿用匹配主机的资产编号（该编号未被其它资产占用时）。
// 返回空串表示没有可借用的编号，由调用方按序列新发。
func (s *Store) adoptAssetCode(ctx context.Context, q queryRows, src SyslogSource) (string, error) {
	ids, err := s.matchingHostIDs(ctx, q, src)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	var code string
	err = q.QueryRow(ctx, `
		SELECT h.asset_code FROM hosts h
		WHERE h.id::text = ANY($1::text[]) AND h.asset_code <> ''
		  AND NOT EXISTS (SELECT 1 FROM syslog_sources x WHERE x.asset_code = h.asset_code)
		LIMIT 1`, ids).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return code, nil
}

// syncHostAssetName 把资产改名同步到 hosts.hostname。
// 新名字若已被另一台主机占用则跳过写入，读侧仍由 AssetDisplayNames 以台账为准。
func (s *Store) syncHostAssetName(ctx context.Context, tx pgx.Tx, old, cur *SyslogSource) error {
	ids := []string{}
	seen := map[string]bool{}
	add := func(list []string) {
		for _, id := range list {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if old != nil {
		list, err := s.matchingHostIDs(ctx, tx, *old)
		if err != nil {
			return err
		}
		add(list)
	}
	list, err := s.matchingHostIDs(ctx, tx, *cur)
	if err != nil {
		return err
	}
	add(list)
	if len(ids) == 0 || cur.Name == "" {
		return nil
	}

	// 逐台改名：旧实现把 ids 里所有主机一次性改成同一个名字，
	// 只要集合里有两台主机就会撞 hosts.hostname 唯一约束，导致整张资产保存失败。
	// 逐台更新并跳过已被占用的主机，同步失败也不阻断资产保存。
	for _, id := range ids {
		_, err := tx.Exec(ctx,
			`UPDATE hosts SET hostname=$1 WHERE id::text=$2
			 AND NOT EXISTS (SELECT 1 FROM hosts WHERE hostname=$1 AND id::text<>$2)`,
			cur.Name, id)
		if err != nil {
			return nil // 兼容性兜底：同步失败不能阻断资产保存
		}
	}
	return nil
}

func (s *Store) DeleteSyslogSource(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM syslog_sources WHERE id=$1`, id)
	return err
}

// DeleteSyslogSources 批量删除资产登记信息（历史日志不受影响）。
func (s *Store) DeleteSyslogSources(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM syslog_sources WHERE id = ANY($1)`, ids)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SetSyslogSourcesEnabled 批量启用/停用资产。
func (s *Store) SetSyslogSourcesEnabled(ctx context.Context, ids []int64, enabled bool) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE syslog_sources SET enabled=$2, updated_at=now() WHERE id = ANY($1)`, ids, enabled)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SetSyslogSourcesCategory 批量设置资产默认分类。
func (s *Store) SetSyslogSourcesCategory(ctx context.Context, ids []int64, category string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE syslog_sources SET category=$2, updated_at=now() WHERE id = ANY($1)`, ids, category)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

const ruleCols = `id, seq, match_type, pattern, action, set_name, set_kind, set_vendor,
	set_category, set_severity, enabled, note, created_at`

func scanRule(row interface {
	Scan(...any) error
}) (*SyslogRule, error) {
	var r SyslogRule
	err := row.Scan(&r.ID, &r.Seq, &r.MatchType, &r.Pattern, &r.Action, &r.SetName, &r.SetKind,
		&r.SetVendor, &r.SetCategory, &r.SetSeverity, &r.Enabled, &r.Note, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) ListSyslogRules(ctx context.Context) ([]SyslogRule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+ruleCols+` FROM syslog_rules ORDER BY seq, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyslogRule{}
	for rows.Next() {
		it, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

func (s *Store) SaveSyslogRule(ctx context.Context, in *SyslogRule) (*SyslogRule, error) {
	if in.ID > 0 {
		row := s.Pool.QueryRow(ctx, `UPDATE syslog_rules SET
			seq=$2, match_type=$3, pattern=$4, action=$5, set_name=$6, set_kind=$7,
			set_vendor=$8, set_category=$9, set_severity=$10, enabled=$11, note=$12
			WHERE id=$1 RETURNING `+ruleCols,
			in.ID, in.Seq, in.MatchType, in.Pattern, in.Action, in.SetName, in.SetKind,
			in.SetVendor, in.SetCategory, in.SetSeverity, in.Enabled, in.Note)
		return scanRule(row)
	}
	row := s.Pool.QueryRow(ctx, `INSERT INTO syslog_rules
		(seq, match_type, pattern, action, set_name, set_kind, set_vendor, set_category, set_severity, enabled, note)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING `+ruleCols,
		in.Seq, in.MatchType, in.Pattern, in.Action, in.SetName, in.SetKind,
		in.SetVendor, in.SetCategory, in.SetSeverity, in.Enabled, in.Note)
	return scanRule(row)
}

func (s *Store) DeleteSyslogRule(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM syslog_rules WHERE id=$1`, id)
	return err
}

// SyslogSourceStat 是设备台账里展示的「最近上报」与「运行状态」信息，
// 取自 hosts 表 + 最新一条 host_metrics，让资产管理页也能像主机监控一样
// 看到 CPU / 内存 / 磁盘 / 带宽 / 运行时长，而不必来回切换页面。
type SyslogSourceStat struct {
	ID        string     `json:"id"` // hosts 表 id（UUID），供资产管理页下发 Agent 指令时定位主机
	AssetCode string     `json:"asset_code"`
	Hostname  string     `json:"hostname"`
	IP        string     `json:"ip"`
	Status    string     `json:"status"`
	LastSeen  *time.Time `json:"last_seen"`
	Mode      string     `json:"mode"`
	CPU       float64    `json:"cpu_pct"`
	Mem       float64    `json:"mem_pct"`
	Disk      float64    `json:"disk_pct"`
	NetRx     float64    `json:"net_rx_bps"`
	NetTx     float64    `json:"net_tx_bps"`
	Uptime    float64    `json:"uptime_s"`
}

func (s *Store) SyslogHostStats(ctx context.Context) ([]SyslogSourceStat, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT h.id, h.asset_code, h.hostname, h.ip, h.status, h.last_seen, h.mode,
		       COALESCE(m.cpu_pct,0), COALESCE(m.mem_pct,0), COALESCE(m.disk_pct,0),
		       COALESCE(m.net_rx_bps,0), COALESCE(m.net_tx_bps,0),
		       COALESCE((m.details->>'uptime_s')::float8, 0)
		FROM hosts h
		LEFT JOIN LATERAL (
			SELECT cpu_pct, mem_pct, disk_pct, net_rx_bps, net_tx_bps, details
			FROM host_metrics WHERE host_id = h.id ORDER BY ts DESC LIMIT 1
		) m ON TRUE
		WHERE h.mode IN ('agent', 'snmp', 'syslog')
		ORDER BY h.last_seen DESC NULLS LAST
		LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyslogSourceStat{}
	for rows.Next() {
		var it SyslogSourceStat
		if err := rows.Scan(&it.ID, &it.AssetCode, &it.Hostname, &it.IP, &it.Status, &it.LastSeen, &it.Mode,
			&it.CPU, &it.Mem, &it.Disk, &it.NetRx, &it.NetTx, &it.Uptime); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// UpdateAssetMonitor 只更新监控相关列，供弹窗里每个监控方式独立「测试并保存」使用，
// 不触碰台账基本信息（名称/匹配/编码/分类等由整窗保存负责）。
func (s *Store) UpdateAssetMonitor(ctx context.Context, id int64, enabled bool, mode, config string) (*SyslogSource, error) {
	row := s.Pool.QueryRow(ctx, `UPDATE syslog_sources SET
		monitor_enabled=$2, monitor_mode=$3, monitor_config=$4, updated_at=now()
		WHERE id=$1 RETURNING `+sourceCols, id, enabled, mode, config)
	return scanSource(row)
}
