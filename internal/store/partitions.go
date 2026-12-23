package store

import (
	"context"
	"fmt"
	"time"
)

// EnsurePartitions 为当月和未来两个月创建日志分区，避免所有数据挤在 default 分区。
func (s *Store) EnsurePartitions(ctx context.Context) error {
	now := time.Now()
	for i := 0; i < 3; i++ {
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, i, 0)
		end := start.AddDate(0, 1, 0)
		name := fmt.Sprintf("logs_%04d_%02d", start.Year(), int(start.Month()))
		sql := fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF logs FOR VALUES FROM ('%s') TO ('%s')`,
			name, start.Format("2006-01-02"), end.Format("2006-01-02"))
		if _, err := s.Pool.Exec(ctx, sql); err != nil {
			return err
		}
	}
	return nil
}
