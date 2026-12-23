-- TmLens 数据库结构（PostgreSQL 14+）
-- 设计要点：
--   1. 主机 ID 用 uuid，查询时统一 ::text 输出；
--   2. logs 表按月分区，避免单表膨胀（默认分区兜底，历史分区由维护任务创建）；
--   3. 日志全文检索用 pg_trgm（对中文/英文 ILIKE 都友好，无需分词插件）。

CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- IP 排序辅助：非 IP 文本排到最后
CREATE OR REPLACE FUNCTION inet_or_zero(t TEXT) RETURNS inet AS $$
BEGIN
    RETURN t::inet;
EXCEPTION WHEN others THEN
    RETURN '255.255.255.255'::inet;
END $$ LANGUAGE plpgsql IMMUTABLE;

-- ---------- 用户与权限 ----------
CREATE TABLE IF NOT EXISTS users (
    id            BIGSERIAL PRIMARY KEY,
    username      TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    display_name  TEXT NOT NULL DEFAULT '',         -- 姓名：顶栏默认显示它，空则回退账号
    role          TEXT NOT NULL DEFAULT 'viewer',   -- 关联 roles.code；admin 为内置超级管理员
    email         TEXT NOT NULL DEFAULT '',         -- 邮箱：找回密码用
    phone         TEXT NOT NULL DEFAULT '',         -- 手机号：个人资料
    avatar        TEXT NOT NULL DEFAULT '',         -- 头像：data URL（base64 图片），空则显示姓名首字
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    -- 登录安全：连续失败锁定 + TOTP 双因子（默认关闭）
    failed_attempts     INTEGER NOT NULL DEFAULT 0,
    locked_until        TIMESTAMPTZ,
    totp_secret         TEXT NOT NULL DEFAULT '',
    totp_enabled        BOOLEAN NOT NULL DEFAULT FALSE,
    password_changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_login_at TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- 角色与权限（RBAC） ----------
-- 权限点按页面模块划分，每模块 view / operate 两档；admin 用 '*' 表示全权限。
CREATE TABLE IF NOT EXISTS roles (
    id          BIGSERIAL PRIMARY KEY,
    code        TEXT UNIQUE NOT NULL,
    name        TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    permissions JSONB NOT NULL DEFAULT '[]'::jsonb,
    builtin     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- 密码重置令牌 ----------
CREATE TABLE IF NOT EXISTS password_resets (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT NOT NULL,
    token      TEXT UNIQUE NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_password_resets_token ON password_resets(token);

-- ---------- 主机 ----------
CREATE TABLE IF NOT EXISTS hosts (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    hostname      TEXT NOT NULL,
    asset_code    TEXT NOT NULL DEFAULT '',   -- 统一识别码：TML-YYYY-NNNNNN，入库自动分配、不可改名
    ip            TEXT NOT NULL DEFAULT '',
    os            TEXT NOT NULL DEFAULT '',        -- linux | windows | darwin
    os_name       TEXT NOT NULL DEFAULT '',        -- Ubuntu 24.04 / Windows Server 2019
    arch          TEXT NOT NULL DEFAULT '',
    kernel        TEXT NOT NULL DEFAULT '',
    agent_version TEXT NOT NULL DEFAULT '',
    agent_token   TEXT UNIQUE NOT NULL,
    mode          TEXT NOT NULL DEFAULT 'agent',   -- agent | snmp | syslog | agentless(nmap)；仅 agent/snmp 做主机监控
    labels        JSONB NOT NULL DEFAULT '{}'::jsonb,
    agent_state   JSONB NOT NULL DEFAULT '{}'::jsonb, -- Agent 最近一次心跳的运行状态（熔断等）
    agent_enabled BOOLEAN NOT NULL DEFAULT TRUE,   -- Agent 采集开关：关闭后服务端不再接收该主机的日志与指标
    status        TEXT NOT NULL DEFAULT 'offline', -- online | offline
    first_seen    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen     TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_hosts_status ON hosts(status);
CREATE UNIQUE INDEX IF NOT EXISTS idx_hosts_hostname ON hosts(hostname);
-- 资产编号发号器：跨年份不复位，保证全平台唯一。
-- 唯一索引不放在这里：老库的 hosts 还没有 asset_code 列，先建索引会导致整个建表脚本失败，
-- 统一由 Store.Migrate 在补列、回填之后再创建。
CREATE SEQUENCE IF NOT EXISTS asset_code_seq START 1;

-- 主机监控默认项：先自识别，用户可分别指定默认磁盘分区与默认网口。
-- 空值表示恢复自识别；manual 标记用于前端区分「自识别」和「手动设置」。
CREATE TABLE IF NOT EXISTS host_monitor_defaults (
    host_id      UUID PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    disk_mount   TEXT NOT NULL DEFAULT '',
    iface_name   TEXT NOT NULL DEFAULT '',
    disk_manual  BOOLEAN NOT NULL DEFAULT FALSE,
    iface_manual BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- 主机指标（10s 一条） ----------
CREATE TABLE IF NOT EXISTS host_metrics (
    host_id     UUID NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    ts          TIMESTAMPTZ NOT NULL,
    cpu_pct     DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_pct     DOUBLE PRECISION NOT NULL DEFAULT 0,
    swap_pct    DOUBLE PRECISION NOT NULL DEFAULT 0,
    load1       DOUBLE PRECISION NOT NULL DEFAULT 0,
    load5       DOUBLE PRECISION NOT NULL DEFAULT 0,
    load15      DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_pct    DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx_bps  DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_tx_bps  DOUBLE PRECISION NOT NULL DEFAULT 0,
    proc_count  INTEGER NOT NULL DEFAULT 0,
    details     JSONB,
    PRIMARY KEY (host_id, ts)
);
CREATE INDEX IF NOT EXISTS idx_metrics_ts ON host_metrics(ts DESC);

-- ---------- 标准日志 ----------
CREATE TABLE IF NOT EXISTS logs (
    id          BIGSERIAL,
    ts          TIMESTAMPTZ NOT NULL,
    host_id     UUID,
    hostname    TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL DEFAULT '',   -- /var/log/auth.log | winevent:Security | journald:ssh
    category    TEXT NOT NULL DEFAULT 'unknown', -- system|security|audit|app|network|unknown
    severity    TEXT NOT NULL DEFAULT 'info',    -- emergency|alert|critical|error|warning|notice|info|debug
    level       INTEGER NOT NULL DEFAULT 6,      -- syslog level 0..7
    risk        SMALLINT NOT NULL DEFAULT 2,     -- 业务风险 0..7：0流水 1调试 2审计 3异常 4低危 5中危 6高危 7灾难
    facility    TEXT NOT NULL DEFAULT '',
    app         TEXT NOT NULL DEFAULT '',
    event       TEXT NOT NULL DEFAULT '',        -- 归一化事件名，如 ssh.login_failed
    message     TEXT NOT NULL DEFAULT '',
    summary     TEXT NOT NULL DEFAULT '',        -- 解析后生成的中文摘要
    fields      JSONB NOT NULL DEFAULT '{}'::jsonb,
    raw         TEXT NOT NULL DEFAULT '',
    ingested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (id, ts)
) PARTITION BY RANGE (ts);

CREATE TABLE IF NOT EXISTS logs_default PARTITION OF logs DEFAULT;
CREATE INDEX IF NOT EXISTS idx_logs_ts ON logs (ts DESC);
CREATE INDEX IF NOT EXISTS idx_logs_host_ts ON logs (host_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_logs_cat_ts ON logs (category, ts DESC);
CREATE INDEX IF NOT EXISTS idx_logs_sev_ts ON logs (severity, ts DESC);
CREATE INDEX IF NOT EXISTS idx_logs_event ON logs (event);
CREATE INDEX IF NOT EXISTS idx_logs_msg_trgm ON logs USING gin (message gin_trgm_ops);

-- 字段修正覆盖表：ClickHouse 后端下日志明细是不可变的，人工纠错不写在
-- 明细行上，而是记在这里，检索时按 log_id 合并。PostgreSQL 后端也用这张表
-- 记录，保持两套后端行为一致（PG 直接 UPDATE logs.fields，同时写此表留痕）。
CREATE TABLE IF NOT EXISTS log_field_overrides (
    log_id      BIGINT PRIMARY KEY,
    fields      JSONB NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_field_overrides_time ON log_field_overrides(updated_at DESC);

-- ---------- 事件等级覆盖（按资产 IP + 事件/规则自定义日志等级） ----------
-- 不回填 logs 表：查询时按这里的规则覆盖 risk，历史日志和后续日志同时跟着变，
-- 也避免 ClickHouse / PostgreSQL 两套后端各写一遍回填。
-- scope 三档优先级：parser（规则 key）> event（事件名）> host（该 IP 全部日志）。
CREATE TABLE IF NOT EXISTS event_level_overrides (
    id          BIGSERIAL PRIMARY KEY,
    host_ip     TEXT NOT NULL,               -- 资产 IP（精确匹配）；空表示所有资产
    scope       TEXT NOT NULL DEFAULT 'event', -- host | event | parser
    match_key   TEXT NOT NULL DEFAULT '',    -- scope=event 时事件名；scope=parser 时规则 key
    risk        INTEGER NOT NULL,            -- 0-7
    note        TEXT NOT NULL DEFAULT '',
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_level_override_ip ON event_level_overrides(host_ip, enabled);

-- 资产规则库调整：针对某资产/某类日志的「解析字段映射」调整（等级调整在 event_level_overrides）。
-- 与等级覆盖一样在查询时生效：改一次，该资产这类日志的历史与后续记录一起变，无需回填。
CREATE TABLE IF NOT EXISTS asset_field_map_overrides (
    id          BIGSERIAL PRIMARY KEY,
    host_ip     TEXT NOT NULL DEFAULT '',        -- 资产 IP，空表示所有资产
    scope       TEXT NOT NULL DEFAULT 'event',   -- host | event | parser
    match_key   TEXT NOT NULL DEFAULT '',        -- scope=event 事件名；scope=parser 规则 key
    field_map   JSONB NOT NULL DEFAULT '{}'::jsonb, -- 原始字段名 → 标准字段名
    note        TEXT NOT NULL DEFAULT '',
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_asset_fm_override_ip ON asset_field_map_overrides(host_ip, enabled);

-- 资产规则库调整：按原始日志字段的取值判定日志类型/归类/等级（字段值优先于规则库兜底）。
-- 同样在查询时生效：改一次，该资产这类日志的历史与后续记录一起变。
CREATE TABLE IF NOT EXISTS asset_classify_overrides (
    id           BIGSERIAL PRIMARY KEY,
    host_ip      TEXT NOT NULL DEFAULT '',      -- 资产 IP，空表示所有资产
    scope        TEXT NOT NULL DEFAULT 'host',  -- 可选收窄：host | event | parser
    match_key    TEXT NOT NULL DEFAULT '',      -- scope=event/parser 时的匹配键
    match_field  TEXT NOT NULL,                 -- 原始字段名，如 log_type / event_type / level
    match_op     TEXT NOT NULL DEFAULT 'eq',    -- eq | contains | prefix | regex
    match_value  TEXT NOT NULL,                 -- 匹配值
    set_category TEXT NOT NULL DEFAULT '',      -- 命中后改日志类型
    set_event    TEXT NOT NULL DEFAULT '',      -- 命中后改日志分析
    set_risk     INTEGER NOT NULL DEFAULT -1,   -- 命中后改日志等级(0-7)，-1 表示不改
    -- 命中后从原始日志提字段：命名捕获组即字段名（(?<src_ip>...)），只在字段为空时补
    extract_pattern TEXT NOT NULL DEFAULT '',
    -- 命中后强制写入/覆盖的字段，{"字段名":"值"}；值为空字符串表示删掉该字段
    set_fields   JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 命中后重写摘要，支持 {字段名} 占位；空表示不改
    set_summary  TEXT NOT NULL DEFAULT '',
    note         TEXT NOT NULL DEFAULT '',
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_asset_classify_override_ip ON asset_classify_overrides(host_ip, enabled);

-- ---------- 告警规则 ----------
CREATE TABLE IF NOT EXISTS alert_rules (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    kind        TEXT NOT NULL,          -- log | metric | offline | new_port
    severity    TEXT NOT NULL DEFAULT 'warning',
    window_s    INTEGER NOT NULL DEFAULT 300,
    threshold   INTEGER NOT NULL DEFAULT 1,
    cooldown_s  INTEGER NOT NULL DEFAULT 600,
    target      JSONB NOT NULL DEFAULT '{}'::jsonb,
    notify      JSONB NOT NULL DEFAULT '{}'::jsonb,
    builtin     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS alerts (
    id          BIGSERIAL PRIMARY KEY,
    rule_id     BIGINT,
    rule_name   TEXT NOT NULL DEFAULT '',
    kind        TEXT NOT NULL DEFAULT '',
    host_id     UUID,
    hostname    TEXT NOT NULL DEFAULT '',
    severity    TEXT NOT NULL DEFAULT 'warning',
    title       TEXT NOT NULL DEFAULT '',
    detail      JSONB NOT NULL DEFAULT '{}'::jsonb,
    status      TEXT NOT NULL DEFAULT 'open',  -- open | acked | resolved
    hit_count   INTEGER NOT NULL DEFAULT 1,
    first_seen  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen   TIMESTAMPTZ NOT NULL DEFAULT now(),
    acked_by    TEXT NOT NULL DEFAULT '',
    acked_at    TIMESTAMPTZ,
    resolved_at TIMESTAMPTZ,
    category    TEXT NOT NULL DEFAULT ''  -- security=安全事件；ops=主机/系统/指标/端口等运维事件
);
CREATE INDEX IF NOT EXISTS idx_alerts_status ON alerts(status, last_seen DESC);
CREATE INDEX IF NOT EXISTS idx_alerts_host ON alerts(host_id, last_seen DESC);
-- 同 IP 同事件在合并窗口内归并到一条；hits 保存每条命中明细，advice 是规则里补充的处置建议。
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS merge_key TEXT NOT NULL DEFAULT '';
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS hits JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS advice TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_alerts_merge ON alerts(rule_id, merge_key, last_seen DESC);

-- ---------- nmap 资产发现 ----------
CREATE TABLE IF NOT EXISTS scan_jobs (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    target       TEXT NOT NULL,
    ports        TEXT NOT NULL DEFAULT '',
    args         TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'running',  -- running | done | failed
    hosts_found  INTEGER NOT NULL DEFAULT 0,
    ports_found  INTEGER NOT NULL DEFAULT 0,
    error        TEXT NOT NULL DEFAULT '',
    created_by   TEXT NOT NULL DEFAULT '',
    started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS assets (
    ip          TEXT PRIMARY KEY,
    hostname    TEXT NOT NULL DEFAULT '',
    mac         TEXT NOT NULL DEFAULT '',
    vendor      TEXT NOT NULL DEFAULT '',
    os_guess    TEXT NOT NULL DEFAULT '',
    ports       JSONB NOT NULL DEFAULT '[]'::jsonb,
    open_count  INTEGER NOT NULL DEFAULT 0,
    first_seen  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_scan   UUID
);

-- 资产确认：探测结果里明确忽略的主机。与「确认后写入 syslog_sources」相对，
-- 这里只留一个名单，扫描再次发现时前端直接过滤掉，不会被当成待确认。
CREATE TABLE IF NOT EXISTS ignored_assets (
    ip          TEXT PRIMARY KEY,
    note        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 自动确认规则：与 syslog_rules 完全独立，避免影响日志接收链路。
-- 按 seq 升序首条命中生效：confirm=自动登记为资产，ignore=自动忽略。
CREATE TABLE IF NOT EXISTS asset_confirm_rules (
    id           BIGSERIAL PRIMARY KEY,
    seq          INTEGER NOT NULL DEFAULT 100,
    match_type   TEXT NOT NULL DEFAULT 'ip',     -- ip | hostname
    pattern      TEXT NOT NULL DEFAULT '',
    action       TEXT NOT NULL DEFAULT 'confirm', -- confirm | ignore
    set_name     TEXT NOT NULL DEFAULT '',
    set_kind     TEXT NOT NULL DEFAULT '',
    set_vendor   TEXT NOT NULL DEFAULT '',
    set_category TEXT NOT NULL DEFAULT '',
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    note         TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_asset_confirm_rules_seq ON asset_confirm_rules(seq, id);

-- 资产历史日志暂存：从设备侧拉回来的日志先解析成条目存在这里，**不入日志库**，
-- 所以「日志分析」里看不到；用户确认后点「入库」才写进日志明细，之后和正常采集
-- 的日志一样参与检索、事件、告警。每台资产/每个 IP 只有一行，重新拉取整行覆盖。
CREATE TABLE IF NOT EXISTS asset_history_logs (
    host_key     TEXT PRIMARY KEY,                -- 资产标识：台账 s<id> 或 IP
    hostname     TEXT NOT NULL DEFAULT '',
    ip           TEXT NOT NULL DEFAULT '',
    source_kind  TEXT NOT NULL DEFAULT '',        -- remotefile | api | paste
    source_desc  TEXT NOT NULL DEFAULT '',
    fetched_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    total        INTEGER NOT NULL DEFAULT 0,      -- 拉到的原始行数（可能大于保留条数）
    parsed       INTEGER NOT NULL DEFAULT 0,      -- 解析成功并保留的条数（≤1000）
    imported     INTEGER NOT NULL DEFAULT 0,      -- 已入库条数
    lines        JSONB NOT NULL DEFAULT '[]'::jsonb,
    error        TEXT NOT NULL DEFAULT '',
    committed_at TIMESTAMPTZ,
    committed_by TEXT NOT NULL DEFAULT ''
);

-- ---------- 日志归档 ----------
-- 一天一条：把过期日志导出为 zstd CSV 后从库里删除，元数据留在这里供下载/恢复/审计。
CREATE TABLE IF NOT EXISTS log_archives (
    id          BIGSERIAL PRIMARY KEY,
    day         DATE NOT NULL,
    rows        BIGINT NOT NULL DEFAULT 0,
    bytes       BIGINT NOT NULL DEFAULT 0,       -- 压缩后文件大小
    raw_bytes   BIGINT NOT NULL DEFAULT 0,       -- 压缩前 CSV 字节数（算压缩比）
    path        TEXT NOT NULL DEFAULT '',        -- 相对归档根目录的路径
    status      TEXT NOT NULL DEFAULT 'exporting', -- exporting | done | failed
    error       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_archives_day ON log_archives(day);
CREATE INDEX IF NOT EXISTS idx_archives_status ON log_archives(status, day DESC);

-- ---------- 键值设置 ----------
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- Agent 远程指令 ----------
-- 服务端往主机下发指令，Agent 心跳时拉取并执行、回报结果。
-- type: config(更新采集配置，含自定义 log 路径) | restart | upgrade | uninstall
CREATE TABLE IF NOT EXISTS agent_tasks (
    id          BIGSERIAL PRIMARY KEY,
    host_id     UUID NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    type        TEXT NOT NULL,
    payload     JSONB NOT NULL DEFAULT '{}'::jsonb,
    status      TEXT NOT NULL DEFAULT 'pending',   -- pending | done | failed
    result      TEXT NOT NULL DEFAULT '',
    created_by  TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    done_at     TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_agent_tasks_host ON agent_tasks(host_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_agent_tasks_status ON agent_tasks(status);

-- ---------- 操作审计 ----------
CREATE TABLE IF NOT EXISTS audit_logs (
    id         BIGSERIAL PRIMARY KEY,
    ts         TIMESTAMPTZ NOT NULL DEFAULT now(),
    username   TEXT NOT NULL DEFAULT '',
    action     TEXT NOT NULL DEFAULT '',
    detail     JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_logs(ts DESC);

-- ---------- syslog 接入设备台账 ----------
-- 为什么单独一张表：交换机/防火墙往往同 IP 多实例、同型号多台，
-- 靠报文自带的 hostname 归并会把 fw-01/fw-02 记成一台。
-- 这里按「源地址 / 报文主机名」显式登记，命中后统一用登记名入库。
CREATE TABLE IF NOT EXISTS syslog_sources (
    id          BIGSERIAL PRIMARY KEY,
    -- 资产编号：与 hosts.asset_code 共用一套发号器，全局唯一、入库自动分配、不可修改
    asset_code  TEXT NOT NULL DEFAULT '',
    name        TEXT NOT NULL DEFAULT '',           -- 登记名，入库时作为 hostname
    match_ip    TEXT NOT NULL DEFAULT '',           -- IP / CIDR，多个用逗号或换行分隔
    match_host  TEXT NOT NULL DEFAULT '',           -- 报文 hostname，支持 * 通配，多个逗号分隔
    kind        TEXT NOT NULL DEFAULT 'other',      -- firewall|switch|router|server|storage|other（历史分类，界面已由 device_type 取代）
    vendor      TEXT NOT NULL DEFAULT '',
    -- 资产标识：候选项来自 asset_catalog，存名称而不是 id，标识库改名/删条目不影响已有资产
    device_type TEXT NOT NULL DEFAULT '',           -- 一级设备类型：安全设备 / 网络设备 / 服务器 …
    device_node TEXT NOT NULL DEFAULT '',           -- 类型下的子项：Web应用防火墙 / 交换机 …
    os_name     TEXT NOT NULL DEFAULT '',           -- 系统：Ubuntu 24.04 LTS / 统信 UOS …
    db_name     TEXT NOT NULL DEFAULT '',           -- 数据库：MySQL 8.0 / 达梦 DM8 …
    category    TEXT NOT NULL DEFAULT '',           -- 空表示沿用解析结果
    note        TEXT NOT NULL DEFAULT '',
    -- 资产属性（资产管理页维护）
    source_type TEXT NOT NULL DEFAULT 'syslog',     -- syslog|kafka|agent|snmp|network|app|other；仅 agent/snmp 具备主机监控能力
    encoding    TEXT NOT NULL DEFAULT 'utf-8',      -- 上报报文编码，入库前按此解码
    model       TEXT NOT NULL DEFAULT '',           -- 型号，如 USG6320
    location    TEXT NOT NULL DEFAULT '',           -- 机房 / 机柜 / 位置
    owner       TEXT NOT NULL DEFAULT '',           -- 负责人
    -- 一台资产可同时有多条日志采集通道；日志审计与主机监控是两个独立的开关
    log_enabled     BOOLEAN NOT NULL DEFAULT TRUE,  -- 关掉后这台资产的日志一律不接收（syslog / Agent 都丢弃）
    collect_modes   TEXT NOT NULL DEFAULT '',       -- 逗号分隔：syslog,api,kafka,agent,file（兼容旧查询）
    collect_items   TEXT NOT NULL DEFAULT '',       -- JSON 数组：[{mode,encoding,config}] 每条采集独立配置
    monitor_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    monitor_mode    TEXT NOT NULL DEFAULT '',       -- agent|snmp|api
    monitor_config  TEXT NOT NULL DEFAULT '',       -- JSON 字符串，按方式存地址/凭据/间隔
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_syslog_sources_name ON syslog_sources(name);
-- 唯一索引在补列/回填之后由 store.go 创建（老库此时可能还没有 asset_code 列）

-- ---------- syslog 匹配规则 ----------
-- 按 seq 升序求值，首条命中生效；drop 用于压掉会话建立/拆除这类噪音。
CREATE TABLE IF NOT EXISTS syslog_rules (
    id           BIGSERIAL PRIMARY KEY,
    seq          INTEGER NOT NULL DEFAULT 100,
    match_type   TEXT NOT NULL DEFAULT 'ip',        -- ip | hostname | regex
    pattern      TEXT NOT NULL DEFAULT '',
    action       TEXT NOT NULL DEFAULT 'accept',    -- accept | drop
    set_name     TEXT NOT NULL DEFAULT '',
    set_kind     TEXT NOT NULL DEFAULT '',
    set_vendor   TEXT NOT NULL DEFAULT '',
    set_category TEXT NOT NULL DEFAULT '',
    set_severity TEXT NOT NULL DEFAULT '',
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    note         TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_syslog_rules_seq ON syslog_rules(seq, id);

-- ---------- 日志规则库 ----------
-- 内置规则以 builtin=true 随程序分发，启动时按 key upsert（只更新内容，不动 enabled），
-- 用户可在页面上禁用或克隆成自定义规则，不会被升级覆盖。
CREATE TABLE IF NOT EXISTS parse_rules (
    id          BIGSERIAL PRIMARY KEY,
    key         TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL DEFAULT '',
    vendor      TEXT NOT NULL DEFAULT '',
    device      TEXT NOT NULL DEFAULT '',
    model       TEXT NOT NULL DEFAULT '',          -- 具体型号（USG6600 / FGT-100F / ASA-5515 等），同厂商不同型号规则可不同
    -- 设备身份第三级：服务器/终端填系统类型与系统版本（Ubuntu / 22.04），
    -- 数据库填数据库类型与版本（KingbaseES / V8R6）。厂商+型号那一路留空。
    os_name     TEXT NOT NULL DEFAULT '',
    os_version  TEXT NOT NULL DEFAULT '',
    -- 用途标签，逗号分隔，可叠加：audit 留痕 / security 安全关注。
    -- 与 category 正交：category 说「属于哪个技术域」，tags 说「要不要留痕、要不要当安全事件看」。
    -- 旧版的 log_type 是排他型「日志类型」，把「告警」这种判定结果也当成了日志种类，
    -- 已废弃（列保留仅供回滚，代码不再读写）。告警由 alert_rules 运行时判定，不看这里。
    tags        TEXT NOT NULL DEFAULT '',
    category    TEXT NOT NULL DEFAULT 'app',       -- 内容域：system / security / network / app（不含 audit）
    severity    TEXT NOT NULL DEFAULT 'info',
    -- 业务日志等级（0-7，-1 表示按事件/级别自动推导）。同一种 syslog 里审计与告警并存时，
    -- 可以用两条不同优先级的规则分别给出审计级(2)与告警级(5)，用途标签也可叠加。
    risk        INTEGER NOT NULL DEFAULT -1,
    -- 等级口径（只用于规则库展示与日志详情，内部筛选/告警仍走 risk）：
    -- log_level 0-7 日志等级；sec_enabled 安全等级开关。
    -- sec_level 已废弃：安全等级按日志等级推导，保留列只为兼容历史数据，恒为 -1。
    log_level   INTEGER NOT NULL DEFAULT -1,
    sec_level   INTEGER NOT NULL DEFAULT -1,
    sec_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    event       TEXT NOT NULL DEFAULT '',
    pattern     TEXT NOT NULL,
    -- 用户改写过的正则：非空时解析期优先用它（见 logparse.applyOverrides），
    -- 空表示仍用 pattern（内置条目的 pattern 随版本更新，是「默认口径」）。
    pattern_override TEXT NOT NULL DEFAULT '',
    -- 用户改写过的摘要模板：{字段} 占位，取不到值的段整段丢弃；空表示用代码默认摘要。
    summary_override TEXT NOT NULL DEFAULT '',
    -- 用户在页面上动过这条规则（改过名/正则/摘要/等级…）。内置种子只在 FALSE 时
    -- 刷新 identity 字段，改过的规则升级后不会被模板覆盖回去。
    edited      BOOLEAN NOT NULL DEFAULT FALSE,
    note        TEXT NOT NULL DEFAULT '',
    builtin     BOOLEAN NOT NULL DEFAULT FALSE,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    priority    INTEGER NOT NULL DEFAULT 100,
    -- 生效日志源：syslog_sources.id 列表，空数组表示对所有日志源生效
    source_ids  JSONB NOT NULL DEFAULT '[]'::jsonb,
    -- 生效资产：hosts.id 列表，空数组表示对所有资产生效
    host_ids    JSONB NOT NULL DEFAULT '[]'::jsonb,
    -- 规则级字段映射：正则捕获组名 → 标准字段名。例如 {"srcip":"src_ip"}。
    -- 优先级高于全局字段别名字典；未列出的组名走全局别名，再走原名。
    field_map   JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 判定条件：命中正则后，按这些字段条件决定事件归类/日志类型/日志等级。
    -- 每条 {field,op,value,set_event,set_category,set_log_level,sec_enabled}；
    -- op: has/eq/ne/contains/prefix/re。空数组表示不做条件判定，沿用规则固定结论。
    decide_rules JSONB NOT NULL DEFAULT '[]'::jsonb,
    -- 字段输出格式：字段名 → 显示样式。时间字段用 strftime 风格占位，
    -- 如 ts → "2006-01-02 15:04:05"；解析时据此把该字段规范化后再写。
    field_formats JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 字段中文名：捕获组名 → 中文含义。工作台前置标签优先取这里，其次内置字段字典。
    field_labels JSONB NOT NULL DEFAULT '{}'::jsonb,
    hits        BIGINT NOT NULL DEFAULT 0,
    last_hit    TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_parse_rules_priority ON parse_rules(enabled, priority, id);

-- 自定义字段字典：把 fields 里的英文 key 映射成现场自己的中文显示名。
-- 前端有内置默认字典，这里的记录覆盖同名 key，也可以新增全新字段。
CREATE TABLE IF NOT EXISTS parse_field_dict (
    key         TEXT PRIMARY KEY,
    label       TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    -- 全局字段别名：把任意原始字段名（捕获组 / JSON key）归一到标准字段名。
    -- 空表示只改显示名，不改字段名；填写后对所有规则和 JSON 解析生效。
    target_key  TEXT NOT NULL DEFAULT '',
    builtin     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- 资产标识库：系统类型 / 厂商与型号 / 系统 / 数据库 ----------
-- 规则库和资产页共用的「这是什么」字典：厂商可以挂型号，系统按系统类型分组
-- （Linux / Windows / Unix / 其他，类型固定不可增删），数据库单独一类。
-- logo 只存文件名（<数据目录>/catalog/ 下落盘），空表示前端用字母色块兜底。
CREATE TABLE IF NOT EXISTS asset_catalog (
    id          BIGSERIAL PRIMARY KEY,
    kind        TEXT NOT NULL,                    -- device_type | device_node | vendor | model | os | database
    os_type     TEXT NOT NULL DEFAULT '',         -- 仅 os：linux | windows | unix | other
    parent_id   BIGINT REFERENCES asset_catalog(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    alias       TEXT NOT NULL DEFAULT '',         -- 英文名 / 常见叫法
    vendor      TEXT NOT NULL DEFAULT '',         -- 归属厂商（系统、数据库、型号）
    version     TEXT NOT NULL DEFAULT '',         -- 版本 / 型号后缀
    note        TEXT NOT NULL DEFAULT '',
    logo        TEXT NOT NULL DEFAULT '',
    logo_ver    BIGINT NOT NULL DEFAULT 0,
    builtin     BOOLEAN NOT NULL DEFAULT FALSE,
    sort        INTEGER NOT NULL DEFAULT 100,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_asset_catalog_uniq
    ON asset_catalog(kind, lower(name), COALESCE(parent_id, 0));
CREATE INDEX IF NOT EXISTS idx_asset_catalog_kind ON asset_catalog(kind, os_type, sort);

-- ---------- 日志转发目标 ----------
-- kind: syslog（UDP/TCP 转发给第三方 SIEM）| kafka（写业务 topic）
CREATE TABLE IF NOT EXISTS forward_targets (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    kind        TEXT NOT NULL DEFAULT 'syslog',    -- syslog | kafka
    protocol    TEXT NOT NULL DEFAULT 'udp',       -- syslog: udp | tcp
    addr        TEXT NOT NULL DEFAULT '',          -- syslog: host:port；kafka: broker 列表
    topic       TEXT NOT NULL DEFAULT '',          -- kafka topic
    format      TEXT NOT NULL DEFAULT 'json',      -- json | rfc5424 | raw
    filter_category TEXT NOT NULL DEFAULT '',      -- 逗号分隔，空=全部
    filter_min_sev  TEXT NOT NULL DEFAULT '',      -- info 及以上
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    sent        BIGINT NOT NULL DEFAULT 0,
    failed      BIGINT NOT NULL DEFAULT 0,
    last_error  TEXT NOT NULL DEFAULT '',
    last_sent   TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- 事件中心：订阅规则与事件记录 ----------
-- 与告警中心分开：告警强调"异常需处置"，事件强调"订阅感兴趣的事并留痕"。
-- conditions 按 kind 解释：
--   log          -> keyword / severity[] / category[] / event[] / hostname / source / field{key,value}
--   host_online  -> hostname（可选，精确）；host_offline 同
--   asset_found  -> ip_prefix / hostname（可选）
--   agent_task   -> task_type（可选：config|restart|upgrade|uninstall）
CREATE TABLE IF NOT EXISTS event_subscriptions (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL DEFAULT 'log',   -- log | host_online | host_offline | asset_found | agent_task
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    severity    TEXT NOT NULL DEFAULT 'info',
    conditions  JSONB NOT NULL DEFAULT '{}'::jsonb,
    cooldown_s  INTEGER NOT NULL DEFAULT 300,
    notify      BOOLEAN NOT NULL DEFAULT FALSE,
    builtin     BOOLEAN NOT NULL DEFAULT FALSE,  -- 内置订阅随程序分发，可改条件、不可删除
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 老库补列：内置订阅与告警规则同一套策略（内置只可自定义，不可新增/删除）
ALTER TABLE event_subscriptions ADD COLUMN IF NOT EXISTS builtin BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX IF NOT EXISTS idx_event_subs_kind ON event_subscriptions(kind, enabled);

CREATE TABLE IF NOT EXISTS events (
    id          BIGSERIAL PRIMARY KEY,
    sub_id      BIGINT,
    sub_name    TEXT NOT NULL DEFAULT '',
    kind        TEXT NOT NULL DEFAULT 'log',
    severity    TEXT NOT NULL DEFAULT 'info',
    title       TEXT NOT NULL DEFAULT '',
    detail      JSONB NOT NULL DEFAULT '{}'::jsonb,
    host_id     UUID,
    hostname    TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'new',   -- new | read | acked
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    acked_by    TEXT NOT NULL DEFAULT '',
    acked_at    TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_events_status ON events(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_events_kind ON events(kind, created_at DESC);
-- 同一 IP 的相同事件在合并窗口内只留一条：merge_key 是分组键，hits 存每次命中的证据。
ALTER TABLE events ADD COLUMN IF NOT EXISTS merge_key TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN IF NOT EXISTS hits JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE events ADD COLUMN IF NOT EXISTS hit_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE events ADD COLUMN IF NOT EXISTS first_seen TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE events ADD COLUMN IF NOT EXISTS last_seen TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE events ADD COLUMN IF NOT EXISTS advice TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_events_merge ON events(sub_id, merge_key, last_seen DESC);

-- ---------- Kafka 采集源 ----------
-- 平台作为 consumer 直接消费业务 topic，按行解析后入库，source 记为 kafka/<topic>。
CREATE TABLE IF NOT EXISTS kafka_sources (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    brokers     TEXT NOT NULL DEFAULT '',          -- host:9092,host2:9092
    topic       TEXT NOT NULL DEFAULT '',
    group_id    TEXT NOT NULL DEFAULT 'tmlens',
    format      TEXT NOT NULL DEFAULT 'auto',      -- auto | json | text | syslog
    default_host TEXT NOT NULL DEFAULT '',         -- 消息里取不到主机名时用它
    encoding    TEXT NOT NULL DEFAULT 'utf-8',     -- 消息体编码，入库前按此解码
    category    TEXT NOT NULL DEFAULT '',          -- 强制分类，空=按解析结果
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    consumed    BIGINT NOT NULL DEFAULT 0,
    failed      BIGINT NOT NULL DEFAULT 0,
    last_error  TEXT NOT NULL DEFAULT '',
    last_message TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- 采集接口（syslog 监听 / API 采集） ----------
-- 日志管理 → 采集管理里可动态增删的接收入口；Kafka 采集源仍在 kafka_sources，
-- 前端把三类合并成一张「采集接口」清单展示。
CREATE TABLE IF NOT EXISTS collect_interfaces (
    id           BIGSERIAL PRIMARY KEY,
    name         TEXT NOT NULL DEFAULT '',
    kind         TEXT NOT NULL DEFAULT 'syslog',   -- syslog | api
    protocol     TEXT NOT NULL DEFAULT 'udp',      -- udp | tcp | http（api 固定 http）
    listen_host  TEXT NOT NULL DEFAULT '0.0.0.0',
    port         INTEGER NOT NULL DEFAULT 514,
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    note         TEXT NOT NULL DEFAULT '',
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    token        TEXT NOT NULL DEFAULT '',          -- API 推送鉴权 token
    api_mode     TEXT NOT NULL DEFAULT 'push',      -- push（外部推送）| pull（平台拉取）
    url          TEXT NOT NULL DEFAULT '',          -- pull 模式的目标地址，支持 {token} 占位
    headers      TEXT NOT NULL DEFAULT '',          -- pull 请求头，JSON 对象或 "Key: value" 行
    interval_sec INTEGER NOT NULL DEFAULT 60,       -- pull 轮询间隔
    format       TEXT NOT NULL DEFAULT 'auto',      -- auto | json | syslog | text
    default_host TEXT NOT NULL DEFAULT '',          -- 报文中取不到主机名时的兜底
    category     TEXT NOT NULL DEFAULT '',          -- 强制分类
    encoding     TEXT NOT NULL DEFAULT 'utf-8',
    received     BIGINT NOT NULL DEFAULT 0,
    last_at      TIMESTAMPTZ
);
-- API 接口可以有多条（端口字段都为 0），唯一约束只限制 syslog 监听地址。
DROP INDEX IF EXISTS idx_collect_iface_addr;
CREATE UNIQUE INDEX IF NOT EXISTS idx_collect_iface_syslog_addr
    ON collect_interfaces(kind, protocol, listen_host, port) WHERE kind = 'syslog';

-- ---------- 版本更新：上传的安装包与升级记录 ----------
CREATE TABLE IF NOT EXISTS upgrade_packages (
    id           BIGSERIAL PRIMARY KEY,
    version      TEXT NOT NULL DEFAULT '',
    filename     TEXT NOT NULL DEFAULT '',
    size_bytes   BIGINT NOT NULL DEFAULT 0,
    sha256       TEXT NOT NULL DEFAULT '',
    changelog    TEXT NOT NULL DEFAULT '',
    file_path    TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'uploaded',   -- uploaded | applied | rolled_back
    backup_path  TEXT NOT NULL DEFAULT '',
    uploaded_by  TEXT NOT NULL DEFAULT '',
    uploaded_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    applied_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_upgrade_packages_status ON upgrade_packages(status, uploaded_at DESC);

-- ---------- 通知外送 ----------
-- 渠道：邮件 / 短信 / 企业微信机器人 / 钉钉机器人 / 通用 Webhook。
-- config 里放各自需要的连接参数（SMTP 主机账号、短信网关地址、机器人 webhook 与签名密钥…），
-- 密码类字段不回显给前端（见 api 层掩码）。
CREATE TABLE IF NOT EXISTS notify_channels (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL,
    type        TEXT NOT NULL,          -- email | sms | wecom | dingtalk | webhook
    config      JSONB NOT NULL DEFAULT '{}'::jsonb,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 按外发协议维护的默认消息模板。策略没给该协议单独写模板时用这里的；
-- 两处都空则由外送引擎用内置默认文案。subject 只用于邮件主题，同样支持占位符。
CREATE TABLE IF NOT EXISTS notify_templates (
    protocol    TEXT PRIMARY KEY,       -- email | sms | wecom | dingtalk | webhook
    template    TEXT NOT NULL DEFAULT '',
    subject     TEXT NOT NULL DEFAULT '',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 外送策略：从事件中心 / 告警中心的命中结果里按「级别 + 日志 JSON 字段条件」筛一批，
-- 送到指定渠道。conditions 与 alert_rules.target / event_subscriptions.conditions 同口径，
-- 复用 store.MatchLogConditions（detail 里的字段就是解析后的日志字段）。
CREATE TABLE IF NOT EXISTS notify_policies (
    id           BIGSERIAL PRIMARY KEY,
    name         TEXT NOT NULL,
    source       TEXT NOT NULL DEFAULT 'both',   -- event | alert | both
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    min_level    INTEGER NOT NULL DEFAULT 0,     -- 0-7，低于此级别不外送；-1 表示不限
    conditions   JSONB NOT NULL DEFAULT '{}'::jsonb,
    channel_ids  JSONB NOT NULL DEFAULT '[]'::jsonb,
    template     TEXT NOT NULL DEFAULT '',          -- 旧版单模板，兼容保留
    templates    JSONB NOT NULL DEFAULT '{}'::jsonb,-- 按协议覆盖：{"email":"...","sms":"..."}
    cooldown_s   INTEGER NOT NULL DEFAULT 300,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 每次外送一条记录：成功失败、用了哪个渠道、当时送了什么。详细报告页直接读它。
CREATE TABLE IF NOT EXISTS notify_deliveries (
    id           BIGSERIAL PRIMARY KEY,
    policy_id    BIGINT,
    channel_id   BIGINT,
    source       TEXT NOT NULL,        -- event | alert
    source_id    BIGINT NOT NULL,
    title        TEXT NOT NULL DEFAULT '',
    level        INTEGER NOT NULL DEFAULT 0,
    hostname     TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'pending',  -- sent | failed | skipped
    error        TEXT NOT NULL DEFAULT '',
    payload      TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_notify_deliveries_src ON notify_deliveries(source, source_id, created_at DESC);

-- 事件 / 告警级别：和日志等级同一套 0-7 口径，字段命名为 Event-Level / Alert-level。
-- -1 表示沿用创建时的 severity 文本（老数据）。
ALTER TABLE events ADD COLUMN IF NOT EXISTS event_level INTEGER NOT NULL DEFAULT -1;
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS alert_level INTEGER NOT NULL DEFAULT -1;
ALTER TABLE event_subscriptions ADD COLUMN IF NOT EXISTS event_level INTEGER NOT NULL DEFAULT -1;
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS alert_level INTEGER NOT NULL DEFAULT -1;
