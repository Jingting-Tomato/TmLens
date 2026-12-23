package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// CollectInterface 是日志管理 → 采集管理里的一条接收入口。
// kind=syslog 是运行时挂载的 UDP/TCP 监听；kind=api 是通过 HTTP 取日志的接口
// （api_mode=push 外部推送到平台，api_mode=pull 平台定时去目标地址拉）。
// Kafka 采集源沿用 KafkaSource，三类接口在前端合并展示。
type CollectInterface struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Protocol   string     `json:"protocol"`
	ListenHost string     `json:"listen_host"`
	Port       int        `json:"port"`
	Enabled    bool       `json:"enabled"`
	Note       string     `json:"note"`
	LastError  string     `json:"last_error"`
	CreatedAt  time.Time  `json:"created_at"`

	Token       string     `json:"token"`        // API 推送鉴权
	APIMode     string     `json:"api_mode"`     // push | pull
	URL         string     `json:"url"`          // pull 目标地址
	Headers     string     `json:"headers"`      // pull 请求头
	IntervalSec int        `json:"interval_sec"` // pull 间隔
	Format      string     `json:"format"`       // auto | json | syslog | text
	DefaultHost string     `json:"default_host"`
	Category    string     `json:"category"`
	Encoding    string     `json:"encoding"`
	Received    int64      `json:"received"`
	LastAt      *time.Time `json:"last_at"`
}

// Addr 返回可直接传给 net.Listen / net.ListenPacket 的地址。
func (c *CollectInterface) Addr() string {
	return fmt.Sprintf("%s:%d", c.ListenHost, c.Port)
}

// Endpoint 返回外部系统推送日志时使用的完整路径。
func (c *CollectInterface) Endpoint() string {
	if c.Token == "" {
		return ""
	}
	return "/api/collect/ingest/" + c.Token
}

// NewCollectToken 生成 API 采集接口的随机 token。
func NewCollectToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("token%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func normalizeCollectInterface(m *CollectInterface) string {
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return "接口名称不能为空"
	}
	m.Kind = strings.ToLower(strings.TrimSpace(m.Kind))
	if m.Kind != "api" {
		m.Kind = "syslog"
	}
	m.Note = strings.TrimSpace(m.Note)

	if m.Kind == "api" {
		m.APIMode = strings.ToLower(strings.TrimSpace(m.APIMode))
		if m.APIMode != "pull" {
			m.APIMode = "push"
		}
		if m.Token == "" {
			m.Token = NewCollectToken()
		}
		m.Protocol = "http"
		m.ListenHost = ""
		m.Port = 0
		m.URL = strings.TrimSpace(m.URL)
		m.Headers = strings.TrimSpace(m.Headers)
		if m.APIMode == "pull" && m.URL == "" {
			return "拉取地址不能为空"
		}
		if m.IntervalSec < 5 || m.IntervalSec > 86400 {
			m.IntervalSec = 60
		}
		m.Format = strings.ToLower(strings.TrimSpace(m.Format))
		switch m.Format {
		case "json", "syslog", "text":
		default:
			m.Format = "auto"
		}
		m.DefaultHost = strings.TrimSpace(m.DefaultHost)
		m.Category = strings.TrimSpace(m.Category)
		m.Encoding = strings.TrimSpace(m.Encoding)
		if m.Encoding == "" {
			m.Encoding = "utf-8"
		}
		return ""
	}

	m.Protocol = strings.ToLower(strings.TrimSpace(m.Protocol))
	if m.Protocol != "udp" && m.Protocol != "tcp" {
		m.Protocol = "udp"
	}
	if h := strings.TrimSpace(m.ListenHost); h != "" {
		m.ListenHost = h
	} else {
		m.ListenHost = "0.0.0.0"
	}
	if m.Port < 1 || m.Port > 65535 {
		return "端口必须在 1-65535 之间"
	}
	m.Token = ""
	m.APIMode = ""
	m.URL = ""
	m.Headers = ""
	m.IntervalSec = 0
	m.Format = ""
	m.DefaultHost = ""
	m.Category = ""
	m.Encoding = ""
	return ""
}

const collectColumns = `id,name,kind,protocol,listen_host,port,enabled,note,last_error,created_at,
	token,api_mode,url,headers,interval_sec,format,default_host,category,encoding,received,last_at`

