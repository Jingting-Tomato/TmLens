package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// 通知渠道：邮件 / 短信 / 企业微信机器人 / 钉钉机器人 / 通用 Webhook。
// Config 里的敏感字段（SMTP 密码、短信密钥、机器人签名密钥）在 API 层掩码，
// 编辑时收到掩码值要保留原值，避免「改个名字把密码洗掉」。
type NotifyChannel struct {
	ID        int64                  `json:"id"`
	Name      string                 `json:"name"`
	Type      string                 `json:"type"`
	Config    map[string]interface{} `json:"config"`
	Enabled   bool                   `json:"enabled"`
	CreatedAt string                 `json:"created_at,omitempty"`
	UpdatedAt string                 `json:"updated_at,omitempty"`
}

// 按协议维护的默认外发模板（平台管理 → 外发配置里编辑）。
type NotifyTemplate struct {
	Protocol  string `json:"protocol"`
	Template  string `json:"template"`
	Subject   string `json:"subject"` // 仅邮件使用，支持同一套占位符
	UpdatedAt string `json:"updated_at,omitempty"`
}

// 外送策略：从事件 / 告警里按级别与字段条件挑一批，送到指定渠道。
type NotifyPolicy struct {
	ID         int64                  `json:"id"`
	Name       string                 `json:"name"`
	Source     string                 `json:"source"`
	Enabled    bool                   `json:"enabled"`
	MinLevel   int                    `json:"min_level"`
	Conditions map[string]interface{} `json:"conditions"`
	ChannelIDs []int64                `json:"channel_ids"`
	Template   string                 `json:"template"`   // 旧版单模板，兼容保留
	Templates  map[string]string      `json:"templates"`  // 按协议覆盖的模板
	CooldownS  int                    `json:"cooldown_s"`
	CreatedAt  string                 `json:"created_at,omitempty"`
	UpdatedAt  string                 `json:"updated_at,omitempty"`
}

// 一次外送的结果；详细报告页按 source + source_id 查。
type NotifyDelivery struct {
	ID        int64  `json:"id"`
	PolicyID  int64  `json:"policy_id"`
	ChannelID int64  `json:"channel_id"`
	Source    string `json:"source"`
	SourceID  int64  `json:"source_id"`
	Title     string `json:"title"`
	Level     int    `json:"level"`
	Hostname  string `json:"hostname"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	Payload   string `json:"payload"`
	CreatedAt string `json:"created_at"`
}

func decodeJSONMap(b []byte) map[string]interface{} {
	m := map[string]interface{}{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func decodeIDList(b []byte) []int64 {
	out := []int64{}
	if len(b) == 0 {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

func decodeStringMap(b []byte) map[string]string {
	out := map[string]string{}
	if len(b) == 0 {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *Store) ListNotifyChannels(ctx context.Context) ([]*NotifyChannel, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, name, type, config, enabled,
		to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')
		FROM notify_channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotifyChannel{}
	for rows.Next() {
		c := &NotifyChannel{}
		var cfg []byte
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &cfg, &c.Enabled, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Config = decodeJSONMap(cfg)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateNotifyChannel(ctx context.Context, c *NotifyChannel) (*NotifyChannel, error) {
	cfg, _ := json.Marshal(orEmpty(c.Config))
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO notify_channels(name, type, config, enabled)
		VALUES($1,$2,$3::jsonb,$4)
		RETURNING id, name, type, config, enabled,
			to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')`,
		c.Name, c.Type, string(cfg), c.Enabled)
	return scanNotifyChannel(row)
}

func (s *Store) UpdateNotifyChannel(ctx context.Context, c *NotifyChannel) (*NotifyChannel, error) {
	cfg, _ := json.Marshal(orEmpty(c.Config))
	row := s.Pool.QueryRow(ctx, `
		UPDATE notify_channels SET name=$2, type=$3, config=$4::jsonb, enabled=$5, updated_at=now()
		WHERE id=$1
		RETURNING id, name, type, config, enabled,
			to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')`,
		c.ID, c.Name, c.Type, string(cfg), c.Enabled)
	return scanNotifyChannel(row)
}

func (s *Store) DeleteNotifyChannel(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM notify_channels WHERE id=$1`, id)
	return err
}

func scanNotifyChannel(row rowScanner) (*NotifyChannel, error) {
	c := &NotifyChannel{}
	var cfg []byte
	if err := row.Scan(&c.ID, &c.Name, &c.Type, &cfg, &c.Enabled, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.Config = decodeJSONMap(cfg)
	return c, nil
}

func (s *Store) ListNotifyPolicies(ctx context.Context) ([]*NotifyPolicy, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, name, source, enabled, min_level, conditions, channel_ids, template, templates, cooldown_s,
		to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')
		FROM notify_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotifyPolicy{}
	for rows.Next() {
		p := &NotifyPolicy{}
		var cond, ids, tpls []byte
		if err := rows.Scan(&p.ID, &p.Name, &p.Source, &p.Enabled, &p.MinLevel, &cond, &ids,
			&p.Template, &tpls, &p.CooldownS, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Conditions = decodeJSONMap(cond)
		p.ChannelIDs = decodeIDList(ids)
		p.Templates = decodeStringMap(tpls)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreateNotifyPolicy(ctx context.Context, p *NotifyPolicy) (*NotifyPolicy, error) {
	cond, _ := json.Marshal(orEmpty(p.Conditions))
	ids, _ := json.Marshal(p.ChannelIDs)
	tpls, _ := json.Marshal(orEmptyStr(p.Templates))
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO notify_policies(name, source, enabled, min_level, conditions, channel_ids, template, templates, cooldown_s)
		VALUES($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,$8::jsonb,$9)
		RETURNING id, name, source, enabled, min_level, conditions, channel_ids, template, templates, cooldown_s,
			to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')`,
		p.Name, p.Source, p.Enabled, p.MinLevel, string(cond), string(ids), p.Template, string(tpls), p.CooldownS)
	return scanNotifyPolicy(row)
}

