package store

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/loglens/loglens/internal/codeid"
)

// InsertLogs 批量写入标准日志，返回写入条数。
func (s *Store) InsertLogs(ctx context.Context, entries []*LogEntry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	// 入库前按 host_id 补资产 IP：事件/告警引擎在后置钩子里做条件匹配时要用到
	// host_ip（订阅「按资产 IP」），而日志行本身只固化 hostname。这里补一次，
	// 让订阅条件对真实 syslog/Agent 日志也能命中；查询侧 handleLogs 仍会补一次，
	// 保证资产换 IP 后历史日志跟着台账走。
	if ips, e := s.AssetIPs(ctx); e == nil && len(ips) > 0 {
		for _, en := range entries {
			if en != nil && en.HostIP == "" && en.HostID != "" {
				en.HostIP = ips[en.HostID]
			}
		}
	}
	const chunk = 200
	total := 0
	for start := 0; start < len(entries); start += chunk {
		end := start + chunk
		if end > len(entries) {
			end = len(entries)
		}
		part := entries[start:end]
		n, err := s.insertChunk(ctx, part)
		if err != nil {
			// 一条坏数据不该拖垮整批：降级为逐条写入，把能收的都收下，
			// 只把真正写不进去的那几条丢掉并计数。审计场景下，
			// 「丢了 1 条」和「丢了 200 条」是完全不同性质的事故。
			if len(part) == 1 {
				log.Printf("[store] 日志写入失败（已跳过 1 条）: %v", err)
				continue
			}
			log.Printf("[store] 批量写入失败，降级为逐条重试（%d 条）: %v", len(part), err)
			for _, e := range part {
				if _, e2 := s.insertChunk(ctx, []*LogEntry{e}); e2 != nil {
					log.Printf("[store] 跳过 1 条无法写入的日志: %v", e2)
					continue
				}
				total++
			}
			continue
		}
		total += n
	}
	// 入库成功后通知旁路钩子（转发 + 事件订阅）。钩子内部只做非阻塞投递，
	// 因此这里不会成为入库的瓶颈；转发失败也不会影响本次写入结果。
	s.FireLogHooks(entries)
	return total, nil
}

// insertChunk 写一批日志（单条语句、单事务）。
func (s *Store) insertChunk(ctx context.Context, entries []*LogEntry) (int, error) {
	b := &batchBuilder{}
	for _, e := range entries {
		sanitizeLogEntry(e)
		fields, _ := json.Marshal(orEmpty(e.Fields))
		var host any
		if e.HostID != "" {
			host = e.HostID
		}
		b.add(`INSERT INTO logs(ts, host_id, hostname, source, category, severity, level, risk,
				facility, app, event, message, summary, fields, raw)
			VALUES($1,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::jsonb,$15)`,
			e.TS, host, e.Hostname, e.Source, e.Category, e.Severity, e.Level, e.Risk,
			e.Facility, e.App, e.Event, e.Message, truncate(e.Summary, 800), string(fields), truncate(e.Raw, 8000))
	}
	if err := s.execBatch(ctx, b); err != nil {
		return 0, err
	}
	return b.len(), nil
}

// sanitizeLogEntry 把非法 UTF-8 换掉。
//
// 为什么必须有这一步：PostgreSQL 的 text 列只接受合法 UTF-8，
// 一条 GBK 乱码、被截断的多字节字符、或携带二进制残留的日志，
// 会让整批 INSERT 报 "invalid byte sequence for encoding UTF8" 而全部丢弃。
// 设备编码配错是常态（改了固件、换了网管平台），审计平台宁可把乱码
// 存下来让人看见，也不能让它在入库环节整批消失。
func sanitizeLogEntry(e *LogEntry) {
	if e == nil {
		return
	}
	e.Hostname = validUTF8(e.Hostname)
	e.Source = validUTF8(e.Source)
	e.Category = validUTF8(e.Category)
	e.Severity = validUTF8(e.Severity)
	e.Facility = validUTF8(e.Facility)
	e.App = validUTF8(e.App)
	e.Event = validUTF8(e.Event)
	e.Message = validUTF8(e.Message)
	e.Raw = validUTF8(e.Raw)
}

// validUTF8 用 U+FFFD 替换非法字节，保留可读部分。
func validUTF8(s string) string {
	if s == "" || utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

// SetInsertHook 注册入库旁路钩子（日志转发器在启动时挂上）。
func (s *Store) SetInsertHook(fn func([]*LogEntry)) {
	if fn == nil {
		return
	}
	s.onInsert.Store(fn)
}

func orEmpty(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return map[string]interface{}{}
	}
	return m
}

