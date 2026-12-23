package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

//go:embed schema.sql
var schemaSQL string

// DefaultPassword 出厂默认管理员密码。安装、seed、恢复出厂、CLI 重置都用它，
// 首次登录会强制修改（must_change_password）。改这里要同步前端提示与安装脚本。
const DefaultPassword = "Admin@123."

// EventHook 是事件中心的旁路钩子。kind 取值见 internal/event 包：
// log / host_online / host_offline / asset_found / agent_task / ops（运维指标巡检）。
// payload 按 kind 决定具体类型，钩子内部做类型断言。
type EventHook func(kind string, payload interface{})

type Store struct {
	Pool *pgxpool.Pool

	// onInsert 是入库后的旁路钩子（日志转发）。用原子值而不是普通字段，
	// 是因为它由 main 在启动时设置一次、之后只读，读侧不能被锁拖慢。
	onInsert atomic.Value
	// onEvent 是事件中心钩子，同上：启动设置一次，之后只读。
	onEvent atomic.Value
}

func (s *Store) SetEventHook(fn EventHook) { s.onEvent.Store(fn) }

// FireLogHooks 把已入库的日志投递给旁路钩子（转发 + 事件订阅）。
// 抽成公开方法是为了让 ClickHouse 等替代存储后端在写入成功后也能触发
// 同一套钩子——告警与事件中心不依赖具体存储实现。
func (s *Store) FireLogHooks(entries []*LogEntry) {
	if fn, _ := s.onInsert.Load().(func([]*LogEntry)); fn != nil {
		fn(entries)
	}
	s.fireEvent("log", entries)
}

func (s *Store) fireEvent(kind string, payload interface{}) {
	if fn, _ := s.onEvent.Load().(EventHook); fn != nil {
		fn(kind, payload)
	}
}

// Ping 供服务状态页探测管理数据库连通性。
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.Pool == nil {
		return fmt.Errorf("管理数据库未初始化")
	}
	return s.Pool.Ping(ctx)
}

