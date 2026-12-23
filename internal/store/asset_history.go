package store

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// AssetHistoryLog 是一次「历史日志拉取」的暂存结果。
//
// 为什么单独存一层而不是直接入库：现场设备的历史日志往往又旧又杂，
// 用来看清「这台机器到底是什么、在报什么」很有价值，但直接灌进日志库
// 会污染审计口径、撑爆留存窗口。所以先解析成标准条目暂存（不入日志库，
// 日志分析里看不到），人确认后再点「入库」才真正写进日志明细。
//
// 每台资产/每个 IP 只有一行，重新拉取整行覆盖（"覆盖更新"），
// 不会因为反复拉取而堆出多份快照。
type AssetHistoryLog struct {
	HostKey     string      `json:"host_key"`
	Hostname    string      `json:"hostname"`
	IP          string      `json:"ip"`
	SourceKind  string      `json:"source_kind"` // remotefile | api | paste
	SourceDesc  string      `json:"source_desc"`
	FetchedAt   time.Time   `json:"fetched_at"`
	Total       int         `json:"total"`    // 拉到的原始行数
	Parsed      int         `json:"parsed"`   // 解析成功并保留的条数（≤1000）
	Imported    int         `json:"imported"` // 已入库条数
	Lines       []*LogEntry `json:"lines"`
	Error       string      `json:"error"`
	CommittedAt *time.Time  `json:"committed_at,omitempty"`
	CommittedBy string      `json:"committed_by"`
}

const assetHistoryCols = `host_key, hostname, ip, source_kind, source_desc, fetched_at,
	total, parsed, imported, lines, error, committed_at, committed_by`

func scanAssetHistory(row interface{ Scan(...any) error }) (*AssetHistoryLog, error) {
	var h AssetHistoryLog
	var raw []byte
	if err := row.Scan(&h.HostKey, &h.Hostname, &h.IP, &h.SourceKind, &h.SourceDesc,
		&h.FetchedAt, &h.Total, &h.Parsed, &h.Imported, &raw, &h.Error,
		&h.CommittedAt, &h.CommittedBy); err != nil {
		return nil, err
	}
	h.Lines = []*LogEntry{}
	if len(raw) > 0 {
		// 暂存内容按 logparse 的产物原样存，反序列化失败不影响元信息展示。
		_ = json.Unmarshal(raw, &h.Lines)
	}
	return &h, nil
}

// SaveAssetHistory 整行覆盖写：每次拉取就是一次新的快照，
// 语义上必须"替换"而不是"追加"，否则 1000 条上限毫无意义。
func (s *Store) SaveAssetHistory(ctx context.Context, h *AssetHistoryLog) error {
	lines, err := json.Marshal(h.Lines)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO asset_history_logs
		(host_key, hostname, ip, source_kind, source_desc, fetched_at, total, parsed,
		 imported, lines, error, committed_at, committed_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,0,$9,$10,NULL,'')
		ON CONFLICT (host_key) DO UPDATE SET
			hostname=$2, ip=$3, source_kind=$4, source_desc=$5, fetched_at=$6,
			total=$7, parsed=$8, imported=0, lines=$9, error=$10,
			committed_at=NULL, committed_by=''`,
		h.HostKey, h.Hostname, h.IP, h.SourceKind, h.SourceDesc, h.FetchedAt,
		h.Total, h.Parsed, lines, h.Error)
	return err
}

func (s *Store) GetAssetHistory(ctx context.Context, key string) (*AssetHistoryLog, error) {
	return scanAssetHistory(s.Pool.QueryRow(ctx,
		`SELECT `+assetHistoryCols+` FROM asset_history_logs WHERE host_key=$1`, key))
}

func (s *Store) DeleteAssetHistory(ctx context.Context, key string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM asset_history_logs WHERE host_key=$1`, key)
	return err
}

// MarkAssetHistoryCommitted 记录"这批暂存已经入库"，保留条目方便回看，
// 但界面上的「入库」按钮要据此置灰，避免同一批日志被重复写两遍。
func (s *Store) MarkAssetHistoryCommitted(ctx context.Context, key, user string, imported int) error {
	_, err := s.Pool.Exec(ctx, `UPDATE asset_history_logs
		SET imported=$2, committed_at=now(), committed_by=$3 WHERE host_key=$1`,
		key, imported, user)
	return err
}

// AssetHistoryStamp 是列表页要的轻量信息：只告诉前端"这台资产有过历史日志拉取、
// 有几条暂存、入没入库"，不用把 1000 条明细整份带出来。
type AssetHistoryStamp struct {
	HostKey     string     `json:"host_key"`
	Hostname    string     `json:"hostname"`
	IP          string     `json:"ip"`
	FetchedAt   time.Time  `json:"fetched_at"`
	Parsed      int        `json:"parsed"`
	Committed   bool       `json:"committed"`
	CommittedAt *time.Time `json:"committed_at,omitempty"`
}

func (s *Store) ListAssetHistoryStamps(ctx context.Context) ([]AssetHistoryStamp, error) {
	rows, err := s.Pool.Query(ctx, `SELECT host_key, hostname, ip, fetched_at, parsed,
		(committed_at IS NOT NULL), committed_at FROM asset_history_logs
		ORDER BY fetched_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetHistoryStamp{}
	for rows.Next() {
		var x AssetHistoryStamp
		if err := rows.Scan(&x.HostKey, &x.Hostname, &x.IP, &x.FetchedAt, &x.Parsed,
			&x.Committed, &x.CommittedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AssetHistoryKeyFor 把资产标识归一成暂存主键。
// 台账条目用 s<id>（id=0 的虚拟资产用 IP），探测结果用 IP，
// 两边都能定位到同一台机器时不会因为入口不同而存成两份。
func AssetHistoryKeyFor(sourceID int64, ip string) string {
	if sourceID > 0 {
		return "s" + strconv.FormatInt(sourceID, 10)
	}
	return ip
}