func orEmptyStr(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// truncate 按字节上限截断，但保证不把一个多字节字符劈成两半——
// 劈开的结果是非法 UTF-8，PG 会拒绝整批写入（以前就栽在这里）。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	// 回退到 UTF-8 字符起始字节（最高两位不是 10 的那个字节之后）
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut]
}

type LogQuery struct {
	From     time.Time
	To       time.Time
	HostID   string
	Hostname string // 精确主机名（忽略大小写），与 HostID 同时给出时按 OR 合并
	Category string
	Severity string
	Event    string
	Keyword  string
	// KeywordExpr / ContentExpr 由 API 层解析好，后端只负责翻译成 SQL。
	// 直接构造 LogQuery（测试/内部调用）时留空，下面会退回老的 Keyword 包含匹配。
	KeywordExpr SearchExpr
	Content     string
	ContentExpr SearchExpr
	Source      string // 接入方式前缀：syslog / file / journald / winevent / http
	// RiskMin / RiskMax 按日志等级过滤（0-7），任一端传 -1 表示该端不限。
	// 两端传同一个数字即「只看这一级」；只传 RiskMin 就是「≥ 该级」。
	RiskMin int
	RiskMax int
	// View 是预置视角：security / ops / audit，只是把常用的条件组合封起来，
	// 数据本身还是一张表，避免再出现「按日志种类分表」导致的一条日志归属不清。
	View string
	// Unparsed：只看没被任何解析规则认出的日志。判据和列表「解析失败」一致：
	// fields.parser=fallback，或 parser 为空且不是性能采样（采样本来就不解析）。
	Unparsed bool
	// ExcludeMetric：查询时排除 Agent 性能采样（category=metric）。
	// 与 View 正交，可叠加（如「安全视角 + 忽略性能监控」）；只影响查询，不动入库数据。
	ExcludeMetric bool
	// Fallback：只看兜底解析（原始日志）——parser=fallback 且没有事件归类。
	// 列表里这类日志统一显示为「原始日志 / 兜底解析 / L0」，与 category 筛选互补。
	Fallback bool
	// SecLevel：按安全等级过滤（0-4），仅匹配规则打开了「安全等级」开关（fields.sec_on）的日志。
	// 安全等级由日志等级推导：Sec0=L0~L2、Sec1=L3、Sec2=L4、Sec3=L5、Sec4=L6~L7。
	// -1 表示不限。
	SecLevel int
	Limit    int
	Offset   int
}

