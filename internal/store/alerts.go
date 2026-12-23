package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loglens/loglens/internal/codeid"
)

// AlertCategoryForRule 判定一条告警规则产生的是安全事件还是运维事件。
// 安全事件：日志类规则且限定 category=security（SSH 暴力破解、登录成功、sudo 提权等）。
// 运维事件：离线 / 指标 / 新增端口 / 系统级错误日志等，交给事件中心呈现。
func AlertCategoryForRule(kind string, target map[string]interface{}) string {
	if kind == "log" {
		for _, c := range condStrings(target["category"]) {
			if strings.EqualFold(c, "security") {
				return "security"
			}
		}
	}
	return "ops"
}

func (s *Store) ListRules(ctx context.Context) ([]*AlertRule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, name, enabled, kind, severity, window_s, threshold,
		cooldown_s, target, notify, builtin, alert_level FROM alert_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AlertRule{}
	for rows.Next() {
		r := &AlertRule{}
		var target, notify []byte
		if err := rows.Scan(&r.ID, &r.Name, &r.Enabled, &r.Kind, &r.Severity, &r.WindowS,
			&r.Threshold, &r.CooldownS, &target, &notify, &r.Builtin, &r.AlertLevel); err != nil {
			return nil, err
		}
		r.Target = decodeMap(target)
		r.Notify = decodeMap(notify)
		out = append(out, r)
	}
	return out, rows.Err()
}

func decodeMap(b []byte) map[string]interface{} {
	m := map[string]interface{}{}
	_ = json.Unmarshal(b, &m)
	return m
}

