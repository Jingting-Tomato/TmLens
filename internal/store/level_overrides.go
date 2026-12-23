package store

import (
	"context"
	"errors"
	"time"
)

// LevelOverride 是一条「某资产 + 某类日志」的日志等级覆盖规则。
//
// 它不改写库里的 risk 列，而是在查询日志时按规则覆盖，所以：
//   - 改一条规则，历史日志和后续日志一起变，不需要回填几十万行；
//   - PostgreSQL / ClickHouse 两套存储后端共用同一段 Go 代码。
//
// 匹配优先级（作用域从窄到宽）：
//
//	parser（命中某条解析规则）> event（某事件名）> host（该 IP 的全部日志）。
//	同一作用域、同一个 IP 只保留一条（唯一约束由 Upsert 语义保证）。
type LevelOverride struct {
	ID        int64     `json:"id"`
	HostIP    string    `json:"host_ip"`
	Scope     string    `json:"scope"`
	MatchKey  string    `json:"match_key"`
	Risk      int       `json:"risk"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const levelOverrideCols = `id, host_ip, scope, match_key, risk, note, enabled, created_at, updated_at`

func scanLevelOverride(row interface{ Scan(...any) error }) (*LevelOverride, error) {
	var o LevelOverride
	err := row.Scan(&o.ID, &o.HostIP, &o.Scope, &o.MatchKey, &o.Risk, &o.Note,
		&o.Enabled, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func normalizeScope(s string) string {
	switch s {
	case "host", "event", "parser":
		return s
	default:
		return "event"
	}
}

// ListLevelOverrides 返回全部覆盖规则，按 IP、作用域排列。
func (s *Store) ListLevelOverrides(ctx context.Context) ([]*LevelOverride, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+levelOverrideCols+`
		FROM event_level_overrides ORDER BY host_ip, scope DESC, match_key, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*LevelOverride{}
	for rows.Next() {
		o, err := scanLevelOverride(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ResolveLevelOverrides 取全部启用的规则，供查询时覆盖 risk。
func (s *Store) ResolveLevelOverrides(ctx context.Context) ([]*LevelOverride, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+levelOverrideCols+`
		FROM event_level_overrides WHERE enabled ORDER BY host_ip, scope, match_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*LevelOverride{}
	for rows.Next() {
		o, err := scanLevelOverride(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpsertLevelOverride 新增或更新一条规则。
// 同一 (host_ip, scope, match_key) 视为同一条，重复写入即更新，避免页面连点产生重复规则。
func (s *Store) UpsertLevelOverride(ctx context.Context, in *LevelOverride) (*LevelOverride, error) {
	if in.Risk < 0 || in.Risk > 7 {
		return nil, errors.New("日志等级必须在 0-7 之间")
	}
	in.Scope = normalizeScope(in.Scope)
	if in.Scope != "host" && in.MatchKey == "" {
		return nil, errors.New("事件名 / 规则 key 不能为空")
	}
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO event_level_overrides(host_ip, scope, match_key, risk, note, enabled)
		VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT DO NOTHING
		RETURNING `+levelOverrideCols,
		in.HostIP, in.Scope, in.MatchKey, in.Risk, in.Note, in.Enabled)
	o, err := scanLevelOverride(row)
	if err == nil {
		return o, nil
	}
	// 已存在：直接更新这条
	upd := s.Pool.QueryRow(ctx, `
		UPDATE event_level_overrides SET risk=$3, note=$4, enabled=$5, updated_at=now()
		WHERE host_ip=$1 AND scope=$2 AND match_key=$3
		RETURNING `+levelOverrideCols,
		in.HostIP, in.Scope, in.MatchKey, in.Risk, in.Note, in.Enabled)
	return scanLevelOverride(upd)
}

// UpdateLevelOverride 按 ID 改一条规则。
func (s *Store) UpdateLevelOverride(ctx context.Context, in *LevelOverride) error {
	if in.Risk < 0 || in.Risk > 7 {
		return errors.New("日志等级必须在 0-7 之间")
	}
	in.Scope = normalizeScope(in.Scope)
	_, err := s.Pool.Exec(ctx, `
		UPDATE event_level_overrides SET host_ip=$2, scope=$3, match_key=$4, risk=$5,
			note=$6, enabled=$7, updated_at=now() WHERE id=$1`,
		in.ID, in.HostIP, in.Scope, in.MatchKey, in.Risk, in.Note, in.Enabled)
	return err
}

// DeleteLevelOverride 删除一条规则。
func (s *Store) DeleteLevelOverride(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM event_level_overrides WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ApplyLevelOverrides 把覆盖规则作用到一批日志上：一条日志只取最窄作用域的那条规则。
// hostIP 是这条日志的资产 IP（查询时按 host_id 从台账回填，见 handleLogs）。
func ApplyLevelOverrides(items []*LogEntry, rules []*LevelOverride) {
	if len(items) == 0 || len(rules) == 0 {
		return
	}
	for _, it := range items {
		if it == nil || it.HostIP == "" {
			continue
		}
		var (
			bestRisk  = -1
			bestScope = -1 // host=0 < event=1 < parser=2
			parserKey = ""
		)
		if it.Fields != nil {
			parserKey, _ = it.Fields["parser"].(string)
		}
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
				bestRisk = o.Risk
			}
		}
		if bestRisk >= 0 {
			// 记录原始等级，详情里能解释「为什么这条是这个等级」。
			if it.Fields == nil {
				it.Fields = map[string]interface{}{}
			}
			if _, exists := it.Fields["risk_original"]; !exists {
				it.Fields["risk_original"] = it.Risk
			}
			it.Fields["risk_override"] = true
			it.Risk = bestRisk
		}
	}
}
