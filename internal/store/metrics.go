package store

import (
	"context"
	"encoding/json"
	"time"
)

// InsertMetrics 批量写入采样点（同一时间点重复写入时覆盖）。
func (s *Store) InsertMetrics(ctx context.Context, list []*Metric) error {
	if len(list) == 0 {
		return nil
	}
	batch := &batchBuilder{}
	for _, m := range list {
		var det []byte
		if m.Details != nil {
			det, _ = json.Marshal(m.Details)
		}
		batch.add(`INSERT INTO host_metrics
			(host_id, ts, cpu_pct, mem_pct, swap_pct, load1, load5, load15, disk_pct,
			 net_rx_bps, net_tx_bps, proc_count, details)
			VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb)
			ON CONFLICT (host_id, ts) DO NOTHING`,
			m.HostID, m.TS, m.CPUPct, m.MemPct, m.SwapPct, m.Load1, m.Load5, m.Load15,
			m.DiskPct, m.NetRxBps, m.NetTxBps, m.ProcNum, nullJSON(det))
	}
	return s.execBatch(ctx, batch)
}

type SeriesPoint struct {
	TS      time.Time `json:"ts"`
	CPU     float64   `json:"cpu_pct"`
	Mem     float64   `json:"mem_pct"`
	Swap    float64   `json:"swap_pct"`
	Disk    float64   `json:"disk_pct"`
	Load1   float64   `json:"load1"`
	NetRx   float64   `json:"net_rx_bps"`
	NetTx   float64   `json:"net_tx_bps"`
	Samples int       `json:"samples"`
}

// MetricSeries 按默认磁盘 / 网口重算历史曲线：优先从每次采样的明细里取对应项，
// 老数据没有明细时回退到 Agent 上报的聚合值。diskMount / ifaceName 为空即回退。
func (s *Store) MetricSeries(ctx context.Context, hostID string, from, to time.Time, step time.Duration, diskMount, ifaceName string) ([]SeriesPoint, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT date_bin(make_interval(secs => $4), ts, $3::timestamptz) AS b,
		       avg(cpu_pct), avg(mem_pct), avg(swap_pct),
		       avg(COALESCE(
		         (SELECT (x->>'used_pct')::float8
		            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(details->'disks') = 'array'
		                                          THEN details->'disks' ELSE '[]'::jsonb END) x
		           WHERE x->>'mount' = $5 LIMIT 1), disk_pct)),
		       avg(load1),
		       avg(COALESCE(
		         (SELECT (x->>'rx_bps')::float8
		            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(details->'interfaces') = 'array'
		                                          THEN details->'interfaces' ELSE '[]'::jsonb END) x
		           WHERE x->>'name' = $6 LIMIT 1), net_rx_bps)),
		       avg(COALESCE(
		         (SELECT (x->>'tx_bps')::float8
		            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(details->'interfaces') = 'array'
		                                          THEN details->'interfaces' ELSE '[]'::jsonb END) x
		           WHERE x->>'name' = $6 LIMIT 1), net_tx_bps)),
		       count(*)
		FROM host_metrics
		WHERE host_id = $1::uuid AND ts >= $2 AND ts <= $3
		GROUP BY b ORDER BY b`, hostID, from, to, int(step.Seconds()), diskMount, ifaceName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesPoint{}
	for rows.Next() {
		var p SeriesPoint
		if err := rows.Scan(&p.TS, &p.CPU, &p.Mem, &p.Swap, &p.Disk, &p.Load1, &p.NetRx, &p.NetTx, &p.Samples); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LatestDetails 返回主机最近一次采集的明细快照（网卡、磁盘、进程）。
func (s *Store) LatestDetails(ctx context.Context, hostID string) (*Details, time.Time, error) {
	var raw []byte
	var ts time.Time
	var procNum int
	var load1, load5, load15, swapPct float64
	// proc_count / load* 存在独立列里（不在 details JSON 中），一并带出来，
	// 否则详情页的「进程数」「负载」只能显示占位符。
	err := s.Pool.QueryRow(ctx,
		`SELECT COALESCE(details,'{}'::jsonb), ts, proc_count, load1, load5, load15, swap_pct
		   FROM host_metrics WHERE host_id = $1::uuid ORDER BY ts DESC LIMIT 1`,
		hostID).Scan(&raw, &ts, &procNum, &load1, &load5, &load15, &swapPct)
	if err != nil {
		return nil, ts, err
	}
	d := &Details{}
	_ = json.Unmarshal(raw, d)
	d.ProcNum, d.Load1, d.Load5, d.Load15 = procNum, load1, load5, load15
	d.SwapPct = swapPct
	return d, ts, nil
}

// Prune 清理过期采样点与日志。二者保留期可能不同：开了归档时日志要等
// 归档文件落地后才能删，指标则不受归档影响，所以拆成两个函数。
func (s *Store) Prune(ctx context.Context, retentionDays int) (int64, int64, error) {
	m, err := s.PruneMetrics(ctx, retentionDays)
	if err != nil {
		return m, 0, err
	}
	l, err := s.PruneLogs(ctx, retentionDays)
	return m, l, err
}

func (s *Store) PruneMetrics(ctx context.Context, days int) (int64, error) {
	cut := time.Now().AddDate(0, 0, -days)
	tag, err := s.Pool.Exec(ctx, `DELETE FROM host_metrics WHERE ts < $1`, cut)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) PruneLogs(ctx context.Context, days int) (int64, error) {
	cut := time.Now().AddDate(0, 0, -days)
	tag, err := s.Pool.Exec(ctx, `DELETE FROM logs WHERE ts < $1`, cut)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