func (s *Store) SearchLogs(ctx context.Context, q LogQuery) ([]*LogEntry, int, error) {
	where := []string{"ts >= $1", "ts <= $2"}
	args := []any{q.From, q.To}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.Replace(cond, "?", "$"+itoa(len(args)), 1))
	}
	// 按主机查历史日志：syslog 报文里的机器名与台账名不一定完全一致，
	// 同时给出 host_id 与主机名时用 OR 合并，任一命中都算这台机器的日志。
	switch {
	case q.HostID != "" && q.Hostname != "":
		args = append(args, q.HostID, q.Hostname)
		n := len(args)
		where = append(where, "(host_id = $"+itoa(n-1)+"::uuid OR lower(hostname) = lower($"+itoa(n)+"))")
	case q.HostID != "":
		add("host_id = ?::uuid", q.HostID)
	case q.Hostname != "":
		add("lower(hostname) = lower(?)", q.Hostname)
	}
	if q.Category != "" {
		add("category = ?", q.Category)
	}
	if q.Severity != "" {
		add("severity = ?", q.Severity)
	}
	// 等级按闭区间过滤：两端都为 -1 不加条件，0 是合法值（只要流水）。
	if q.RiskMin >= 0 {
		add("risk >= ?", q.RiskMin)
	}
	if q.RiskMax >= 0 {
		add("risk <= ?", q.RiskMax)
	}
	// 预置视角：同一份数据换筛选条件，不新增表、不复制规则。
	// 一条日志可以同时属于安全与审计（例如 sudo 成功），视角之间允许重叠。
	// 边界：安全视角不能直接拿 category='security' 当条件——pam 会话心跳
	// 也在 security 域，一天几千条，会把真正的攻击日志挤到看不见。
	// 判据用「打了安全标签」或「风险≥低危」，这才是值班要看的。
	switch q.View {
	case "security":
		where = append(where, `(COALESCE(fields->>'tags','') LIKE '%security%' OR risk >= 4)`)
	case "ops":
		where = append(where, `(category IN ('system','app','network','database') AND risk >= 3)`)
	case "audit":
		where = append(where, `(COALESCE(fields->>'tags','') LIKE '%audit%')`)
	case "metric":
		// 性能采样：Agent 上报的指标汇总，只按 category 认，不掺风险判据——
		// 采样本身永远是调试档，用 risk 过滤会一条都剩不下。
		where = append(where, `category = 'metric'`)
	case "nometric":
		// 日志审计页：排除 Agent 性能采样，只留真正的设备/应用日志。
		// 与 metric 正好互补，两个子菜单各看各的，互不掺杂。
		where = append(where, `category <> 'metric'`)
	}
	// 「未解析」筛选：与列表里的「解析失败」标记同口径——没有命中任何规则。
	// 性能采样不走解析器，单列一种数据，不能混进「解析失败」里。
	if q.Unparsed {
		where = append(where, `(COALESCE(fields->>'parser','') = 'fallback' OR (COALESCE(fields->>'parser','') = '' AND category <> 'metric'))`)
	}
	// 「原始日志」筛选：与列表里兜底解析的展示口径一致——parser=fallback 且无事件归类。
	if q.Fallback {
		where = append(where, `(COALESCE(fields->>'parser','') = 'fallback' AND COALESCE(event,'') = '')`)
	}
	// 安全等级筛选：只认规则开了安全等级开关的日志（详情/列表会展示 Sec-Level 的才算）。
	// 档位由日志等级推导，映射回内部 risk 区间：Sec0→risk0-3、Sec1→4、Sec2→5、Sec3→6、Sec4→7。
	if q.SecLevel >= 0 {
		lo, hi := 0, 3
		switch q.SecLevel {
		case 1:
			lo, hi = 4, 4
		case 2:
			lo, hi = 5, 5
		case 3:
			lo, hi = 6, 6
		case 4:
			lo, hi = 7, 7
		}
		args = append(args, lo, hi)
		n := len(args)
		where = append(where, "(COALESCE(fields->>'sec_on','') NOT IN ('','0','false') AND risk >= $"+itoa(n-1)+" AND risk <= $"+itoa(n)+")")
	}
	// 「忽略性能监控日志」勾选项：独立于 View，可与任意视角叠加。
	// 只加查询条件，不改入库数据——取消勾选即可看回采样日志。
	if q.ExcludeMetric {
		where = append(where, `category <> 'metric'`)
	}
	if q.Event != "" {
		// 与 ClickHouse 后端同义：事件归类按包含匹配，不必输入完整 key。
		add("event ILIKE ?", "%"+q.Event+"%")
	}
	if q.Source != "" {
		// 文件接入的日志 source 是绝对路径（/var/log/...），筛选值 file 统一按路径前缀匹配。
		if q.Source == "file" {
			where = append(where, `(source LIKE '/%' OR source LIKE 'file%')`)
		} else {
			add("source LIKE ?", q.Source+"%")
		}
	}
	kw := q.KeywordExpr
	if !kw.Valid && q.Keyword != "" {
		kw = SearchExpr{Valid: true, Kind: SearchText, Text: q.Keyword}
	}
	if kw.Valid {
		where = append(where, pgSearchExpr(&args, kw, []string{"message", "raw", "summary"}, true))
	}
	ct := q.ContentExpr
	if !ct.Valid && q.Content != "" {
		ct = SearchExpr{Valid: true, Kind: SearchText, Text: q.Content}
	}
	if ct.Valid {
		where = append(where, pgSearchExpr(&args, ct, []string{"message", "raw", "summary"}, false))
	}
	// 粘贴完整编号时只按主键查：编号本身唯一、且数据只在保留期内，
	// 不再叠加时间范围与主机/级别等筛选，避免「明明有这条，换了时间窗口就搜不到」。
	if q.Keyword != "" {
		if prefix, id, okCode := codeid.Parse(q.Keyword, false); okCode && prefix == codeid.PrefixLog {
			where, args = []string{"id = $1"}, []any{id}
		}
	}
	cond := strings.Join(where, " AND ")

	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM logs WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	args = append(args, limit, q.Offset)
	rows, err := s.Pool.Query(ctx, `
		SELECT id, ts, COALESCE(host_id::text,''), hostname, source, category, severity, level, risk,
		       facility, app, event, message, summary, fields, LEFT(raw, 4000)
		FROM logs WHERE `+cond+`
		ORDER BY ts DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*LogEntry{}
	for rows.Next() {
		e := &LogEntry{}
		var fields []byte
		if err := rows.Scan(&e.ID, &e.TS, &e.HostID, &e.Hostname, &e.Source, &e.Category,
			&e.Severity, &e.Level, &e.Risk, &e.Facility, &e.App, &e.Event, &e.Message, &e.Summary, &fields, &e.Raw); err != nil {
			return nil, 0, err
		}
		e.Fields = map[string]interface{}{}
		_ = json.Unmarshal(fields, &e.Fields)
		e.LogID = codeid.LogID(e.ID, e.TS)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

type LogStats struct {
	Total      int            `json:"total"`
	ByCategory map[string]int `json:"by_category"`
	BySeverity map[string]int `json:"by_severity"`
	ByRisk     map[string]int `json:"by_risk"` // 风险等级 0-7 分布，安全态势图用
	ByHost     []HostCount    `json:"by_host"`
	Timeline   []TimeBucket   `json:"timeline"`
	TopEvents  []EventCount   `json:"top_events"`
	TopSources []FieldCount   `json:"top_sources"` // 出现最多的源地址（fields.src_ip）
}

// FieldCount 任意字段的 TOP 计数（源地址、目的地址等）。
type FieldCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type HostCount struct {
	Hostname string `json:"hostname"`
	Count    int    `json:"count"`
}

type TimeBucket struct {
	TS    time.Time `json:"ts"`
	Count int       `json:"count"`
}

type EventCount struct {
	Event string `json:"event"`
	Count int    `json:"count"`
}

func (s *Store) LogStats(ctx context.Context, from, to time.Time, step time.Duration) (*LogStats, error) {
	st := &LogStats{ByCategory: map[string]int{}, BySeverity: map[string]int{}, ByRisk: map[string]int{},
		ByHost: []HostCount{}, Timeline: []TimeBucket{}, TopEvents: []EventCount{}, TopSources: []FieldCount{}}

	rows, err := s.Pool.Query(ctx,
		`SELECT category, severity, count(*) FROM logs WHERE ts >= $1 AND ts <= $2 GROUP BY 1,2`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cat, sev string
		var c int
		if err := rows.Scan(&cat, &sev, &c); err != nil {
			rows.Close()
			return nil, err
		}
		st.ByCategory[cat] += c
		st.BySeverity[sev] += c
		st.Total += c
	}
	rows.Close()

	// 风险等级分布（0-7）：安全态势大屏用，和日志级别分布分开看。
	rows, err = s.Pool.Query(ctx, `SELECT risk, count(*) FROM logs
		WHERE ts >= $1 AND ts <= $2 GROUP BY 1 ORDER BY 1`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var risk int
		var c int
		if err := rows.Scan(&risk, &c); err != nil {
			rows.Close()
			return nil, err
		}
		st.ByRisk[strconv.Itoa(risk)] += c
	}
	rows.Close()

	// 高频源地址：从解析字段里取 src_ip，没有这类字段时保持空数组。
	rows, err = s.Pool.Query(ctx, `SELECT fields->>'src_ip' AS ip, count(*) c FROM logs
		WHERE ts >= $1 AND ts <= $2 AND fields->>'src_ip' <> '' GROUP BY 1 ORDER BY c DESC LIMIT 8`, from, to)
	if err == nil {
		for rows.Next() {
			var f FieldCount
			if err := rows.Scan(&f.Name, &f.Count); err != nil {
				break
			}
			st.TopSources = append(st.TopSources, f)
		}
		rows.Close()
	}

	rows, err = s.Pool.Query(ctx, `SELECT hostname, count(*) c FROM logs
		WHERE ts >= $1 AND ts <= $2 GROUP BY 1 ORDER BY c DESC LIMIT 10`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h HostCount
		if err := rows.Scan(&h.Hostname, &h.Count); err != nil {
			rows.Close()
			return nil, err
		}
		st.ByHost = append(st.ByHost, h)
	}
	rows.Close()

	rows, err = s.Pool.Query(ctx, `SELECT date_bin(make_interval(secs => $3), ts, $1::timestamptz) b, count(*)
		FROM logs WHERE ts >= $1 AND ts <= $2 GROUP BY b ORDER BY b`, from, to, int(step.Seconds()))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var t TimeBucket
		if err := rows.Scan(&t.TS, &t.Count); err != nil {
			rows.Close()
			return nil, err
		}
		st.Timeline = append(st.Timeline, t)
	}
	rows.Close()

	rows, err = s.Pool.Query(ctx, `SELECT event, count(*) c FROM logs
		WHERE ts >= $1 AND ts <= $2 AND event <> '' GROUP BY 1 ORDER BY c DESC LIMIT 8`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e EventCount
		if err := rows.Scan(&e.Event, &e.Count); err != nil {
			rows.Close()
			return nil, err
		}
		st.TopEvents = append(st.TopEvents, e)
	}
	rows.Close()
	return st, nil
}

// EventOptions 给日志筛选框用：按触发次数从多到少列事件，允许输入任意关键字。
// 和总览 Top 8 分开，是为了候选能覆盖更多事件，又不影响总览卡片只显示 8 个。
func (s *Store) EventOptions(ctx context.Context, from, to time.Time, limit int) ([]EventCount, error) {
	if limit < 1 || limit > 200 { limit = 50 }
	rows, err := s.Pool.Query(ctx, `SELECT event, count(*) c FROM logs
		WHERE ts >= $1 AND ts <= $2 AND event <> '' GROUP BY 1 ORDER BY c DESC LIMIT $3`, from, to, limit)
	if err != nil { return nil, err }
	defer rows.Close()
	out := []EventCount{}
	for rows.Next() {
		var e EventCount
		if err := rows.Scan(&e.Event, &e.Count); err != nil { return nil, err }
		out = append(out, e)
	}
	return out, rows.Err()
}

// CategoryBreakdown 供总览使用：近 N 小时按类别聚合。
func (s *Store) CategoryTimeline(ctx context.Context, from, to time.Time, step time.Duration) (map[string][]TimeBucket, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT category, date_bin(make_interval(secs => $3), ts, $1::timestamptz) b, count(*)
		FROM logs WHERE ts >= $1 AND ts <= $2 GROUP BY 1,2 ORDER BY 2`,
		from, to, int(step.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]TimeBucket{}
	for rows.Next() {
		var cat string
		var t TimeBucket
		if err := rows.Scan(&cat, &t.TS, &t.Count); err != nil {
			return nil, err
		}
		out[cat] = append(out[cat], t)
	}
	return out, rows.Err()
}

