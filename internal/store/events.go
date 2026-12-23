package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loglens/loglens/internal/codeid"
)

func toStringVal(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		b, _ := json.Marshal(t)
		return strings.TrimSpace(string(b))
	}
}

// ---------- 事件订阅 ----------

func (s *Store) ListEventSubscriptions(ctx context.Context) ([]*EventSubscription, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT es.id, es.name, es.kind, es.enabled, es.severity, es.event_level, es.conditions,
		       es.cooldown_s, es.notify, es.builtin, es.created_at, es.updated_at,
		       COALESCE(st.n, 0), st.last
		FROM event_subscriptions es
		LEFT JOIN (
			SELECT sub_id, count(*) AS n, max(created_at) AS last FROM events GROUP BY sub_id
		) st ON st.sub_id = es.id
		ORDER BY es.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*EventSubscription{}
	for rows.Next() {
		es := &EventSubscription{}
		var cond []byte
		if err := rows.Scan(&es.ID, &es.Name, &es.Kind, &es.Enabled, &es.Severity, &es.EventLevel, &cond,
			&es.CooldownS, &es.Notify, &es.Builtin, &es.CreatedAt, &es.UpdatedAt, &es.Hits, &es.LastHit); err != nil {
			return nil, err
		}
		es.Conditions = map[string]interface{}{}
		if len(cond) > 0 {
			_ = json.Unmarshal(cond, &es.Conditions)
		}
		out = append(out, es)
	}
	return out, rows.Err()
}

func (s *Store) GetEventSubscription(ctx context.Context, id int64) (*EventSubscription, error) {
	var es EventSubscription
	var cond []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT id, name, kind, enabled, severity, event_level, conditions, cooldown_s, notify, builtin, created_at, updated_at
		FROM event_subscriptions WHERE id = $1`, id).
		Scan(&es.ID, &es.Name, &es.Kind, &es.Enabled, &es.Severity, &es.EventLevel, &cond,
			&es.CooldownS, &es.Notify, &es.Builtin, &es.CreatedAt, &es.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	es.Conditions = map[string]interface{}{}
	if len(cond) > 0 {
		_ = json.Unmarshal(cond, &es.Conditions)
	}
	return &es, nil
}

func (s *Store) CreateEventSubscription(ctx context.Context, es *EventSubscription) (*EventSubscription, error) {
	cond, _ := json.Marshal(orEmpty(es.Conditions))
	if es.Severity == "" {
		es.Severity = "info"
	}
	if es.Kind == "" {
		es.Kind = "log"
	}
	var out EventSubscription
	var raw []byte
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO event_subscriptions(name, kind, enabled, severity, event_level, conditions, cooldown_s, notify)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8)
		RETURNING id, name, kind, enabled, severity, event_level, conditions, cooldown_s, notify, builtin, created_at, updated_at`,
		es.Name, es.Kind, es.Enabled, es.Severity, es.EventLevel, string(cond), es.CooldownS, es.Notify).
		Scan(&out.ID, &out.Name, &out.Kind, &out.Enabled, &out.Severity, &out.EventLevel, &raw,
			&out.CooldownS, &out.Notify, &out.Builtin, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return nil, err
	}
	out.Conditions = es.Conditions
	return &out, nil
}

func (s *Store) UpdateEventSubscription(ctx context.Context, es *EventSubscription) error {
	cond, _ := json.Marshal(orEmpty(es.Conditions))
	var raw []byte
	err := s.Pool.QueryRow(ctx, `
		UPDATE event_subscriptions SET
			name=$2, kind=$3, enabled=$4, severity=$5, event_level=$6, conditions=$7::jsonb,
			cooldown_s=$8, notify=$9, updated_at=now()
		WHERE id=$1
		RETURNING id, name, kind, enabled, severity, event_level, conditions, cooldown_s, notify, builtin, created_at, updated_at`,
		es.ID, es.Name, es.Kind, es.Enabled, es.Severity, es.EventLevel, string(cond), es.CooldownS, es.Notify).
		Scan(&es.ID, &es.Name, &es.Kind, &es.Enabled, &es.Severity, &es.EventLevel, &raw,
			&es.CooldownS, &es.Notify, &es.Builtin, &es.CreatedAt, &es.UpdatedAt)
	return err
}

