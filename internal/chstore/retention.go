package chstore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// chTS 把时间转成 ClickHouse DateTime64(3) 可接受的字面量。
func chTS(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.000")
}

// CountLogsBefore 统计时间点之前的日志条数。
func (s *Store) CountLogsBefore(ctx context.Context, before time.Time) (int64, error) {
	data, err := s.query(ctx, fmt.Sprintf(
		"SELECT count() AS c FROM %s.logs WHERE ts < toDateTime64('%s', 3)", s.Database, chTS(before)))
	if err != nil {
		return 0, err
	}
	var row struct {
		C flexInt `json:"c"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &row); err != nil {
		return 0, err
	}
	return int64(row.C), nil
}

// DeleteLogsBefore 提交 ClickHouse 删除变更。变更在后台合并完成，
// 返回提交时命中的行数，供存储管理页显示本次清理规模。
func (s *Store) DeleteLogsBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.CountLogsBefore(ctx, before)
	if err != nil || n == 0 {
		return n, err
	}
	q := fmt.Sprintf("ALTER TABLE %s.logs DELETE WHERE ts < toDateTime64('%s', 3)", s.Database, chTS(before))
	if err := s.exec(ctx, q, nil); err != nil {
		return 0, err
	}
	return n, nil
}

// LogStorageInfo 从 system.parts 读取活跃分区的行数与磁盘占用，避免全表扫描。
func (s *Store) LogStorageInfo(ctx context.Context) (*store.LogStorageInfo, error) {
	data, err := s.query(ctx, fmt.Sprintf(`
		SELECT sum(rows) AS rows, sum(bytes_on_disk) AS bytes,
		       toUnixTimestamp(min(min_time)) * 1000 AS oldest_ms
		FROM system.parts
		WHERE database = '%s' AND table = 'logs' AND active`, s.Database))
	if err != nil {
		return nil, err
	}
	var row struct {
		Rows     flexInt `json:"rows"`
		Bytes    flexInt `json:"bytes"`
		OldestMS flexInt `json:"oldest_ms"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &row); err != nil {
		return nil, err
	}
	out := &store.LogStorageInfo{Rows: int64(row.Rows), Bytes: int64(row.Bytes)}
	if row.OldestMS > 0 {
		out.Oldest = time.UnixMilli(int64(row.OldestMS)).Local().Format("2006-01-02 15:04")
	}
	return out, nil
}

// TruncateAll 清空 ClickHouse 在线日志。TRUNCATE TABLE 是同步 DDL，
// 返回后查询侧立刻看不到旧数据；nextSeq 不在这里动，重启后由 resumeSeq 重新对齐。
func (s *Store) TruncateAll(ctx context.Context) error {
	return s.exec(ctx, fmt.Sprintf("TRUNCATE TABLE %s.logs", s.Database), nil)
}