// UpdateLogFields 修正一条日志的解析字段（fields），供日志详情里手动纠错。
// 审计平台允许人工修正解析结果：设备日志格式千奇百怪，规则库覆盖不到时，
// 让人把字段改对，比丢弃或保留错误字段更有价值。改动写审计日志由调用方负责。
func (s *Store) UpdateLogFields(ctx context.Context, id int64, fields map[string]interface{}) error {
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE logs SET fields=$1::jsonb WHERE id=$2`, string(b), id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// pgSearchExpr 把统一的检索表达式翻译成 PostgreSQL 条件，参数按顺序追加到 args。
// 与 ClickHouse 版本共享同一份解析结果，保证同一个搜索框在两套后端语义一致。
func pgSearchExpr(args *[]any, e SearchExpr, cols []string, includeFields bool) string {
	if e.Kind == SearchField && len(e.Field) > 0 {
		target := pgJSONPath(e.Field)
		if e.ValueKind == SearchRegex {
			op := "~"
			if strings.Contains(e.Flags, "i") {
				op = "~*"
			}
			return target + " " + op + " " + pgArg(args, e.Value)
		}
		return target + " ILIKE " + pgArg(args, "%"+e.Value+"%")
	}
	parts := make([]string, 0, len(cols)+1)
	if e.Kind == SearchRegex {
		op := "~"
		if strings.Contains(e.Flags, "i") {
			op = "~*"
		}
		for _, c := range cols {
			parts = append(parts, c+" "+op+" "+pgArg(args, e.Text))
		}
		if includeFields {
			parts = append(parts, "fields::text "+op+" "+pgArg(args, e.Text))
		}
	} else {
		like := pgArg(args, "%"+e.Text+"%")
		for _, c := range cols {
			parts = append(parts, c+" ILIKE "+like)
		}
		if includeFields {
			parts = append(parts, "fields::text ILIKE "+like)
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func pgArg(args *[]any, v any) string {
	*args = append(*args, v)
	return "$" + itoa(len(*args))
}

func pgJSONPath(path []string) string {
	if len(path) == 1 {
		return "COALESCE(fields->>'" + strings.ReplaceAll(path[0], "'", "''") + "','')"
	}
	esc := make([]string, 0, len(path))
	for _, p := range path {
		esc = append(esc, strings.ReplaceAll(strings.ReplaceAll(p, `\`, `\\`), `"`, `\"`))
	}
	return "COALESCE(fields#>>'{" + strings.Join(esc, ",") + "}','')"
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		p--
		b[p] = '-'
	}
	return string(b[p:])
}

var _ = pgx.ErrNoRows