func (s *Store) CreateRule(ctx context.Context, r *AlertRule) (*AlertRule, error) {
	target, _ := json.Marshal(r.Target)
	notify, _ := json.Marshal(orEmpty(r.Notify))
	if r.WindowS <= 0 {
		r.WindowS = 300
	}
	if r.Threshold <= 0 {
		r.Threshold = 1
	}
	if r.CooldownS <= 0 {
		r.CooldownS = 300
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO alert_rules
		(name, enabled, kind, severity, alert_level, window_s, threshold, cooldown_s, target, notify)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb)
		RETURNING id, builtin`,
		r.Name, r.Enabled, r.Kind, r.Severity, r.AlertLevel, r.WindowS, r.Threshold, r.CooldownS,
		string(target), string(notify)).Scan(&r.ID, &r.Builtin)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Store) UpdateRule(ctx context.Context, r *AlertRule) error {
	target, _ := json.Marshal(r.Target)
	notify, _ := json.Marshal(orEmpty(r.Notify))
	_, err := s.Pool.Exec(ctx, `UPDATE alert_rules SET name=$2, enabled=$3, kind=$4, severity=$5, alert_level=$6,
		window_s=$7, threshold=$8, cooldown_s=$9, target=$10::jsonb, notify=$11::jsonb WHERE id=$1`,
		r.ID, r.Name, r.Enabled, r.Kind, r.Severity, r.AlertLevel, r.WindowS, r.Threshold, r.CooldownS,
		string(target), string(notify))
	return err
}

func (s *Store) DeleteRule(ctx context.Context, id int64) error {
	// 内置规则也允许删除：安全中心/事件中心都要能清掉不需要的规则；
	// 内置项随程序初始化，误删后重启不会自动补回，但可通过规则包重新导入。
	_, err := s.Pool.Exec(ctx, `DELETE FROM alert_rules WHERE id = $1`, id)
	return err
}

type AlertQuery struct {
	Status   string
	HostID   string
	Category string // security / ops / ''（全部）
	Limit    int
}

const alertSelect = `SELECT id, rule_id, rule_name, kind, COALESCE(host_id::text,''), hostname, severity, alert_level,
	title, detail, status, hit_count, first_seen, last_seen, acked_by, acked_at, resolved_at,
	COALESCE(merge_key,''), hits, COALESCE(advice,''), COALESCE(category,'') FROM alerts`

func scanAlert(row interface{ Scan(...any) error }) (*Alert, error) {
	a := &Alert{}
	var detail, hitsRaw []byte
	var hostID string
	if err := row.Scan(&a.ID, &a.RuleID, &a.RuleName, &a.Kind, &hostID, &a.Hostname, &a.Severity, &a.AlertLevel,
		&a.Title, &detail, &a.Status, &a.HitCount, &a.FirstSeen, &a.LastSeen,
		&a.AckedBy, &a.AckedAt, &a.ResolvedAt, &a.MergeKey, &hitsRaw, &a.Advice, &a.Category); err != nil {
		return nil, err
	}
	if hostID != "" {
		a.HostID = &hostID
	}
	a.Detail = decodeMap(detail)
	a.Hits = decodeHits(hitsRaw)
	a.AlertID = codeid.AlertID(a.ID, a.FirstSeen)
	return a, nil
}

func (s *Store) ListAlerts(ctx context.Context, q AlertQuery) ([]*Alert, error) {
	where := "1=1"
	args := []any{}
	if q.Status != "" && q.Status != "all" {
		args = append(args, q.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if q.HostID != "" {
		args = append(args, q.HostID)
		where += fmt.Sprintf(" AND host_id = $%d::uuid", len(args))
	}
	if q.Category != "" {
		args = append(args, q.Category)
		where += fmt.Sprintf(" AND COALESCE(category,'') = $%d", len(args))
	}
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	args = append(args, limit)
	rows, err := s.Pool.Query(ctx, alertSelect+` WHERE `+where+
		fmt.Sprintf(` ORDER BY last_seen DESC LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Alert{}
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpsertAlert 同一规则 + 同一归并键（默认同主机）在 open/acked 状态下只保留一条告警，
// 累加命中次数、把每条命中证据追加进 hits；超过 mergeWindowS 则另开一条。
func (s *Store) UpsertAlert(ctx context.Context, a *Alert, mergeKey string, mergeWindowS int) (*Alert, error) {
	detail, _ := json.Marshal(orEmpty(a.Detail))
	hit := EventHit{TS: time.Now().Format("2006-01-02 15:04:05"), Summary: a.Title, Detail: a.Detail}
	if raw, ok := a.Detail["原始日志"]; ok {
		hit.Raw = toStringVal(raw)
	} else if raw, ok := a.Detail["消息"]; ok {
		hit.Raw = toStringVal(raw)
	}
	hitJSON, _ := json.Marshal([]EventHit{hit})
	var host any
	if a.HostID != nil && *a.HostID != "" {
		host = *a.HostID
	}
	if mergeKey == "" {
		// 未显式给键时退回「规则 + 主机」口径，兼容离线/指标/新增端口等无源 IP 的告警。
		mergeKey = "host:" + a.Hostname
	}
	var id int64
	win := mergeWindowS
	if win <= 0 {
		win = 86400 // 未配置窗口时按天归并，避免永久累积到同一条
	}
	err := s.Pool.QueryRow(ctx, `
		UPDATE alerts SET
			hits = hits || $3::jsonb, hit_count = hit_count + 1, last_seen = now(), detail = $4::jsonb,
			advice = $5, title = $6, severity = $7, alert_level = $8, category = $10
		WHERE id = (
			SELECT id FROM alerts WHERE rule_id IS NOT DISTINCT FROM $1 AND merge_key = $2
			  AND status <> 'resolved' AND last_seen >= now() - ($9::text || ' seconds')::interval
			ORDER BY last_seen DESC LIMIT 1
		)
		RETURNING id`, a.RuleID, mergeKey, string(hitJSON), string(detail), a.Advice,
		a.Title, a.Severity, a.AlertLevel, strconv.Itoa(win), a.Category).Scan(&id)
	if err == nil {
		return scanAlert(s.Pool.QueryRow(ctx, alertSelect+` WHERE id = $1`, id))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	err = s.Pool.QueryRow(ctx, `
		INSERT INTO alerts(rule_id, rule_name, kind, host_id, hostname, severity, alert_level, title, detail,
			merge_key, hits, advice, category)
		VALUES($1,$2,$3,$4::uuid,$5,$6,$7,$8,$9::jsonb,$10,$11::jsonb,$12,$13)
		RETURNING id`, a.RuleID, a.RuleName, a.Kind, host, a.Hostname, a.Severity, a.AlertLevel,
		a.Title, string(detail), mergeKey, string(hitJSON), a.Advice, a.Category).Scan(&id)
	if err != nil {
		return nil, err
	}
	return scanAlert(s.Pool.QueryRow(ctx, alertSelect+` WHERE id = $1`, id))
}

func (s *Store) GetAlert(ctx context.Context, id int64) (*Alert, error) {
	return scanAlert(s.Pool.QueryRow(ctx, alertSelect+` WHERE id = $1`, id))
}

func (s *Store) SetAlertStatus(ctx context.Context, id int64, status, user string) error {
	switch status {
	case "acked":
		_, err := s.Pool.Exec(ctx, `UPDATE alerts SET status='acked', acked_by=$2, acked_at=now() WHERE id=$1`, id, user)
		return err
	case "resolved":
		_, err := s.Pool.Exec(ctx, `UPDATE alerts SET status='resolved', resolved_at=now() WHERE id=$1`, id)
		return err
	case "open":
		_, err := s.Pool.Exec(ctx, `UPDATE alerts SET status='open', acked_by='', acked_at=NULL WHERE id=$1`, id)
		return err
	}
	return fmt.Errorf("未知状态: %s", status)
}

// DeleteAlerts 批量删除告警（列表勾选删除 / 清空）。
func (s *Store) DeleteAlerts(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM alerts WHERE id = ANY($1)`, ids)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// DeleteAllAlerts 清空全部告警，category 非空时只清该分类（security / ops）。
func (s *Store) DeleteAllAlerts(ctx context.Context, category string) (int64, error) {
	if category == "" {
		tag, err := s.Pool.Exec(ctx, `DELETE FROM alerts`)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM alerts WHERE category = $1`, category)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) CountAlertsByStatus(ctx context.Context, category ...string) (map[string]int, error) {
	q := `SELECT status, count(*) FROM alerts`
	var args []any
	if len(category) > 0 && category[0] != "" {
		args = append(args, category[0])
		q += ` WHERE COALESCE(category,'') = $1`
	}
	q += ` GROUP BY status`
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var c int
		if err := rows.Scan(&st, &c); err != nil {
			return nil, err
		}
		out[st] = c
	}
	return out, rows.Err()
}

