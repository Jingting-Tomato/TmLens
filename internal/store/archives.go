package store

import (
	"context"
	"time"
)

type Archive struct {
	ID         int64      `json:"id"`
	Day        string     `json:"day"`
	Rows       int64      `json:"rows"`
	Bytes      int64      `json:"bytes"`      // 压缩后文件字节数
	RawBytes   int64      `json:"raw_bytes"`  // 压缩前 CSV 字节数，用于算压缩比
	Path       string     `json:"path"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// ArchiveGet 按天查归档记录（一天一个文件）。
func (s *Store) ArchiveGet(ctx context.Context, day time.Time) (*Archive, error) {
	a := &Archive{}
	err := s.Pool.QueryRow(ctx, `SELECT id, to_char(day,'YYYY-MM-DD'), rows, bytes, raw_bytes, path, status,
		error, created_at, finished_at FROM log_archives WHERE day = $1::date`, day).Scan(
		&a.ID, &a.Day, &a.Rows, &a.Bytes, &a.RawBytes, &a.Path, &a.Status, &a.Error, &a.CreatedAt, &a.FinishedAt)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Store) ArchiveCreate(ctx context.Context, day time.Time) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO log_archives(day, status) VALUES($1::date,'exporting')
		ON CONFLICT (day) DO UPDATE SET status = 'exporting', error = ''
		RETURNING id`, day).Scan(&id)
	return id, err
}