func Open(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("解析数据库连接串失败: %w", err)
	}
	cfg.MaxConns = 16
	cfg.MinConns = 2
	cfg.MaxConnLifetime = time.Hour
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}
	return &Store{Pool: pool}, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.Pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("初始化表结构失败: %w", err)
	}
	// 兼容旧库：确保 host_id 可空。未匹配到登记主机的 syslog（如超出授权上限）
	// 仍必须落库用于审计，否则一条无主日志会让整批入库失败。
	if _, err := s.Pool.Exec(ctx, `ALTER TABLE logs ALTER COLUMN host_id DROP NOT NULL`); err != nil {
		log.Printf("[warn] 调整 logs.host_id 可空失败: %v", err)
	}
	// 兼容旧库：资产属性是后加的列，CREATE TABLE IF NOT EXISTS 不会补列，
	// 这里逐条 ADD COLUMN IF NOT EXISTS，重复执行无副作用。
	addCols := []string{
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS source_type TEXT NOT NULL DEFAULT 'syslog'`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS encoding TEXT NOT NULL DEFAULT 'utf-8'`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS model TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS location TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS room_location TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS rack_location TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS owner TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS collect_modes TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS collect_items TEXT NOT NULL DEFAULT ''`,
		// 每台主机当前生效的 Agent 采集配置（权威副本，见 agent_config.go）
		`CREATE TABLE IF NOT EXISTS host_agent_config (
			host_id UUID PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
			config JSONB NOT NULL DEFAULT '{}'::jsonb,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
				`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS log_enabled BOOLEAN NOT NULL DEFAULT TRUE`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS monitor_enabled BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS monitor_mode TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS monitor_config TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE kafka_sources ADD COLUMN IF NOT EXISTS encoding TEXT NOT NULL DEFAULT 'utf-8'`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS model TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS tags TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS source_ids JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS risk INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS log_level INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS sec_level INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS sec_enabled BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS field_map JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS code_driven BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS sample TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS pattern_override TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS summary_override TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS edited BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS decide_rules JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS host_ids JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS field_formats JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS field_labels JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE asset_classify_overrides ADD COLUMN IF NOT EXISTS extract_pattern TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE asset_classify_overrides ADD COLUMN IF NOT EXISTS set_fields JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE asset_classify_overrides ADD COLUMN IF NOT EXISTS set_summary TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_field_dict ADD COLUMN IF NOT EXISTS target_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE logs ADD COLUMN IF NOT EXISTS summary TEXT NOT NULL DEFAULT ''`,
		// 归档压缩比：raw_bytes 是压缩前字节数，bytes 是压缩后；旧归档记录为 0。
		`ALTER TABLE log_archives ADD COLUMN IF NOT EXISTS raw_bytes BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS token TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS api_mode TEXT NOT NULL DEFAULT 'push'`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS headers TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS interval_sec INTEGER NOT NULL DEFAULT 60`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS format TEXT NOT NULL DEFAULT 'auto'`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS default_host TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS encoding TEXT NOT NULL DEFAULT 'utf-8'`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS received BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE collect_interfaces ADD COLUMN IF NOT EXISTS last_at TIMESTAMPTZ`,
		`ALTER TABLE hosts ADD COLUMN IF NOT EXISTS asset_code TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hosts ADD COLUMN IF NOT EXISTS agent_state JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE hosts ADD COLUMN IF NOT EXISTS agent_enabled BOOLEAN NOT NULL DEFAULT TRUE`,
		// Agent 采集白名单：每台主机独立配置要采集哪些分区/网口（空数组=全部）。
		`CREATE TABLE IF NOT EXISTS agent_collect_filter (
			host_id UUID PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
			disk_mounts JSONB NOT NULL DEFAULT '[]'::jsonb,
			interfaces JSONB NOT NULL DEFAULT '[]'::jsonb,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		// 分区/网口的业务角色：系统分区、管理网口。只是平台侧标签，不下发给 Agent。
		`ALTER TABLE agent_collect_filter ADD COLUMN IF NOT EXISTS roles JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS asset_code TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS device_type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS device_node TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS os_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE syslog_sources ADD COLUMN IF NOT EXISTS db_name TEXT NOT NULL DEFAULT ''`,
		// 解析规则的设备身份补两级：系统/数据库类型 + 版本，老规则留空即可。
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS os_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE parse_rules ADD COLUMN IF NOT EXISTS os_version TEXT NOT NULL DEFAULT ''`,
		// 登录安全与 RBAC：旧库补列，全部带默认值，不影响现有账号登录。
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS email TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS phone TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS failed_attempts INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_secret TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_enabled BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS password_changed_at TIMESTAMPTZ NOT NULL DEFAULT now()`,
		// 首次登录强制改密：seed 创建的默认管理员为 true，用户改过密码后置 false。
		// 存量库补列默认 false，不影响已在用的管理员。
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS must_change_password BOOLEAN NOT NULL DEFAULT FALSE`,
		// 外发模板按协议配置：旧策略保留 template 单模板兜底，新增 templates _JSONB。
		`ALTER TABLE notify_policies ADD COLUMN IF NOT EXISTS templates JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`CREATE TABLE IF NOT EXISTS notify_templates (
			protocol TEXT PRIMARY KEY,
			template TEXT NOT NULL DEFAULT '',
			subject  TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		// 告警按安全 / 运维分类：安全中心只看 security，运维类归事件中心。
		`ALTER TABLE alerts ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT ''`,
	}
	for _, q := range addCols {
		if _, err := s.Pool.Exec(ctx, q); err != nil {
			log.Printf("[warn] 补列失败(%s): %v", q, err)
		}
	}
	// 资产标识只回填一次：老的 kind（firewall/switch…）是这台资产唯一有的身份信息，
	// 按大类折到标识库的一级类型上，现场再补子项。用 settings 记号而不是 WHERE device_type=''，
	// 否则用户手动清空设备类型后，重启又会被写回来。
	var identBackfilled bool
	if err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM settings WHERE key='asset_ident_backfill')`).Scan(&identBackfilled); err != nil {
		log.Printf("[warn] 检查资产标识回填标记失败: %v", err)
	}
	if !identBackfilled {
		if _, err := s.Pool.Exec(ctx, `
			UPDATE syslog_sources SET device_type = CASE kind
				WHEN 'firewall'     THEN '安全设备'
				WHEN 'switch'       THEN '网络设备'
				WHEN 'router'       THEN '网络设备'
				WHEN 'wireless'     THEN '网络设备'
				WHEN 'loadbalancer' THEN '网络设备'
				WHEN 'storage'      THEN '服务器'
				WHEN 'server'       THEN '服务器'
				ELSE device_type END
			WHERE device_type = '' AND kind NOT IN ('', 'other')`); err != nil {
			log.Printf("[warn] 回填资产标识失败: %v", err)
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO settings(key, value)
			VALUES('asset_ident_backfill','{"v":1}'::jsonb) ON CONFLICT (key) DO NOTHING`); err != nil {
			log.Printf("[warn] 记录资产标识回填标记失败: %v", err)
		}
	}
	// 安全日志默认参与安全判定：早期规则没有这个开关（全是 false），
	// 按约定把 category='security' 的规则一次性打开。
	// 用 settings 记号而不是每次启动都 UPDATE，否则用户手动关掉的规则会被重启改回来。
	var secDefaulted bool
	if err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM settings WHERE key='rule_sec_default_on')`).Scan(&secDefaulted); err != nil {
		log.Printf("[warn] 检查安全等级默认开关标记失败: %v", err)
	}
	if !secDefaulted {
		if _, err := s.Pool.Exec(ctx,
			`UPDATE parse_rules SET sec_enabled = TRUE WHERE category = 'security'`); err != nil {
			log.Printf("[warn] 回填安全日志默认开关失败: %v", err)
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO settings(key, value)
			VALUES('rule_sec_default_on','{"v":1}'::jsonb) ON CONFLICT (key) DO NOTHING`); err != nil {
			log.Printf("[warn] 记录安全等级默认开关标记失败: %v", err)
		}
	}
	// 告警分类回填：安全中心只看 security，运维类归事件中心。
	// 按告警所关联规则的 kind / target.category 判定，一次性写历史数据的 category。
	var alertCatBackfilled bool
	if err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM settings WHERE key='alert_category_backfill')`).Scan(&alertCatBackfilled); err != nil {
		log.Printf("[warn] 检查告警分类回填标记失败: %v", err)
	}
	if !alertCatBackfilled {
		// security：log 类规则且 target.category 是 security（含数组形式）；
		// 其余（offline/metric/new_port/系统级错误日志）一律 ops。
		if _, err := s.Pool.Exec(ctx, `
			UPDATE alerts a SET category = CASE
				WHEN r.kind = 'log' AND (
					lower(COALESCE(r.target->>'category','')) = 'security'
					OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(
						CASE WHEN jsonb_typeof(r.target->'category')='array' THEN r.target->'category' ELSE '[]'::jsonb END) c
						WHERE lower(c.value) = 'security')
				) THEN 'security' ELSE 'ops' END
			FROM alert_rules r WHERE a.rule_id = r.id AND COALESCE(a.category,'') = ''`); err != nil {
			log.Printf("[warn] 回填告警分类失败: %v", err)
		}
		// 规则已被删除的历史告警无关联规则，统一归运维类。
		if _, err := s.Pool.Exec(ctx,
			`UPDATE alerts SET category='ops' WHERE COALESCE(category,'')='' AND rule_id IS NULL`); err != nil {
			log.Printf("[warn] 回填无规则告警分类失败: %v", err)
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO settings(key, value)
			VALUES('alert_category_backfill','{"v":1}'::jsonb) ON CONFLICT (key) DO NOTHING`); err != nil {
			log.Printf("[warn] 记录告警分类回填标记失败: %v", err)
		}
	}
	// 业务风险等级 risk（0-7）是后加的一列，先按可空补上，再一次性回填历史日志，
	// 最后收紧成 NOT NULL。这样做而不是直接 DEFAULT 2：否则全表都成了 2，
	// 事后无法区分「真的是审计级」和「还没算过」。
	// 回填用的是 SQL 版近似规则，和 logparse.DecideRisk 的事件表保持一致；
	// 历史日志保留这个近似值即可（新日志走 Go 侧精确推导）。
	if _, err := s.Pool.Exec(ctx, `ALTER TABLE logs ADD COLUMN IF NOT EXISTS risk SMALLINT`); err != nil {
		log.Printf("[warn] 补列 logs.risk 失败: %v", err)
	}
	if _, err := s.Pool.Exec(ctx, `
		UPDATE logs SET risk = CASE
			WHEN event IN ('http.access','fw.session','dns.query','dhcp.lease','lb.event','mq.event',
			               'container.event','k8s.event','virt.event','storage.event','mail.event',
			               'wifi.event','db.log','app.es','service.scope_consumed',
			               'net.cisco','net.mikrotik','net.ruijie','net.module') THEN 0
			WHEN category = 'network' THEN 0
			WHEN event IN ('ssh.login_failed','ssh.invalid_user','auth.failure','selinux.denied',
			               'fw.policy','ids.alert','win.login_failed','win.account_locked') THEN 4
			WHEN event = 'ssh.auth_exceeded' THEN 5
			WHEN event = 'win.audit_log_cleared' THEN 6
			WHEN severity = 'emergency' THEN 7
			WHEN severity = 'alert' THEN 6
			WHEN severity = 'critical' THEN 4
			WHEN severity IN ('error','warning') THEN 3
			WHEN severity = 'debug' THEN 1
			ELSE 2 END
		WHERE risk IS NULL`); err != nil {
		log.Printf("[warn] 回填 logs.risk 失败: %v", err)
	}
	for _, q := range []string{
		`ALTER TABLE logs ALTER COLUMN risk SET DEFAULT 2`,
		`ALTER TABLE logs ALTER COLUMN risk SET NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_logs_risk_ts ON logs (risk, ts DESC)`,
	} {
		if _, err := s.Pool.Exec(ctx, q); err != nil {
			log.Printf("[warn] 收紧 logs.risk 失败(%s): %v", q, err)
		}
	}
	// 旧 log_type 迁到 tags：只有 audit / alert 两个值带了 category 之外的语义，
	// 其余（traffic/access/system/app）本来就是分类的粗粒度重复，丢掉。
	// 只迁自定义规则——内置规则的标签由 seed 按当前版本重写，用户手改的也以 seed 为准，
	// 免得回填的粗略值和内置定义打架。
	if _, err := s.Pool.Exec(ctx, `
		UPDATE parse_rules
		SET tags = CASE log_type WHEN 'alert' THEN 'security' WHEN 'audit' THEN 'audit' ELSE '' END
		WHERE tags = '' AND NOT builtin AND log_type <> ''`); err != nil {
		log.Printf("[warn] 迁移规则标签失败: %v", err)
	}
	// 历史主机补齐统一识别码：按入库时间先后发号，保证老数据也有编号可引用。
	// nextval 在 UPDATE 中逐行求值，每行拿到不同序号；已有序号的行不受影响。
	if _, err := s.Pool.Exec(ctx, `
		UPDATE hosts
		SET asset_code = 'TML-' || to_char(COALESCE(created_at, now()), 'YYYY') || '-' ||
		                 lpad(nextval('asset_code_seq')::text, 6, '0')
		WHERE asset_code = '' OR asset_code IS NULL`); err != nil {
		log.Printf("[warn] 回填资产编号失败: %v", err)
	}
	// 回填之后再建唯一索引：历史行此时已全部拿到编号，不会因空串冲突。
	if _, err := s.Pool.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_hosts_asset_code ON hosts(asset_code) WHERE asset_code <> ''`); err != nil {
		log.Printf("[warn] 创建资产编号唯一索引失败: %v", err)
	}
	// 资产台账补齐编号：先向已注册主机借号（同一台机器在两个页面必须是同一个编号），
	// 借不到再按入库时间发新号。已占用其他行编号的主机不能被借用。
	if _, err := s.Pool.Exec(ctx, `
		UPDATE syslog_sources s SET asset_code = h.asset_code
		FROM hosts h
		WHERE s.asset_code = '' AND h.asset_code <> ''
		  AND (lower(h.hostname) = lower(s.name)
		       OR (h.ip <> '' AND s.match_ip LIKE '%' || h.ip || '%'))
		  AND NOT EXISTS (SELECT 1 FROM syslog_sources x WHERE x.asset_code = h.asset_code)`); err != nil {
		log.Printf("[warn] 资产编号继承主机编号失败: %v", err)
	}
	if _, err := s.Pool.Exec(ctx, `
		UPDATE syslog_sources
		SET asset_code = 'TML-' || to_char(COALESCE(created_at, now()), 'YYYY') || '-' ||
		                 lpad(nextval('asset_code_seq')::text, 6, '0')
		WHERE asset_code = '' OR asset_code IS NULL`); err != nil {
		log.Printf("[warn] 回填资产编号失败: %v", err)
	}
	if _, err := s.Pool.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_syslog_sources_asset_code ON syslog_sources(asset_code) WHERE asset_code <> ''`); err != nil {
		log.Printf("[warn] 创建资产编号唯一索引失败: %v", err)
	}
	return s.seed(ctx)
}