func (s *Store) UpdateNotifyPolicy(ctx context.Context, p *NotifyPolicy) (*NotifyPolicy, error) {
	cond, _ := json.Marshal(orEmpty(p.Conditions))
	ids, _ := json.Marshal(p.ChannelIDs)
	tpls, _ := json.Marshal(orEmptyStr(p.Templates))
	row := s.Pool.QueryRow(ctx, `
		UPDATE notify_policies SET name=$2, source=$3, enabled=$4, min_level=$5, conditions=$6::jsonb,
			channel_ids=$7::jsonb, template=$8, templates=$9::jsonb, cooldown_s=$10, updated_at=now()
		WHERE id=$1
		RETURNING id, name, source, enabled, min_level, conditions, channel_ids, template, templates, cooldown_s,
			to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')`,
		p.ID, p.Name, p.Source, p.Enabled, p.MinLevel, string(cond), string(ids), p.Template, string(tpls), p.CooldownS)
	return scanNotifyPolicy(row)
}

func (s *Store) DeleteNotifyPolicy(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM notify_policies WHERE id=$1`, id)
	return err
}

func scanNotifyPolicy(row rowScanner) (*NotifyPolicy, error) {
	p := &NotifyPolicy{}
	var cond, ids, tpls []byte
	if err := row.Scan(&p.ID, &p.Name, &p.Source, &p.Enabled, &p.MinLevel, &cond, &ids,
		&p.Template, &tpls, &p.CooldownS, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Conditions = decodeJSONMap(cond)
	p.ChannelIDs = decodeIDList(ids)
	p.Templates = decodeStringMap(tpls)
	return p, nil
}

// 协议默认模板：只存用户改过的协议；没存过的由外送引擎给内置默认文案。
func (s *Store) ListNotifyTemplates(ctx context.Context) ([]*NotifyTemplate, error) {
	rows, err := s.Pool.Query(ctx, `SELECT protocol, template, subject,
		to_char(updated_at,'YYYY-MM-DD HH24:MI:SS') FROM notify_templates ORDER BY protocol`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotifyTemplate{}
	for rows.Next() {
		t := &NotifyTemplate{}
		if err := rows.Scan(&t.Protocol, &t.Template, &t.Subject, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SaveNotifyTemplate(ctx context.Context, t *NotifyTemplate) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO notify_templates(protocol, template, subject, updated_at)
		VALUES($1,$2,$3,now())
		ON CONFLICT (protocol) DO UPDATE SET template=EXCLUDED.template,
			subject=EXCLUDED.subject, updated_at=now()`, t.Protocol, t.Template, t.Subject)
	return err
}

func (s *Store) AddNotifyDelivery(ctx context.Context, d *NotifyDelivery) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO notify_deliveries(policy_id, channel_id, source, source_id, title, level, hostname, status, error, payload)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		d.PolicyID, d.ChannelID, d.Source, d.SourceID, d.Title, d.Level, d.Hostname, d.Status, d.Error, d.Payload)
	return err
}

func (s *Store) ListNotifyDeliveries(ctx context.Context, source string, sourceID int64) ([]*NotifyDelivery, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, policy_id, channel_id, source, source_id, title, level, hostname, status, error, payload,
			to_char(created_at,'YYYY-MM-DD HH24:MI:SS')
		FROM notify_deliveries WHERE source=$1 AND source_id=$2 ORDER BY id DESC LIMIT 200`, source, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotifyDelivery{}
	for rows.Next() {
		d := &NotifyDelivery{}
		if err := rows.Scan(&d.ID, &d.PolicyID, &d.ChannelID, &d.Source, &d.SourceID, &d.Title,
			&d.Level, &d.Hostname, &d.Status, &d.Error, &d.Payload, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetNotifyChannel 供外送引擎按 ID 取渠道配置。
func (s *Store) GetNotifyChannel(ctx context.Context, id int64) (*NotifyChannel, error) {
	row := s.Pool.QueryRow(ctx, `SELECT id, name, type, config, enabled,
		to_char(created_at,'YYYY-MM-DD HH24:MI:SS'), to_char(updated_at,'YYYY-MM-DD HH24:MI:SS')
		FROM notify_channels WHERE id=$1`, id)
	c, err := scanNotifyChannel(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return c, err
}