// AlertTrend 告警数量趋势。category 可选（security / ops），不传表示全部。
func (s *Store) AlertTrend(ctx context.Context, from, to time.Time, step time.Duration, category ...string) ([]TimeBucket, error) {
	q := `SELECT date_bin(make_interval(secs => $3), first_seen, $1::timestamptz) b, count(*)
		FROM alerts WHERE first_seen >= $1 AND first_seen <= $2`
	args := []any{from, to, int(step.Seconds())}
	if len(category) > 0 && category[0] != "" {
		q += ` AND COALESCE(category,'') = $4`
		args = append(args, category[0])
	}
	q += ` GROUP BY b ORDER BY b`
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimeBucket{}
	for rows.Next() {
		var t TimeBucket
		if err := rows.Scan(&t.TS, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AlertLevelCounts 告警等级（Alert-level 0-7）分布，首页「安全等级 TOP5」用。
// 早期数据还没写 alert_level（-1），按设备原始 severity 推导，和列表里显示的级别保持一致。
func (s *Store) AlertLevelCounts(ctx context.Context, from, to time.Time, category ...string) (map[string]int, error) {
	q := `SELECT CASE
			WHEN alert_level BETWEEN 0 AND 7 THEN alert_level
			WHEN lower(severity) IN ('emergency','emerg') THEN 7
			WHEN lower(severity) = 'alert' THEN 6
			WHEN lower(severity) IN ('critical','crit') THEN 5
			WHEN lower(severity) IN ('error','err') THEN 4
			WHEN lower(severity) IN ('warning','warn') THEN 3
			WHEN lower(severity) = 'notice' THEN 2
			WHEN lower(severity) = 'info' THEN 1
			ELSE 0 END AS lvl, count(*)
		FROM alerts WHERE first_seen >= $1 AND first_seen <= $2`
	args := []any{from, to}
	if len(category) > 0 && category[0] != "" {
		q += ` AND COALESCE(category,'') = $3`
		args = append(args, category[0])
	}
	q += ` GROUP BY 1`
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var lv, c int
		if err := rows.Scan(&lv, &c); err != nil {
			return nil, err
		}
		out[strconv.Itoa(lv)] += c
	}
	return out, rows.Err()
}