func (s *Store) DeleteEventSubscription(ctx context.Context, id int64) error {
	// 内置订阅也允许删除：事件中心要能清掉不再需要的运维订阅。
	// 历史事件保留（events.sub_id 只是弱关联），不随订阅级联删除。
	var exists bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_subscriptions WHERE id=$1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM event_subscriptions WHERE id=$1`, id)
	return err
}

// ---------- 事件记录 ----------

type EventQuery struct {
	Status   string
	Kind     string
	SubID    int64
	HostID   string
	Hostname string
	Limit    int
}

func (s *Store) ListEvents(ctx context.Context, q EventQuery) ([]*Event, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	where := []string{"TRUE"}
	args := []interface{}{}
	add := func(cond string, v interface{}) {
		args = append(args, v)
		where = append(where, cond+"$"+itoa(len(args)))
	}
	if q.Status != "" && q.Status != "all" {
		add("status = ", q.Status)
	}
	if q.Kind != "" && q.Kind != "all" {
		add("kind = ", q.Kind)
	}
	if q.SubID > 0 {
		add("sub_id = ", q.SubID)
	}
	if q.HostID != "" {
		add("host_id::text = ", q.HostID)
	}
	if q.Hostname != "" {
		add("hostname ILIKE '%' || ", q.Hostname)
		// ILIKE 需要右侧补 %，修正最后一条条件
		where[len(where)-1] += " || '%'"
	}
	args = append(args, limit)
	query := `SELECT id, COALESCE(sub_id,0), sub_name, kind, severity, event_level, title,
		COALESCE(detail->>'摘要', detail->>'消息', '') AS summary,
		COALESCE(detail->>'来源','') AS source, detail,
		COALESCE(host_id::text,''), hostname, status, created_at, acked_by, acked_at,
		COALESCE(merge_key,''), hits, COALESCE(advice,''), hit_count, first_seen, last_seen
		FROM events WHERE ` + strings.Join(where, " AND ") + ` ORDER BY created_at DESC, id DESC LIMIT $` + itoa(len(args))
	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Event{}
	for rows.Next() {
		ev := &Event{}
		var subID int64
		var hostID string
		var detail, hitsRaw []byte
		if err := rows.Scan(&ev.ID, &subID, &ev.SubName, &ev.Kind, &ev.Severity, &ev.EventLevel, &ev.Title, &ev.Summary, &ev.Source, &detail,
			&hostID, &ev.Hostname, &ev.Status, &ev.CreatedAt, &ev.AckedBy, &ev.AckedAt,
			&ev.MergeKey, &hitsRaw, &ev.Advice, &ev.HitCount, &ev.FirstSeen, &ev.LastSeen); err != nil {
			return nil, err
		}
		ev.Hits = decodeHits(hitsRaw)
		if ev.HitCount <= 0 { ev.HitCount = 1 }
		if ev.LastSeen.IsZero() { ev.LastSeen = ev.CreatedAt }
		if ev.FirstSeen.IsZero() { ev.FirstSeen = ev.CreatedAt }
		if subID > 0 {
			ev.SubID = &subID
		}
		if hostID != "" {
			ev.HostID = &hostID
		}
		ev.Detail = map[string]interface{}{}
		if len(detail) > 0 {
			_ = json.Unmarshal(detail, &ev.Detail)
		}
		ev.EventID = codeid.EventID(ev.ID, ev.CreatedAt)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func decodeHits(raw []byte) []EventHit {
	out := []EventHit{}
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

// InsertEvent 写入一条全新事件（不合并），返回事件 ID。
func (s *Store) InsertEvent(ctx context.Context, ev *Event) (int64, error) {
	detail, _ := json.Marshal(orEmpty(ev.Detail))
	var host interface{}
	if ev.HostID != nil && *ev.HostID != "" {
		host = *ev.HostID
	}
	var id int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO events(sub_id, sub_name, kind, severity, event_level, title, detail, host_id, hostname, status)
		VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8::uuid,$9,$10)
		RETURNING id`,
		ev.SubID, ev.SubName, ev.Kind, ev.Severity, ev.EventLevel, ev.Title, string(detail), host, ev.Hostname, ev.Status).
		Scan(&id)
	if err != nil {
		return 0, err
	}
	ev.ID = id
	return id, nil
}

