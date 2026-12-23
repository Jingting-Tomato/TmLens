package chstore

// 日志归档在 ClickHouse 侧的能力：按天流式导出 CSV、按天删除、整表导入恢复。
// 放在 chstore 而不是 archive 包，是为了让 HTTP 细节和 ClickHouse 方言只出现在一处。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ArchiveColumns 导出 CSV 的列顺序，恢复时按这个顺序 INSERT。
// 比旧 PostgreSQL 版多一列 summary（ClickHouse 表独有），其余完全对齐。
const ArchiveColumns = `id, ts, host_id, hostname, source, category, severity, level, risk,
	facility, app, event, message, summary, fields, raw`

// DayStat 是按天统计的在线日志量；Bytes 是日志正文的原文字节数（估算值）。
type DayStat struct {
	Day   string `json:"day"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

// onlineSizeExpr 与归档 CSV 的 16 列口径一致，用于估算在线日志的原始大小。
const onlineSizeExpr = `length(toString(id)) + length(toString(ts)) + length(host_id) + length(hostname) +
	length(source) + length(category) + length(severity) + length(toString(level)) +
	length(toString(risk)) + length(facility) + length(app) + length(event) +
	length(message) + length(summary) + length(fields) + length(raw)`

// DailyTotals 返回在线日志总条数与原始大小（不受按天 limit 影响）。
func (s *Store) DailyTotals(ctx context.Context) (int64, int64, error) {
	data, err := s.query(ctx, fmt.Sprintf(
		"SELECT count() AS rows, sum(%s) AS bytes FROM %s.logs", onlineSizeExpr, s.Database))
	if err != nil {
		return 0, 0, err
	}
	var row struct {
		Rows  flexInt `json:"rows"`
		Bytes flexInt `json:"bytes"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &row); err != nil {
		return 0, 0, err
	}
	return int64(row.Rows), int64(row.Bytes), nil
}

// DailyStats 按天返回在线日志的条数与原始大小，供归档页展示「每天的在线数据」。
func (s *Store) DailyStats(ctx context.Context, limit int) ([]DayStat, error) {
	if limit <= 0 || limit > 400 {
		limit = 60
	}
	sql := fmt.Sprintf(`SELECT toString(toDate(ts)) AS day, count() AS rows,
		sum(%s) AS bytes FROM %s.logs GROUP BY day ORDER BY day DESC LIMIT %d`,
		onlineSizeExpr, s.Database, limit)
	data, err := s.query(ctx, sql)
	if err != nil {
		return nil, err
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
	out := make([]DayStat, 0, len(lines))
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		var row struct {
			Day   string  `json:"day"`
			Rows  flexInt `json:"rows"`
			Bytes flexInt `json:"bytes"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return nil, err
		}
		out = append(out, DayStat{Day: row.Day, Rows: int64(row.Rows), Bytes: int64(row.Bytes)})
	}
	return out, nil
}

// streamQuery 把查询结果流式写到 w。归档文件可能上百 MB，绝不能一次性读进内存。
func (s *Store) streamQuery(ctx context.Context, sql string, w io.Writer) error {
	u := s.URL + "/?database=" + url.QueryEscape(s.Database)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(sql))
	if err != nil {
		return err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("clickhouse %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// ExportCSV 按天导出日志为 CSV（无表头，按 ts 排序），写入 w，返回实际导出行数。
// 行数先独立 count：CSV 字段里可能含换行，不能用换行符计数。
func (s *Store) ExportCSV(ctx context.Context, from, to time.Time, w io.Writer) (int64, error) {
	rows, err := s.CountLogsRange(ctx, from, to)
	if err != nil || rows == 0 {
		return rows, err
	}
	sql := fmt.Sprintf(`SELECT %s FROM %s.logs
		WHERE ts >= toDateTime64('%s', 3) AND ts < toDateTime64('%s', 3)
		ORDER BY ts FORMAT CSV`, ArchiveColumns, s.Database, chTS(from), chTS(to))
	return rows, s.streamQuery(ctx, sql, w)
}

// CountLogsRange 统计 [from, to) 的日志条数。
func (s *Store) CountLogsRange(ctx context.Context, from, to time.Time) (int64, error) {
	data, err := s.query(ctx, fmt.Sprintf(
		"SELECT count() AS c FROM %s.logs WHERE ts >= toDateTime64('%s', 3) AND ts < toDateTime64('%s', 3)",
		s.Database, chTS(from), chTS(to)))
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

// DeleteLogsRange 删除 [from, to) 的日志。mutations_sync=2 等合并真正完成再返回，
// 避免「归档文件已落盘、库里数据还在」的窗口期。
func (s *Store) DeleteLogsRange(ctx context.Context, from, to time.Time) (int64, error) {
	n, err := s.CountLogsRange(ctx, from, to)
	if err != nil || n == 0 {
		return n, err
	}
	q := fmt.Sprintf(`ALTER TABLE %s.logs DELETE
		WHERE ts >= toDateTime64('%s', 3) AND ts < toDateTime64('%s', 3)
		SETTINGS mutations_sync = 2`, s.Database, chTS(from), chTS(to))
	if err := s.exec(ctx, q, nil); err != nil {
		return 0, err
	}
	return n, nil
}

// ImportCSV 从 CSV 流恢复日志，返回实际写入条数。
// exec 的 rows 参数走 io.MultiReader，文件由调用方流式传入，不整块入内存。
func (s *Store) ImportCSV(ctx context.Context, r io.Reader) (int64, error) {
	before, err := s.totalRows(ctx)
	if err != nil {
		return 0, err
	}
	sql := fmt.Sprintf("INSERT INTO %s.logs (%s) FORMAT CSV", s.Database, ArchiveColumns)
	if err := s.exec(ctx, sql, r); err != nil {
		return 0, err
	}
	after, err := s.totalRows(ctx)
	if err != nil {
		return after - before, err // 导入成功但统计失败时仍返回估算条数
	}
	return after - before, nil
}

func (s *Store) totalRows(ctx context.Context) (int64, error) {
	data, err := s.query(ctx, fmt.Sprintf("SELECT count() AS c FROM %s.logs", s.Database))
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

// EarliestLogBefore 返回 before 之前最早的日志时间；没有数据时 ok=false。
func (s *Store) EarliestLogBefore(ctx context.Context, before time.Time) (time.Time, bool, error) {
	data, err := s.query(ctx, fmt.Sprintf(
		"SELECT toString(min(ts)) AS t FROM %s.logs WHERE ts < toDateTime64('%s', 3)",
		s.Database, chTS(before)))
	if err != nil {
		return time.Time{}, false, err
	}
	var row struct {
		T string `json:"t"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &row); err != nil {
		return time.Time{}, false, err
	}
	if row.T == "" || strings.HasPrefix(row.T, "1970-01-01") {
		return time.Time{}, false, nil
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05.000", row.T, time.UTC)
	if err != nil {
		return time.Time{}, false, err
	}
	return t, true, nil
}