func (s *Store) ArchiveFinish(ctx context.Context, id int64, rows, bytes, rawBytes int64, path, status, errMsg string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE log_archives
		SET rows = $2, bytes = $3, raw_bytes = $4, path = $5, status = $6, error = $7, finished_at = now()
		WHERE id = $1`, id, rows, bytes, rawBytes, path, status, errMsg)
	return err
}

func (s *Store) ArchiveList(ctx context.Context, limit int) ([]*Archive, error) {
	if limit <= 0 || limit > 500 {
		limit = 120
	}
	rows, err := s.Pool.Query(ctx, `SELECT id, to_char(day,'YYYY-MM-DD'), rows, bytes, raw_bytes, path, status,
		error, created_at, finished_at FROM log_archives ORDER BY day DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Archive{}
	for rows.Next() {
		a := &Archive{}
		if err := rows.Scan(&a.ID, &a.Day, &a.Rows, &a.Bytes, &a.RawBytes, &a.Path, &a.Status,
			&a.Error, &a.CreatedAt, &a.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ArchiveListOldest 按日期从旧到新返回已完成归档，供离线数据按容量清理时逐个淘汰。
func (s *Store) ArchiveListOldest(ctx context.Context, limit int) ([]*Archive, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.Pool.Query(ctx, `SELECT id, to_char(day,'YYYY-MM-DD'), rows, bytes, raw_bytes, path, status,
		error, created_at, finished_at FROM log_archives
		WHERE status = 'done' ORDER BY day ASC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Archive{}
	for rows.Next() {
		a := &Archive{}
		if err := rows.Scan(&a.ID, &a.Day, &a.Rows, &a.Bytes, &a.RawBytes, &a.Path, &a.Status,
			&a.Error, &a.CreatedAt, &a.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ArchiveByID(ctx context.Context, id int64) (*Archive, error) {
	a := &Archive{}
	err := s.Pool.QueryRow(ctx, `SELECT id, to_char(day,'YYYY-MM-DD'), rows, bytes, raw_bytes, path, status,
		error, created_at, finished_at FROM log_archives WHERE id = $1`, id).Scan(
		&a.ID, &a.Day, &a.Rows, &a.Bytes, &a.RawBytes, &a.Path, &a.Status, &a.Error, &a.CreatedAt, &a.FinishedAt)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Store) ArchiveDelete(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM log_archives WHERE id = $1`, id)
	return err
}

// ArchiveRestore 从远程备份恢复本地文件后登记归档记录：同日期已存在则更新为 done，
// 否则新建。day 形如 2026-12-03，path 是归档目录内的相对文件名。
func (s *Store) ArchiveRestore(ctx context.Context, day string, bytes, rawBytes, rows int64, path string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO log_archives(day, rows, bytes, raw_bytes, path, status, finished_at)
		VALUES($1::date, $2, $3, $4, $5, 'done', now())
		ON CONFLICT (day) DO UPDATE SET rows = EXCLUDED.rows, bytes = EXCLUDED.bytes,
			raw_bytes = EXCLUDED.raw_bytes, path = EXCLUDED.path, status = 'done',
			error = '', finished_at = now()`,
		day, rows, bytes, rawBytes, path)
	return err
}

// ArchiveSum 返回归档文件总数、压缩后总字节、压缩前总字节、已归档原始日志条数。
func (s *Store) ArchiveSum(ctx context.Context) (files int, bytes, rawBytes, rows int64, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(bytes),0), COALESCE(sum(raw_bytes),0), COALESCE(sum(rows),0)
		FROM log_archives WHERE status = 'done'`).Scan(&files, &bytes, &rawBytes, &rows)
	return
}

// EarliestLog 返回 before 之前最早的日志时间；没有数据时 ok=false。
func (s *Store) EarliestLog(ctx context.Context, before time.Time) (time.Time, bool, error) {
	var t *time.Time
	if err := s.Pool.QueryRow(ctx, `SELECT min(ts) FROM logs WHERE ts < $1`, before).Scan(&t); err != nil {
		return time.Time{}, false, err
	}
	if t == nil {
		return time.Time{}, false, nil
	}
	return *t, true, nil
}

// LogsInRange 统计区间内的日志条数与原始字节数（用于归档前预估）。
func (s *Store) LogsInRange(ctx context.Context, from, to time.Time) (rows int64, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM logs WHERE ts >= $1 AND ts < $2`, from, to).Scan(&rows)
	return
}

// DailyStat 是按天统计的在线日志量（非 ClickHouse 部署的回退口径）。
type DailyStat struct {
	Day   string `json:"day"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

// DailyTotals 是 PostgreSQL 后端的在线总量回退。
func (s *Store) DailyTotals(ctx context.Context) (int64, int64, error) {
	var rows, bytes int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(length(raw) + length(message)),0) FROM logs`).Scan(&rows, &bytes)
	return rows, bytes, err
}

// DailyStats 按天统计在线日志条数与正文原文字节数，供归档页展示。
func (s *Store) DailyStats(ctx context.Context, limit int) ([]DailyStat, error) {
	if limit <= 0 || limit > 400 {
		limit = 60
	}
	rows, err := s.Pool.Query(ctx, `SELECT to_char(day,'YYYY-MM-DD'), rows, bytes FROM (
		SELECT date_trunc('day', ts)::date AS day, count(*) AS rows,
		       sum(COALESCE(length(raw), length(message), 0)) AS bytes
		FROM logs GROUP BY 1 ORDER BY 1 DESC LIMIT $1) t`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DailyStat{}
	for rows.Next() {
		var d DailyStat
		if err := rows.Scan(&d.Day, &d.Rows, &d.Bytes); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DeleteLogsRange(ctx context.Context, from, to time.Time) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM logs WHERE ts >= $1 AND ts < $2`, from, to)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// StorageInfo 返回库体积、logs 体量与估算行数，用于「归档」页展示容量水位。
type StorageInfo struct {
	DBSize      int64 `json:"db_size"`
	LogsSize    int64 `json:"logs_size"`
	LogsRows    int64 `json:"logs_rows"`
	OldestLog   string `json:"oldest_log"`
	ArchiveSize int64 `json:"archive_size"`
	ArchiveRows int64 `json:"archive_rows"`
	ArchiveFiles int   `json:"archive_files"`
}

func (s *Store) StorageInfo(ctx context.Context) (*StorageInfo, error) {
	info := &StorageInfo{}
	// logs 是分区表，父表本身不占空间，体积与行数都要把分区加总
	err := s.Pool.QueryRow(ctx, `
		SELECT pg_database_size(current_database()),
		       COALESCE((SELECT sum(pg_total_relation_size(c.oid)) FROM pg_class c
		                 JOIN pg_inherits i ON i.inhrelid = c.oid
		                 WHERE i.inhparent = 'logs'::regclass), 0),
		       COALESCE((SELECT sum(GREATEST(c.reltuples, 0))::bigint FROM pg_class c
		                 JOIN pg_inherits i ON i.inhrelid = c.oid
		                 WHERE i.inhparent = 'logs'::regclass), 0),
		       COALESCE((SELECT to_char(min(ts),'YYYY-MM-DD HH24:MI') FROM logs),'')`).
		Scan(&info.DBSize, &info.LogsSize, &info.LogsRows, &info.OldestLog)
	if err != nil {
		return nil, err
	}
	info.ArchiveFiles, info.ArchiveSize, _, info.ArchiveRows, _ = s.ArchiveSum(ctx)
	return info, nil
}