// UpsertEvent 按 mergeKey 在 merge_window_s 窗口内归并同 IP 的相同事件：
// 命中已有记录就追加一条 hits 证据、累加 hit_count、刷新 last_seen，否则新建一条。
// 返回 (记录, 是否新建)。冷却由引擎按规则控制，不影响这里逐条留痕。
func (s *Store) UpsertEvent(ctx context.Context, ev *Event, mergeKey string, mergeWindowS int) (*Event, bool, error) {
	detail, _ := json.Marshal(orEmpty(ev.Detail))
	hit := EventHit{TS: time.Now().Format("2006-01-02 15:04:05"), Summary: ev.Summary, Detail: ev.Detail}
	if raw, ok := ev.Detail["消息"]; ok {
		hit.Raw = toStringVal(raw)
	}
	hitJSON, _ := json.Marshal([]EventHit{hit})
	var host interface{}
	if ev.HostID != nil && *ev.HostID != "" {
		host = *ev.HostID
	}
	if mergeKey != "" && mergeWindowS > 0 {
		var id int64
		err := s.Pool.QueryRow(ctx, `
			UPDATE events SET
				hits = hits || $2::jsonb, hit_count = hit_count + 1, last_seen = now(),
				detail = $3::jsonb, advice = $4, severity = $5, event_level = $6
			WHERE id = (
				SELECT id FROM events WHERE sub_id IS NOT DISTINCT FROM $7 AND merge_key = $1
				  AND status <> 'acked' AND last_seen >= now() - ($8::text || ' seconds')::interval
				ORDER BY last_seen DESC LIMIT 1
			)
			RETURNING id`, mergeKey, string(hitJSON), string(detail), ev.Advice,
			ev.Severity, ev.EventLevel, ev.SubID, strconv.Itoa(mergeWindowS)).Scan(&id)
		if err == nil {
			out, gerr := s.GetEvent(ctx, id)
			return out, false, gerr
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, false, err
		}
	}
	var id int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO events(sub_id, sub_name, kind, severity, event_level, title, detail, host_id, hostname, status,
			merge_key, hits, advice, hit_count, first_seen, last_seen)
		VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8::uuid,$9,$10,$11,$12::jsonb,$13,1,now(),now())
		RETURNING id`,
		ev.SubID, ev.SubName, ev.Kind, ev.Severity, ev.EventLevel, ev.Title, string(detail), host,
		ev.Hostname, ev.Status, mergeKey, string(hitJSON), ev.Advice).Scan(&id)
	if err != nil {
		return nil, false, err
	}
	out, err := s.GetEvent(ctx, id)
	return out, true, err
}

// GetEvent 读单条事件（详情接口、合并回查共用）。
func (s *Store) GetEvent(ctx context.Context, id int64) (*Event, error) {
	ev := &Event{}
	var subID int64
	var hostID string
	var detail, hitsRaw []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT id, COALESCE(sub_id,0), sub_name, kind, severity, event_level, title,
			COALESCE(detail->>'摘要', detail->>'消息', '') AS summary,
			COALESCE(detail->>'来源','') AS source, detail,
			COALESCE(host_id::text,''), hostname, status, created_at, acked_by, acked_at,
			COALESCE(merge_key,''), hits, COALESCE(advice,''), hit_count, first_seen, last_seen
		FROM events WHERE id=$1`, id).
		Scan(&ev.ID, &subID, &ev.SubName, &ev.Kind, &ev.Severity, &ev.EventLevel, &ev.Title,
			&ev.Summary, &ev.Source, &detail, &hostID, &ev.Hostname, &ev.Status, &ev.CreatedAt,
			&ev.AckedBy, &ev.AckedAt, &ev.MergeKey, &hitsRaw, &ev.Advice, &ev.HitCount,
			&ev.FirstSeen, &ev.LastSeen)
	if err != nil {
		return nil, err
	}
	if subID > 0 { ev.SubID = &subID }
	if hostID != "" { ev.HostID = &hostID }
	ev.Detail = decodeMap(detail)
	ev.Hits = decodeHits(hitsRaw)
	if ev.HitCount <= 0 { ev.HitCount = 1 }
	if ev.LastSeen.IsZero() { ev.LastSeen = ev.CreatedAt }
	if ev.FirstSeen.IsZero() { ev.FirstSeen = ev.CreatedAt }
	ev.EventID = codeid.EventID(ev.ID, ev.CreatedAt)
	return ev, nil
}

func (s *Store) SetEventStatus(ctx context.Context, id int64, status, username string) error {
	var at interface{}
	if status == "acked" {
		at = time.Now()
	}
	tag, err := s.Pool.Exec(ctx, `
		UPDATE events SET status=$2, acked_by=CASE WHEN $3='' THEN acked_by ELSE $3 END,
			acked_at=CASE WHEN $4::timestamptz IS NULL THEN acked_at ELSE $4 END
		WHERE id=$1`, id, status, username, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) MarkAllEventsRead(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE events SET status='read' WHERE status='new'`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) DeleteEvent(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM events WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteEvents 批量删除事件（列表勾选删除 / 清空）。
func (s *Store) DeleteEvents(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM events WHERE id = ANY($1)`, ids)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// DeleteAllEvents 清空全部事件。
func (s *Store) DeleteAllEvents(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM events`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// EventTrend 事件数量趋势（按 created_at 分桶），首页「事件数量趋势」图用。
func (s *Store) EventTrend(ctx context.Context, from, to time.Time, step time.Duration) ([]TimeBucket, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT date_bin(make_interval(secs => $3), created_at, $1::timestamptz) b, count(*)
		FROM events WHERE created_at >= $1 AND created_at <= $2 GROUP BY b ORDER BY b`,
		from, to, int(step.Seconds()))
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

func (s *Store) CountEventsByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := s.Pool.Query(ctx, `SELECT status, count(*) FROM events GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{"new": 0, "read": 0, "acked": 0}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}