// seed 只在首次启动时写入默认数据。
func (s *Store) seed(ctx context.Context) error {
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		hash, err := bcrypt.GenerateFromPassword([]byte(DefaultPassword), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		// must_change_password=true：首次登录强制改密，改完才放行进平台。
		_, err = s.Pool.Exec(ctx,
			`INSERT INTO users(username, password_hash, display_name, role, must_change_password) VALUES($1,$2,$3,$4,TRUE)`,
			"admin", string(hash), "超级管理员", "admin")
		if err != nil {
			return err
		}
		log.Printf("[init] 已创建默认管理员 admin / %s（首次登录强制修改密码）", DefaultPassword)
	}
	// 兼容旧库：内置 admin 之前默认显示为「平台管理员」，统一改为「超级管理员」。
	if _, err := s.Pool.Exec(ctx, `UPDATE users SET display_name = '超级管理员' WHERE username = 'admin' AND display_name = '平台管理员'`); err != nil {
		log.Printf("[warn] 修正内置管理员显示名失败: %v", err)
	}

	token, err := randomToken(24)
	if err != nil {
		return err
	}
	defaults := map[string]string{
		"enroll_token":        fmt.Sprintf(`{"v":%q}`, token),
		"retention_days":      `{"v":30}`,
		"webhook_url":         `{"v":""}`,
		"alert_offline_after": `{"v":120}`,
		"archive_enabled":     `{"v":false}`,
		"archive_after_days":  `{"v":60}`,
	}
	for k, v := range defaults {
		if _, err := s.Pool.Exec(ctx,
			`INSERT INTO settings(key, value) VALUES($1,$2::jsonb) ON CONFLICT (key) DO NOTHING`, k, v); err != nil {
			return err
		}
	}

	if err := s.seedRules(ctx); err != nil {
		return err
	}
	if err := s.seedCatalog(ctx); err != nil {
		return err
	}
	if err := s.seedDeviceTypes(ctx); err != nil {
		return err
	}
	return s.seedEventSubs(ctx)
}

