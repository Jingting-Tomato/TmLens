package store

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// PutFieldOverride 记录一次字段修正。两套日志后端都调用它：
// PG 后端同时会更新 logs.fields；CH 后端只写这里，明细保持不可变。
func (s *Store) PutFieldOverride(ctx context.Context, id int64, fields map[string]interface{}, by string) error {
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO log_field_overrides(log_id, fields, updated_by)
		VALUES ($1, $2::jsonb, $3)
		ON CONFLICT (log_id) DO UPDATE
		  SET fields = EXCLUDED.fields, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		id, string(b), by)
	return err
}

// GetFieldOverrides 批量取出字段修正，供检索结果合并。
// 一次查询取回当前页所有 id，避免逐条查库。
func (s *Store) GetFieldOverrides(ctx context.Context, ids []int64) (map[int64]map[string]interface{}, error) {
	out := map[int64]map[string]interface{}{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT log_id, fields FROM log_field_overrides WHERE log_id = ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		m := map[string]interface{}{}
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		out[id] = m
	}
	return out, rows.Err()
}

// GetFieldOverride 取单条修正，供日志详情接口合并。
func (s *Store) GetFieldOverride(ctx context.Context, id int64) (map[string]interface{}, error) {
	m, err := s.GetFieldOverrides(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	if v, ok := m[id]; ok {
		return v, nil
	}
	return nil, pgx.ErrNoRows
}
