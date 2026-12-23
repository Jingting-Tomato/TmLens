package store

import (
	"context"
	"time"
)

// FieldDict 字段字典：把日志 fields 里的英文 key 映射成现场自己的显示名。
// TargetKey 非空时还承担「字段归一」：原始 key（正则捕获组 / JSON key）
// 在解析时直接写成这个标准字段名，对所有规则生效；空值只改显示名。
// 前端内置一份默认中文名，库里的记录覆盖同名 key，也可新增全新字段。
type FieldDict struct {
	Key       string    `json:"key"`
	Label     string    `json:"label"`
	Note      string    `json:"note"`
	TargetKey string    `json:"target_key"`
	Builtin   bool      `json:"builtin"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListFieldDict 返回全部自定义字段字典（按 key 排序）。
func (s *Store) ListFieldDict(ctx context.Context) ([]FieldDict, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT key, label, note, target_key, builtin, created_at, updated_at
		FROM parse_field_dict ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FieldDict{}
	for rows.Next() {
		var it FieldDict
		if err := rows.Scan(&it.Key, &it.Label, &it.Note, &it.TargetKey, &it.Builtin, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SaveFieldDict 新增或更新一条字段字典。内置字段的 label 允许现场改名。
func (s *Store) SaveFieldDict(ctx context.Context, in *FieldDict) (*FieldDict, error) {
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO parse_field_dict(key, label, note, target_key, builtin)
		VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(key) DO UPDATE SET
			label = EXCLUDED.label, note = EXCLUDED.note,
			target_key = EXCLUDED.target_key, updated_at = now()
		RETURNING key, label, note, target_key, builtin, created_at, updated_at`,
		in.Key, in.Label, in.Note, in.TargetKey, in.Builtin)
	var it FieldDict
	if err := row.Scan(&it.Key, &it.Label, &it.Note, &it.TargetKey, &it.Builtin, &it.CreatedAt, &it.UpdatedAt); err != nil {
		return nil, err
	}
	return &it, nil
}

// DeleteFieldDict 删除一条字段字典；内置字段同样允许删掉，回到前端默认名。
func (s *Store) DeleteFieldDict(ctx context.Context, key string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM parse_field_dict WHERE key=$1`, key)
	return err
}

// ImportFieldDict 批量导入：key 相同则覆盖，便于现场一次性贴入字段清单。
func (s *Store) ImportFieldDict(ctx context.Context, items []FieldDict) (int, error) {
	n := 0
	for _, it := range items {
		if _, err := s.SaveFieldDict(ctx, &it); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