// seedEventSubs 写入内置事件订阅：社区版只允许「自定义」这些内置项，
// 新增订阅属于商业版能力，所以默认订阅必须随程序提供，否则事件中心是空页。
//
// 内置项已从「日志关键词类」（SSH 登录失败 / sudo 提权 / 新资产发现）改为
// 运维类（CPU / 内存 / 磁盘分区、监控失效、网卡异常关闭、主机状态异常）——
// 安全类日志订阅归安全中心，事件中心留给「机器还活着吗、资源够不够」。
//
// 用 event_subs_seed 记录已播种的版本，只做一次：内置项允许用户删除，
// 每次启动都补一遍会把删掉的订阅又塞回来。
func (s *Store) seedEventSubs(ctx context.Context) error {
	const seedVer = 2
	cur := 0
	if raw, err := s.GetSetting(ctx, "event_subs_seed"); err == nil {
		var v struct {
			V int `json:"v"`
		}
		if json.Unmarshal(raw, &v) == nil {
			cur = v.V
		}
	}
	if cur >= seedVer {
		return nil
	}

	// 旧版内置订阅：运维类上线后不再需要，升级时清掉（只删内置的同名项，
	// 用户自建的订阅一律不动）。
	legacy := []string{"SSH 登录失败", "sudo 提权操作", "主机离线", "新资产发现"}
	if _, err := s.Pool.Exec(ctx,
		`DELETE FROM event_subscriptions WHERE builtin = TRUE AND kind <> 'ops' AND name = ANY($1)`,
		legacy); err != nil {
		return err
	}

	subs := []struct {
		name, severity, conditions string
		cooldown                   int
	}{
		{"CPU 使用率高", "warning", `{"signal":"cpu","threshold":90}`, 1800},
		{"内存使用率高", "warning", `{"signal":"mem","threshold":90}`, 1800},
		{"磁盘分区使用率高", "warning", `{"signal":"disk","threshold":85}`, 1800},
		{"监控失效", "error", `{"signal":"monitor"}`, 1800},
		{"网卡异常关闭", "error", `{"signal":"iface_down"}`, 900},
		{"主机状态异常", "warning", `{"signal":"host_status"}`, 1800},
	}
	for _, e := range subs {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO event_subscriptions
			(name, kind, severity, conditions, cooldown_s, notify, builtin)
			SELECT $1,'ops',$2,$3::jsonb,$4,FALSE,TRUE
			WHERE NOT EXISTS (SELECT 1 FROM event_subscriptions WHERE name = $1)`,
			e.name, e.severity, e.conditions, e.cooldown); err != nil {
			return err
		}
	}
	return s.SetSetting(ctx, "event_subs_seed", map[string]interface{}{"v": seedVer})
}

func (s *Store) seedRules(ctx context.Context) error {
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_rules`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	rules := []struct {
		name, kind, severity, target string
		window, threshold, cooldown  int
	}{
		{"SSH 暴力破解", "log", "critical",
			`{"category":"security","event":"ssh.login_failed","group_by":"src_ip"}`, 300, 5, 600},
		{"SSH 登录成功（重点关注）", "log", "notice",
			`{"category":"security","event":"ssh.login_success"}`, 60, 1, 300},
		{"sudo 提权操作", "log", "warning",
			`{"category":"security","event":"sudo.command"}`, 60, 1, 300},
		{"系统级错误日志", "log", "error",
			`{"severity":["error","critical","emergency","alert"]}`, 300, 3, 900},
		{"CPU 使用率过高", "metric", "warning",
			`{"metric":"cpu_pct","op":">","value":90}`, 300, 300, 900},
		{"内存使用率过高", "metric", "warning",
			`{"metric":"mem_pct","op":">","value":90}`, 300, 300, 900},
		{"磁盘使用率过高", "metric", "warning",
			`{"metric":"disk_pct","op":">","value":90}`, 300, 300, 1800},
		{"主机离线", "offline", "critical", `{}`, 120, 120, 600},
		{"资产新增开放端口", "new_port", "warning", `{}`, 60, 1, 600},
	}
	for _, r := range rules {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO alert_rules
			(name, kind, severity, window_s, threshold, cooldown_s, target, builtin)
			VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,TRUE)`,
			r.name, r.kind, r.severity, r.window, r.threshold, r.cooldown, r.target); err != nil {
			return err
		}
	}
	return nil
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// NewToken 生成对外使用的随机串（Agent token / 注册 token）。
func NewToken(n int) string {
	t, _ := randomToken(n)
	return t
}
