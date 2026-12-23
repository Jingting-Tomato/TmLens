package store

import (
	"context"
	"time"
)

// ForwardTarget 一个日志转发目标。
type ForwardTarget struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`     // syslog | kafka
	Protocol       string     `json:"protocol"` // syslog: udp | tcp
	Addr           string     `json:"addr"`
	Topic          string     `json:"topic"`
	Format         string     `json:"format"` // json | rfc5424 | raw
	FilterCategory string     `json:"filter_category"`
	FilterMinSev   string     `json:"filter_min_sev"`
	Enabled        bool       `json:"enabled"`
	Sent           int64      `json:"sent"`
	Failed         int64      `json:"failed"`
	LastError      string     `json:"last_error"`
	LastSent       *time.Time `json:"last_sent"`
	CreatedAt      time.Time  `json:"created_at"`
}

func scanForward(row interface{ Scan(...any) error }) (*ForwardTarget, error) {
	var t ForwardTarget
	err := row.Scan(&t.ID, &t.Name, &t.Kind, &t.Protocol, &t.Addr, &t.Topic, &t.Format,
		&t.FilterCategory, &t.FilterMinSev, &t.Enabled, &t.Sent, &t.Failed,
		&t.LastError, &t.LastSent, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

const forwardSelect = `
	SELECT id, name, kind, protocol, addr, topic, format, filter_category, filter_min_sev,
	       enabled, sent, failed, last_error, last_sent, created_at
	FROM forward_targets`

func (s *Store) ListForwardTargets(ctx context.Context) ([]*ForwardTarget, error) {
	rows, err := s.Pool.Query(ctx, forwardSelect+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ForwardTarget{}
	for rows.Next() {
		t, err := scanForward(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetForwardTarget(ctx context.Context, id int64) (*ForwardTarget, error) {
	return scanForward(s.Pool.QueryRow(ctx, forwardSelect+` WHERE id=$1`, id))
}

func (s *Store) CreateForwardTarget(ctx context.Context, t *ForwardTarget) (*ForwardTarget, error) {
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO forward_targets(name, kind, protocol, addr, topic, format, filter_category, filter_min_sev, enabled)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, name, kind, protocol, addr, topic, format, filter_category, filter_min_sev,
		          enabled, sent, failed, last_error, last_sent, created_at`,
		t.Name, t.Kind, t.Protocol, t.Addr, t.Topic, t.Format, t.FilterCategory, t.FilterMinSev, t.Enabled)
	return scanForward(row)
}

func (s *Store) UpdateForwardTarget(ctx context.Context, t *ForwardTarget) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE forward_targets SET name=$2, kind=$3, protocol=$4, addr=$5, topic=$6, format=$7,
			filter_category=$8, filter_min_sev=$9, enabled=$10 WHERE id=$1`,
		t.ID, t.Name, t.Kind, t.Protocol, t.Addr, t.Topic, t.Format,
		t.FilterCategory, t.FilterMinSev, t.Enabled)
	return err
}

func (s *Store) DeleteForwardTarget(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM forward_targets WHERE id=$1`, id)
	return err
}

// BumpForwardStats 累加发送结果，由转发器每 30 秒批量写一次。
func (s *Store) BumpForwardStats(ctx context.Context, sent, failed map[int64]int64, errs map[int64]string) error {
	b := &batchBuilder{}
	for id, n := range sent {
		b.add(`UPDATE forward_targets SET sent = sent + $2, last_sent = now() WHERE id=$1`, id, n)
	}
	for id, n := range failed {
		b.add(`UPDATE forward_targets SET failed = failed + $2 WHERE id=$1`, id, n)
	}
	for id, msg := range errs {
		b.add(`UPDATE forward_targets SET last_error = $2 WHERE id=$1`, id, truncate(msg, 500))
	}
	if b.len() == 0 {
		return nil
	}
	return s.execBatch(ctx, b)
}

// ---------- Kafka 采集源 ----------

type KafkaSource struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Brokers     string     `json:"brokers"`
	Topic       string     `json:"topic"`
	GroupID     string     `json:"group_id"`
	Format      string     `json:"format"`
	DefaultHost string     `json:"default_host"`
	Encoding    string     `json:"encoding"`
	Category    string     `json:"category"`
	Enabled     bool       `json:"enabled"`
	Consumed    int64      `json:"consumed"`
	Failed      int64      `json:"failed"`
	LastError   string     `json:"last_error"`
	LastMessage *time.Time `json:"last_message"`
	CreatedAt   time.Time  `json:"created_at"`
}

const kafkaSelect = `
	SELECT id, name, brokers, topic, group_id, format, default_host, encoding, category, enabled,
	       consumed, failed, last_error, last_message, created_at
	FROM kafka_sources`

func scanKafka(row interface{ Scan(...any) error }) (*KafkaSource, error) {
	var k KafkaSource
	err := row.Scan(&k.ID, &k.Name, &k.Brokers, &k.Topic, &k.GroupID, &k.Format,
		&k.DefaultHost, &k.Encoding, &k.Category, &k.Enabled, &k.Consumed, &k.Failed,
		&k.LastError, &k.LastMessage, &k.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *Store) ListKafkaSources(ctx context.Context) ([]*KafkaSource, error) {
	rows, err := s.Pool.Query(ctx, kafkaSelect+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*KafkaSource{}
	for rows.Next() {
		k, err := scanKafka(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) GetKafkaSource(ctx context.Context, id int64) (*KafkaSource, error) {
	return scanKafka(s.Pool.QueryRow(ctx, kafkaSelect+` WHERE id=$1`, id))
}

func (s *Store) CreateKafkaSource(ctx context.Context, k *KafkaSource) (*KafkaSource, error) {
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO kafka_sources(name, brokers, topic, group_id, format, default_host, encoding, category, enabled)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, name, brokers, topic, group_id, format, default_host, encoding, category, enabled,
		          consumed, failed, last_error, last_message, created_at`,
		k.Name, k.Brokers, k.Topic, k.GroupID, k.Format, k.DefaultHost, k.Encoding, k.Category, k.Enabled)
	return scanKafka(row)
}

func (s *Store) UpdateKafkaSource(ctx context.Context, k *KafkaSource) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE kafka_sources SET name=$2, brokers=$3, topic=$4, group_id=$5, format=$6,
			default_host=$7, encoding=$8, category=$9, enabled=$10 WHERE id=$1`,
		k.ID, k.Name, k.Brokers, k.Topic, k.GroupID, k.Format, k.DefaultHost, k.Encoding, k.Category, k.Enabled)
	return err
}

func (s *Store) DeleteKafkaSource(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM kafka_sources WHERE id=$1`, id)
	return err
}

// BumpKafkaStats 累加消费结果。
func (s *Store) BumpKafkaStats(ctx context.Context, id int64, consumed, failed int64, errMsg string) error {
	if consumed == 0 && failed == 0 && errMsg == "" {
		return nil
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE kafka_sources SET consumed = consumed + $2, failed = failed + $3,
			last_error = COALESCE(NULLIF($4,''), last_error),
			last_message = CASE WHEN $2 > 0 THEN now() ELSE last_message END
		WHERE id=$1`, id, consumed, failed, errMsg)
	return err
}
