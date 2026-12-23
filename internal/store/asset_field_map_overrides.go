package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// AssetFieldMapOverride 是「资产规则库调整」里的字段映射调整。
//
// 它和等级覆盖一样不改写库里已解析的 fields，而是在查询日志时按规则重新映射字段，
// 因此改一次，该资产这类日志的历史与后续记录一起变，不必回填几十万行。
//
// field_map 的口径和解析规则一致：原始字段名 → 标准字段名（如 srcip → src_ip）。
// 匹配优先级（作用域从窄到宽）：parser > event > host。
type AssetFieldMapOverride struct {
	ID        int64             `json:"id"`
	HostIP    string            `json:"host_ip"`
	Scope     string            `json:"scope"`
	MatchKey  string            `json:"match_key"`
	FieldMap  map[string]string `json:"field_map"`
	Note      string            `json:"note"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

const assetFieldMapCols = `id, host_ip, scope, match_key, field_map, note, enabled, created_at, updated_at`

func scanAssetFieldMap(row interface{ Scan(...any) error }) (*AssetFieldMapOverride, error) {
	var o AssetFieldMapOverride
	var fm []byte
	err := row.Scan(&o.ID, &o.HostIP, &o.Scope, &o.MatchKey, &fm, &o.Note,
		&o.Enabled, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	o.FieldMap = map[string]string{}
	_ = json.Unmarshal(fm, &o.FieldMap)
	return &o, nil
}

func normalizeFieldMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// ListAssetFieldMaps 返回全部字段映射调整规则，按 IP、作用域排列。
func (s *Store) ListAssetFieldMaps(ctx context.Context) ([]*AssetFieldMapOverride, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+assetFieldMapCols+`
		FROM asset_field_map_overrides ORDER BY host_ip, scope DESC, match_key, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AssetFieldMapOverride{}
	for rows.Next() {
		o, err := scanAssetFieldMap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ResolveAssetFieldMaps 取全部启用的规则，供查询时重新映射字段。
func (s *Store) ResolveAssetFieldMaps(ctx context.Context) ([]*AssetFieldMapOverride, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+assetFieldMapCols+`
		FROM asset_field_map_overrides WHERE enabled ORDER BY host_ip, scope, match_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AssetFieldMapOverride{}
	for rows.Next() {
		o, err := scanAssetFieldMap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpsertAssetFieldMap 新增或更新一条字段映射调整（同一 IP+作用域+匹配键去重）。
func (s *Store) UpsertAssetFieldMap(ctx context.Context, in *AssetFieldMapOverride) (*AssetFieldMapOverride, error) {
	in.Scope = normalizeScope(in.Scope)
	if in.Scope != "host" && in.MatchKey == "" {
		return nil, errors.New("事件名 / 规则 key 不能为空")
	}
	in.FieldMap = normalizeFieldMap(in.FieldMap)
	if len(in.FieldMap) == 0 {
		return nil, errors.New("字段映射不能为空")
	}
	fm, _ := json.Marshal(in.FieldMap)
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO asset_field_map_overrides(host_ip, scope, match_key, field_map, note, enabled)
		VALUES($1,$2,$3,$4::jsonb,$5,$6)
		ON CONFLICT DO NOTHING
		RETURNING `+assetFieldMapCols,
		in.HostIP, in.Scope, in.MatchKey, string(fm), in.Note, in.Enabled)
	o, err := scanAssetFieldMap(row)
	if err == nil {
		return o, nil
	}
	upd := s.Pool.QueryRow(ctx, `
		UPDATE asset_field_map_overrides SET field_map=$4::jsonb, note=$5, enabled=$6, updated_at=now()
		WHERE host_ip=$1 AND scope=$2 AND match_key=$3
		RETURNING `+assetFieldMapCols,
		in.HostIP, in.Scope, in.MatchKey, string(fm), in.Note, in.Enabled)
	return scanAssetFieldMap(upd)
}

// UpdateAssetFieldMap 按 ID 改一条字段映射调整。
func (s *Store) UpdateAssetFieldMap(ctx context.Context, in *AssetFieldMapOverride) error {
	in.Scope = normalizeScope(in.Scope)
	in.FieldMap = normalizeFieldMap(in.FieldMap)
	if len(in.FieldMap) == 0 {
		return errors.New("字段映射不能为空")
	}
	fm, _ := json.Marshal(in.FieldMap)
	_, err := s.Pool.Exec(ctx, `
		UPDATE asset_field_map_overrides SET host_ip=$2, scope=$3, match_key=$4, field_map=$5::jsonb,
			note=$6, enabled=$7, updated_at=now() WHERE id=$1`,
		in.ID, in.HostIP, in.Scope, in.MatchKey, string(fm), in.Note, in.Enabled)
	return err
}

// DeleteAssetFieldMap 删除一条字段映射调整。
func (s *Store) DeleteAssetFieldMap(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM asset_field_map_overrides WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// traceFieldMap 从 fields["field_map"] 读出「标准字段 → 原始字段」的溯源，兼容两种 map 类型：
// 内存里是 map[string]string，经 JSON 落库再读出来是 map[string]interface{}。
func traceFieldMap(fields map[string]interface{}) map[string]string {
	out := map[string]string{}
	switch t := fields["field_map"].(type) {
	case map[string]string:
		for k, v := range t {
			out[k] = v
		}
	case map[string]interface{}:
		for k, v := range t {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

// ApplyAssetFieldMaps 把字段映射调整作用到一批日志上：一条日志同一作用域只取最窄的一条规则。
// 原始字段名通过 fields["field_map"] 溯源找回，避免重复归一；溯源本身也同步更新，
// 日志详情里仍能看到「原始 → 标准」的真实对应关系。
func ApplyAssetFieldMaps(items []*LogEntry, rules []*AssetFieldMapOverride) {
	if len(items) == 0 || len(rules) == 0 {
		return
	}
	for _, it := range items {
		if it == nil || it.Fields == nil {
			continue
		}
		parserKey, _ := it.Fields["parser"].(string)
		var (
			bestScope = -1
			bestMap   map[string]string
			touched   bool
		)
		for _, o := range rules {
			// 规则留空 IP 表示对所有资产生效。
			if o.HostIP != "" && o.HostIP != it.HostIP {
				continue
			}
			match := false
			switch o.Scope {
			case "host":
				match = true
			case "event":
				match = o.MatchKey == it.Event
			case "parser":
				match = o.MatchKey == parserKey
			}
			if !match {
				continue
			}
			scope := map[string]int{"host": 0, "event": 1, "parser": 2}[o.Scope]
			if scope > bestScope {
				bestScope = scope
				bestMap = o.FieldMap
				touched = true
			}
		}
		if !touched || len(bestMap) == 0 {
			continue
		}
		trace := traceFieldMap(it.Fields)
		for raw, target := range bestMap {
			raw, target = strings.TrimSpace(raw), strings.TrimSpace(target)
			if raw == "" || target == "" {
				continue
			}
			// 找当前字段名：优先溯源里的原始名，其次字段本身就叫原始名。
			cur := ""
			for std, origin := range trace {
				if strings.EqualFold(origin, raw) {
					cur = std
					break
				}
			}
			if cur == "" {
				if _, ok := it.Fields[raw]; ok {
					cur = raw
				}
			}
			if cur == "" || cur == target {
				continue
			}
			v, ok := it.Fields[cur]
			if !ok {
				continue
			}
			// 目标字段已有值时也覆盖：现场配的调整是明确意图，优先于自动归一。
			it.Fields[target] = v
			delete(it.Fields, cur)
			delete(trace, cur)
			trace[target] = raw
		}
		// 溯源回写统一成 map[string]interface{}，和 JSON 反序列化结果一致，
		// 前端按普通对象读取即可。
		if len(trace) > 0 {
			mapped := map[string]interface{}{}
			for k, v := range trace {
				mapped[k] = v
			}
			it.Fields["field_map"] = mapped
		} else {
			delete(it.Fields, "field_map")
		}
	}
}
