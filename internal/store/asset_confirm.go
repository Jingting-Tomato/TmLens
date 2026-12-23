package store

import (
	"context"
	"time"
)

// AssetConfirmRule 是探测结果的自动确认规则。
// 与 syslog_rules 分开存放：后者决定日志收不收，前者决定探测到的主机
// 是自动登记为资产、还是自动忽略，两者互不干扰。
type AssetConfirmRule struct {
	ID          int64     `json:"id"`
	Seq         int       `json:"seq"`
	MatchType   string    `json:"match_type"` // ip | hostname
	Pattern     string    `json:"pattern"`
	Action      string    `json:"action"` // confirm | ignore
	SetName     string    `json:"set_name"`
	SetKind     string    `json:"set_kind"`
	SetVendor   string    `json:"set_vendor"`
	SetCategory string    `json:"set_category"`
	Enabled     bool      `json:"enabled"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"created_at"`
}

// IgnoredAsset 是被明确忽略的探测结果。
type IgnoredAsset struct {
	IP        string    `json:"ip"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

const assetConfirmRuleCols = `id, seq, match_type, pattern, action, set_name, set_kind,
	set_vendor, set_category, enabled, note, created_at`

func scanAssetConfirmRule(row interface{ Scan(...any) error }) (*AssetConfirmRule, error) {
	var r AssetConfirmRule
	if err := row.Scan(&r.ID, &r.Seq, &r.MatchType, &r.Pattern, &r.Action, &r.SetName,
		&r.SetKind, &r.SetVendor, &r.SetCategory, &r.Enabled, &r.Note, &r.CreatedAt); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListAssetConfirmRules 按 seq 升序返回规则（首条命中生效）。
func (s *Store) ListAssetConfirmRules(ctx context.Context) ([]AssetConfirmRule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+assetConfirmRuleCols+` FROM asset_confirm_rules ORDER BY seq, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetConfirmRule{}
	for rows.Next() {
		r, err := scanAssetConfirmRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// SaveAssetConfirmRule 新增或更新一条规则。
func (s *Store) SaveAssetConfirmRule(ctx context.Context, in *AssetConfirmRule) (*AssetConfirmRule, error) {
	if in.ID > 0 {
		return scanAssetConfirmRule(s.Pool.QueryRow(ctx, `UPDATE asset_confirm_rules SET
			seq=$1, match_type=$2, pattern=$3, action=$4, set_name=$5, set_kind=$6,
			set_vendor=$7, set_category=$8, enabled=$9, note=$10
			WHERE id=$11 RETURNING `+assetConfirmRuleCols,
			in.Seq, in.MatchType, in.Pattern, in.Action, in.SetName, in.SetKind,
			in.SetVendor, in.SetCategory, in.Enabled, in.Note, in.ID))
	}
	return scanAssetConfirmRule(s.Pool.QueryRow(ctx, `INSERT INTO asset_confirm_rules
		(seq, match_type, pattern, action, set_name, set_kind, set_vendor, set_category, enabled, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+assetConfirmRuleCols,
		in.Seq, in.MatchType, in.Pattern, in.Action, in.SetName, in.SetKind,
		in.SetVendor, in.SetCategory, in.Enabled, in.Note))
}

func (s *Store) DeleteAssetConfirmRule(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM asset_confirm_rules WHERE id=$1`, id)
	return err
}

// ListIgnoredAssets 返回忽略名单。
func (s *Store) ListIgnoredAssets(ctx context.Context) ([]IgnoredAsset, error) {
	rows, err := s.Pool.Query(ctx, `SELECT ip, note, created_at FROM ignored_assets ORDER BY ip`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IgnoredAsset{}
	for rows.Next() {
		var a IgnoredAsset
		if err := rows.Scan(&a.IP, &a.Note, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddIgnoredAssets 批量加入忽略名单，已存在的 IP 直接跳过。
func (s *Store) AddIgnoredAssets(ctx context.Context, ips []string, note string) (int, error) {
	if len(ips) == 0 {
		return 0, nil
	}
	tag, err := s.Pool.Exec(ctx, `INSERT INTO ignored_assets(ip, note)
		SELECT DISTINCT unnest($1::text[]), $2 ON CONFLICT (ip) DO NOTHING`, ips, note)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (s *Store) DeleteIgnoredAsset(ctx context.Context, ip string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM ignored_assets WHERE ip=$1`, ip)
	return err
}
