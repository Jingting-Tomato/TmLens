package store

import (
	"context"
	"time"
)

// CountLogsBefore 统计时间点之前的日志条数（父表自动覆盖全部分区）。
func (s *Store) CountLogsBefore(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM logs WHERE ts < $1`, before).Scan(&n)
	return n, err
}

// DeleteLogsBefore 删除时间点之前的日志。归档仍由调用方保证「先导出再删除」。
func (s *Store) DeleteLogsBefore(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM logs WHERE ts < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// LogStorageInfo 在线日志的行数、分区体积与最早日志时间。
func (s *Store) LogStorageInfo(ctx context.Context) (*LogStorageInfo, error) {
	out := &LogStorageInfo{}
	err := s.Pool.QueryRow(ctx, `
		SELECT count(*),
		       COALESCE((SELECT sum(pg_total_relation_size(c.oid)) FROM pg_class c
		                 JOIN pg_inherits i ON i.inhrelid = c.oid
		                 WHERE i.inhparent = 'logs'::regclass), 0),
		       COALESCE(to_char(min(ts), 'YYYY-MM-DD HH24:MI'), '')`).
		Scan(&out.Rows, &out.Bytes, &out.Oldest)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TruncateAll 清空 PostgreSQL 后端的在线日志（含所有分区），序号从头开始。
func (s *Store) TruncateAll(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `TRUNCATE TABLE logs RESTART IDENTITY`)
	return err
}