func scanCollect(scanner interface{ Scan(...interface{}) error }) (*CollectInterface, error) {
	c := &CollectInterface{}
	err := scanner.Scan(&c.ID, &c.Name, &c.Kind, &c.Protocol, &c.ListenHost, &c.Port,
		&c.Enabled, &c.Note, &c.LastError, &c.CreatedAt,
		&c.Token, &c.APIMode, &c.URL, &c.Headers, &c.IntervalSec, &c.Format, &c.DefaultHost,
		&c.Category, &c.Encoding, &c.Received, &c.LastAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Store) ListCollectInterfaces(ctx context.Context) ([]*CollectInterface, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+collectColumns+` FROM collect_interfaces ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*CollectInterface, 0)
	for rows.Next() {
		c, err := scanCollect(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListAPIInterfaces 返回启用的 API 采集接口，供采集器拉起拉取任务。
func (s *Store) ListAPIInterfaces(ctx context.Context) ([]*CollectInterface, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+collectColumns+`
		FROM collect_interfaces WHERE kind='api' AND enabled AND api_mode='pull' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*CollectInterface, 0)
	for rows.Next() {
		c, err := scanCollect(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetCollectInterface(ctx context.Context, id int64) (*CollectInterface, error) {
	return scanCollect(s.Pool.QueryRow(ctx, `SELECT `+collectColumns+` FROM collect_interfaces WHERE id=$1`, id))
}

// CollectInterfaceByToken 用推送 token 反查接口；只认启用的 API 推送接口。
func (s *Store) CollectInterfaceByToken(ctx context.Context, token string) (*CollectInterface, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrNotFound
	}
	return scanCollect(s.Pool.QueryRow(ctx, `SELECT `+collectColumns+`
		FROM collect_interfaces WHERE kind='api' AND token=$1 AND enabled`, token))
}

// SaveCollectInterface 新建或更新采集接口（按 ID 是否 >0 判断）。
func (s *Store) SaveCollectInterface(ctx context.Context, m *CollectInterface) (*CollectInterface, error) {
	if msg := normalizeCollectInterface(m); msg != "" {
		return nil, fmt.Errorf("%s", msg)
	}
	var err error
	if m.ID > 0 {
		_, err = s.Pool.Exec(ctx, `UPDATE collect_interfaces SET name=$2,kind=$3,protocol=$4,listen_host=$5,
			port=$6,enabled=$7,note=$8,last_error=$9,token=$10,api_mode=$11,url=$12,headers=$13,
			interval_sec=$14,format=$15,default_host=$16,category=$17,encoding=$18 WHERE id=$1`,
			m.ID, m.Name, m.Kind, m.Protocol, m.ListenHost, m.Port, m.Enabled, m.Note, m.LastError,
			m.Token, m.APIMode, m.URL, m.Headers, m.IntervalSec, m.Format, m.DefaultHost, m.Category, m.Encoding)
	} else {
		err = s.Pool.QueryRow(ctx, `INSERT INTO collect_interfaces(name,kind,protocol,listen_host,port,
			enabled,note,last_error,token,api_mode,url,headers,interval_sec,format,default_host,category,encoding)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id`,
			m.Name, m.Kind, m.Protocol, m.ListenHost, m.Port, m.Enabled, m.Note, m.LastError,
			m.Token, m.APIMode, m.URL, m.Headers, m.IntervalSec, m.Format, m.DefaultHost, m.Category, m.Encoding).Scan(&m.ID)
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) DeleteCollectInterface(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM collect_interfaces WHERE id=$1`, id)
	return err
}

// SetCollectInterfaceEnabled 单独启停一个接口。
func (s *Store) SetCollectInterfaceEnabled(ctx context.Context, id int64, enabled bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE collect_interfaces SET enabled=$2 WHERE id=$1`, id, enabled)
	return err
}

// SetCollectInterfaceError 记录监听/拉取失败原因，页面可直接看到。
func (s *Store) SetCollectInterfaceError(ctx context.Context, id int64, msg string) {
	_, _ = s.Pool.Exec(ctx, `UPDATE collect_interfaces SET last_error=$2 WHERE id=$1`, id, msg)
}

// BumpCollectReceived 累加接收条数并刷新最近接收时间。
func (s *Store) BumpCollectReceived(ctx context.Context, id int64, n int64) {
	if n <= 0 {
		return
	}
	_, _ = s.Pool.Exec(ctx, `UPDATE collect_interfaces SET received=received+$2,last_at=now() WHERE id=$1`, id, n)
}

// RegenerateCollectToken 重置 API 推送 token。
func (s *Store) RegenerateCollectToken(ctx context.Context, id int64, token string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE collect_interfaces SET token=$2 WHERE id=$1 AND kind='api'`, id, token)
	return err
}

// DefaultCollectInterface 首次初始化时的默认 syslog 接口。
type DefaultCollectInterface struct {
	Name       string
	Protocol   string
	ListenHost string
	Port       int
	Note       string
}

// EnsureDefaultSyslogInterfaces 首次部署时补默认 syslog 接口（通常是 UDP 514 + TCP 514）。
// 用 settings 标记"初始化过"，用户删掉接口后重启不会被重新加回来。
func (s *Store) EnsureDefaultSyslogInterfaces(ctx context.Context, defs []DefaultCollectInterface) error {
	if raw, err := s.GetSetting(ctx, "collect_interfaces_initialized"); err == nil && len(raw) > 0 && string(raw) != "null" {
		return nil
	}
	items, err := s.ListCollectInterfaces(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		for _, def := range defs {
			if def.Port <= 0 {
				continue
			}
			if def.ListenHost == "" {
				def.ListenHost = "0.0.0.0"
			}
			if def.Protocol != "udp" && def.Protocol != "tcp" {
				def.Protocol = "udp"
			}
			if def.Name == "" {
				def.Name = "默认 syslog 接收（" + strings.ToUpper(def.Protocol) + "）"
			}
			_, err = s.SaveCollectInterface(ctx, &CollectInterface{
				Name: def.Name, Kind: "syslog", Protocol: def.Protocol,
				ListenHost: def.ListenHost, Port: def.Port, Enabled: true, Note: def.Note,
			})
			if err != nil {
				return err
			}
		}
	}
	return s.SetSetting(ctx, "collect_interfaces_initialized", map[string]interface{}{"v": true})
}
