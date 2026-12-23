// Package chstore 提供基于 ClickHouse HTTP 接口的日志存储实现。
//
// 为什么用 HTTP 接口而不是 clickhouse-go 驱动：
//   - 零外部依赖，不改动 go.mod / go.sum，离线环境也能编译；
//   - JSONEachRow 格式的批量写入本身就能达到很高的吞吐，够用；
//   - 便于在演示环境里用 curl 直接验证每条查询。
//
// 本实现满足 store.LogStore 接口。非日志职责（资产、告警、事件、字段修正）
// 仍由 PostgreSQL 承担，通过持有的 *store.Store 引用完成。
package chstore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/loglens/loglens/internal/codeid"
	"github.com/loglens/loglens/internal/store"
)

// Store 是 ClickHouse 日志后端。
type Store struct {
	URL      string // 如 http://127.0.0.1:8123
	Database string // 默认 default
	Client   *http.Client
	PG       *store.Store // 元数据与字段修正仍走 PostgreSQL
	// nextSeq 是日志主键里的序号部分：全局递增、不按天归零，
	// 启动时从库里已有的最大主键续上，这样同一天重启也不会撞号。
	nextSeq atomic.Int64
}

// New 创建 CH 后端。pg 可为 nil（纯写入演示时），但检索合并字段修正会跳过。
func New(chURL, database string, pg *store.Store) *Store {
	if chURL == "" {
		chURL = "http://127.0.0.1:8123"
	}
	if database == "" {
		database = "default"
	}
	// 库名会拼进 SQL，限制为安全标识符，避免配置注入。
	for _, r := range database {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			database = "loglens"
			break
		}
	}
	if !strings.HasPrefix(chURL, "http") {
		chURL = "http://" + chURL
	}
	s := &Store{
		URL:      strings.TrimRight(chURL, "/"),
		Database: database,
		PG:       pg,
		Client: &http.Client{
			Timeout: 60 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
	return s
}

// EnsureSchema 建库建表。幂等，启动时调用。
// 注意：建库必须通过 default 库执行，不能带 ?database=<尚未创建的库>。
func (s *Store) EnsureSchema(ctx context.Context) error {
	createDB := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", s.Database)
	if err := s.execIn(ctx, "default", createDB, nil); err != nil {
		return err
	}
	ddl := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.logs (
			id UInt64,
			ts DateTime64(3),
			host_id String,
			hostname String,
			source String,
			category String,
			severity String,
			level UInt8,
			risk UInt8,
			facility String,
			app String,
			event String,
			message String,
			summary String,
			fields String,
			raw String
		) ENGINE = MergeTree
		PARTITION BY toYYYYMM(ts)
		ORDER BY (hostname, ts, id)
		TTL toDateTime(ts) + INTERVAL 90 DAY DELETE`, s.Database),
	}
	for _, q := range ddl {
		if err := s.exec(ctx, q, nil); err != nil {
			return err
		}
	}
	// 老库补列：CREATE TABLE IF NOT EXISTS 不会给已有表加字段。
	// 新列必须先回填再给默认值：CH 的 DEFAULT 是「读取时求值」，直接加上去
	// 会让所有历史日志都变成 2（审计级），流水日志于是全被抬进列表。
	// 这里只在列确实不存在时补一次，避免每次启动都跑一遍 mutation。
	if !s.hasColumn(ctx, "risk") {
		if err := s.exec(ctx, fmt.Sprintf(
			"ALTER TABLE %s.logs ADD COLUMN risk UInt8 DEFAULT 2", s.Database), nil); err != nil {
			log.Printf("[chstore] 补列 risk 失败（老数据风险等级可能不准）: %v", err)
		} else if err := s.exec(ctx, buildRiskBackfill(s.Database), nil); err != nil {
			log.Printf("[chstore] 回填历史日志风险等级失败: %v", err)
		}
	}
	s.resumeSeq(ctx)
	return nil
}

// hasColumn 判断表上是否已有某列（用于区分「新装」和「老库升级」）。
func (s *Store) hasColumn(ctx context.Context, col string) bool {
	sql := fmt.Sprintf("SELECT count() AS c FROM system.columns WHERE database = '%s' AND table = 'logs' AND name = '%s'",
		quote(s.Database), quote(col))
	data, err := s.query(ctx, sql)
	if err != nil {
		return false
	}
	var row struct {
		C flexInt `json:"c"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &row); err != nil {
		return false
	}
	return int(row.C) > 0
}

// buildRiskBackfill 把历史日志的风险等级按事件/级别补一遍，
// 规则与 logparse.DecideRisk 保持一致（SQL 版是近似的，新日志走 Go 侧精确推导）。
func buildRiskBackfill(db string) string {
	flow := `'http.access','fw.session','dns.query','dhcp.lease','lb.event','mq.event',` +
		`'container.event','k8s.event','virt.event','storage.event','mail.event','wifi.event',` +
		`'db.log','app.es','service.scope_consumed','net.cisco','net.mikrotik','net.ruijie','net.module'`
	low := `'ssh.login_failed','ssh.invalid_user','auth.failure','selinux.denied','fw.policy',` +
		`'ids.alert','win.login_failed','win.account_locked'`
	return fmt.Sprintf(`ALTER TABLE %s.logs UPDATE risk = multiIf(
		event IN (%s), 0,
		category = 'network', 0,
		event IN (%s), 4,
		event = 'ssh.auth_exceeded', 5,
		event = 'win.audit_log_cleared', 6,
		severity = 'emergency', 7,
		severity = 'alert', 6,
		severity = 'critical', 4,
		severity IN ('error','warning'), 3,
		severity = 'debug', 1,
		2) WHERE 1`, db, flow, low)
}

// resumeSeq 从库里已有的最大主键把序号续上。
// 序号全局递增、不按天归零，所以只要接着最大值往后发就不会重复；
// 查不到（空库或全是老雪花主键）就从 0 开始。
func (s *Store) resumeSeq(ctx context.Context) {
	// toString 是必须的：CH 默认把 UInt64 输出成带引号的字符串，直接解成 int64 会失败。
	sql := fmt.Sprintf("SELECT ifNull(toString(max(id)), '') AS mx FROM %s.logs WHERE id >= %d AND id < %d",
		s.Database, codeid.MinLocalID, codeid.MaxLocalID)
	data, err := s.query(ctx, sql)
	if err != nil {
		log.Printf("[chstore] 续号失败，序号从 0 开始：%v", err)
		return
	}
	var row struct {
		Max string `json:"mx"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &row); err != nil || row.Max == "" {
		return
	}
	maxID, err := strconv.ParseInt(row.Max, 10, 64)
	if err != nil {
		return
	}
	if seq := codeid.SeqOf(maxID); seq > 0 {
		s.nextSeq.Store(seq)
		log.Printf("[chstore] 日志序号续到 %d", seq)
	}
}

// query 执行一次 CH 查询，返回原始响应体。
// Ping 探测日志数据库连通性，供服务状态页使用。
func (s *Store) Ping(ctx context.Context) error {
	_, err := s.query(ctx, "SELECT 1 AS ok")
	return err
}

func (s *Store) query(ctx context.Context, sql string) ([]byte, error) {
	u := s.URL + "/?database=" + url.QueryEscape(s.Database)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(sql+"\nFORMAT JSONEachRow"))
	if err != nil {
		return nil, err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("clickhouse %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// exec 执行无结果语句（DDL / INSERT）。
func (s *Store) exec(ctx context.Context, sql string, rows io.Reader) error {
	return s.execIn(ctx, s.Database, sql, rows)
}

// execIn 允许显式指定请求使用的库，建库时需要用 default。
func (s *Store) execIn(ctx context.Context, database string, sql string, rows io.Reader) error {
	u := s.URL + "/?database=" + url.QueryEscape(database)
	var body io.Reader
	if rows != nil {
		body = io.MultiReader(strings.NewReader(sql+"\n"), rows)
	} else {
		body = strings.NewReader(sql)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, body)
	if err != nil {
		return err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("clickhouse %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return nil
}

// chRow 是 JSONEachRow 反序列化用的中间结构。ts 用毫秒整数，规避时区歧义。
// flexInt 兼容 ClickHouse JSONEachRow 把 UInt64 输出成数字或字符串两种情况。
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*f = flexInt(v)
	return nil
}

type chRow struct {
	ID       flexInt `json:"id"`
	TSMs     flexInt `json:"ts_ms"`
	HostID   string  `json:"host_id"`
	Hostname string  `json:"hostname"`
	Source   string  `json:"source"`
	Category string  `json:"category"`
	Severity string  `json:"severity"`
	Level    int     `json:"level"`
	Risk     uint8   `json:"risk"`
	Facility string  `json:"facility"`
	App      string  `json:"app"`
	Event    string  `json:"event"`
	Message  string  `json:"message"`
	Summary  string  `json:"summary"`
	Fields   string  `json:"fields"`
	Raw      string  `json:"raw"`
}

const selectCols = `id, toUnixTimestamp64Milli(ts) AS ts_ms, host_id, hostname, source,
	category, severity, level, risk, facility, app, event, message, summary, fields, raw`

func scanRows(data []byte) ([]*store.LogEntry, error) {
	out := []*store.LogEntry{}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var r chRow
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, err
		}
		e := &store.LogEntry{
			ID:       int64(r.ID),
			TS:       time.UnixMilli(int64(r.TSMs)),
			HostID:   r.HostID,
			Hostname: r.Hostname,
			Source:   r.Source,
			Category: r.Category,
			Severity: r.Severity,
			Level:    r.Level,
			Risk:     int(r.Risk),
			Facility: r.Facility,
			App:      r.App,
			Event:    r.Event,
			Message:  r.Message,
			Summary:  r.Summary,
			Raw:      r.Raw,
			Fields:   map[string]interface{}{},
		}
		if r.Fields != "" {
			_ = json.Unmarshal([]byte(r.Fields), &e.Fields)
		}
		out = append(out, e)
	}
	return out, nil
}

// InsertLogs 批量写入日志明细，随后触发与 PG 后端相同的旁路钩子。
func (s *Store) InsertLogs(ctx context.Context, entries []*store.LogEntry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	n := 0
	for _, e := range entries {
		fields, _ := json.Marshal(e.Fields)
		if len(e.Fields) == 0 {
			fields = []byte("{}")
		}
		raw := e.Raw
		if len(raw) > 8000 {
			raw = raw[:8000]
		}
		// 主键 = 日块（自 2020-01-01 的天数）* 1e8 + 序号，编号里的日期与序号
		// 都能直接从主键读出来，不需要多存一列。
		ts := e.TS
		if ts.IsZero() {
			ts = time.Now()
		}
		id := codeid.LocalID(ts, s.nextSeq.Add(1))
		row := map[string]interface{}{
			"id": id,
			// ts 必须按「与 ClickHouse 服务器相同的本地钟面」写字面值。
			// DateTime64 本身不带时区，CH 会把裸字面值按服务器 Local 时区解释成绝对时刻；
			// 而查询边界 toDateTime64(unix_ms) 是按 UTC 解释 unix 秒的，两边必须用同一把尺子。
			// 之前这里写 ts.UTC() 的钟面，但服务器实际是 Asia/Shanghai(+8) 而非 Etc/UTC，
			// 于是新写入的日志被解释成慢 8 小时，全部落到查询窗口外，表现为「查不到日志」。
			// 用 ts.Local().Format 写本地钟面，CH 按同一个 Local 解释回来，绝对时刻才与 unix 边界一致。
			"ts":       ts.Local().Format("2006-01-02 15:04:05.000"),
			"host_id":  e.HostID,
			"hostname": e.Hostname,
			"source":   e.Source,
			"category": e.Category,
			"severity": e.Severity,
			"level":    e.Level,
			"risk":     e.Risk,
			"facility": e.Facility,
			"app":      e.App,
			"event":    e.Event,
			"message":  e.Message,
			"summary":  e.Summary,
			"fields":   string(fields),
			"raw":      raw,
		}
		if err := enc.Encode(row); err != nil {
			return n, err
		}
		n++
	}
	cols := "id, ts, host_id, hostname, source, category, severity, level, risk, facility, app, event, message, summary, fields, raw"
	sql := fmt.Sprintf("INSERT INTO %s.logs (%s) FORMAT JSONEachRow", s.Database, cols)
	if err := s.exec(ctx, sql, &buf); err != nil {
		return 0, err
	}
	// 与 PG 后端完全一致：写成功后触发转发与事件订阅。
	if s.PG != nil {
		s.PG.FireLogHooks(entries)
	} else {
		log.Printf("[chstore] 无 PG 引用，跳过旁路钩子（%d 条）", n)
	}
	return n, nil
}

// whereClause 把 LogQuery 翻译成 CH 的 WHERE 片段与参数。
func whereClause(q store.LogQuery) string {
	// 粘贴完整编号时只按主键查：编号本身唯一、且数据只在保留期内，
	// 不再叠加时间范围与主机/级别等筛选，避免「明明有这条，换了时间窗口就搜不到」。
	if q.Keyword != "" {
		if prefix, id, okCode := codeid.Parse(q.Keyword, true); okCode && prefix == codeid.PrefixLog {
			return fmt.Sprintf("id = %d", id)
		}
	}
	w := []string{fmt.Sprintf("ts >= toDateTime64(%d/1000, 3)", q.From.UnixMilli()),
		fmt.Sprintf("ts <= toDateTime64(%d/1000, 3)", q.To.UnixMilli())}
	if q.HostID != "" && q.Hostname != "" {
		w = append(w, fmt.Sprintf("(host_id = '%s' OR lower(hostname) = lower('%s'))",
			quote(q.HostID), quote(q.Hostname)))
	} else if q.HostID != "" {
		w = append(w, fmt.Sprintf("host_id = '%s'", quote(q.HostID)))
	} else if q.Hostname != "" {
		w = append(w, fmt.Sprintf("lower(hostname) = lower('%s')", quote(q.Hostname)))
	}
	if q.Category != "" {
		w = append(w, fmt.Sprintf("category = '%s'", quote(q.Category)))
	}
	if q.Severity != "" {
		w = append(w, fmt.Sprintf("severity = '%s'", quote(q.Severity)))
	}
	// 等级区间与视角筛选，和 PG 后端保持同一套语义（-1 表示该端不限）。
	if q.RiskMin >= 0 {
		w = append(w, fmt.Sprintf("risk >= %d", q.RiskMin))
	}
	if q.RiskMax >= 0 {
		w = append(w, fmt.Sprintf("risk <= %d", q.RiskMax))
	}
	// 与 PG 后端同义：安全视角不按 category 判（pam 会话也在 security 域），
	// 看「有没有打安全标签」或「风险是否到低危以上」。
	switch q.View {
	case "security":
		w = append(w, "(positionCaseInsensitive(fields, 'security') > 0 OR risk >= 4)")
	case "ops":
		w = append(w, "(category IN ('system','app','network','database') AND risk >= 3)")
	case "audit":
		w = append(w, "positionCaseInsensitive(fields, 'audit') > 0")
	case "metric":
		w = append(w, "category = 'metric'")
	case "nometric":
		w = append(w, "category != 'metric'")
	}
	// 与 PG 同口径：「未解析」= parser 是 fallback，或没写 parser 且不是性能采样。
	// fields 在 CH 里是 JSON 字符串，用 JSONExtractString 取 parser，别用 LIKE 误伤。
	if q.Unparsed {
		w = append(w, `(JSONExtractString(fields, 'parser') = 'fallback' OR (JSONExtractString(fields, 'parser') = '' AND category != 'metric'))`)
	}
	// 「原始日志」：与 PG / 列表展示口径一致——parser=fallback 且无事件归类。
	if q.Fallback {
		w = append(w, `(JSONExtractString(fields, 'parser') = 'fallback' AND event = '')`)
	}
	// 安全等级筛选：只认开了安全等级开关（fields.sec_on）的日志，档位映射到 risk 区间（与 PG 同口径）。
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
		w = append(w, fmt.Sprintf("(JSONExtractRaw(fields, 'sec_on') NOT IN ('','0','false','null') AND risk >= %d AND risk <= %d)", lo, hi))
	}
	// 与 PG 后端一致：「忽略性能监控日志」独立于 View，可与任意视角叠加，只影响查询。
	if q.ExcludeMetric {
		w = append(w, "category != 'metric'")
	}
	if q.Event != "" {
		// 事件归类写全 key 太麻烦：按包含匹配，输入 SSH / login 都能定位到同类事件。
		w = append(w, fmt.Sprintf("positionCaseInsensitive(event, '%s') > 0", quote(q.Event)))
	}
	if q.Source != "" {
		// 文件接入的 source 是绝对路径（/var/log/...），筛 file 统一按路径前缀匹配，与 PG 同口径。
		if q.Source == "file" {
			w = append(w, "(source LIKE '/%' OR source LIKE 'file%')")
		} else {
			w = append(w, fmt.Sprintf("source LIKE '%s%%'", quote(q.Source)))
		}
	}
	kw := q.KeywordExpr
	if !kw.Valid && q.Keyword != "" {
		// 内部直接构造 LogQuery（未走 API 解析）时保持老行为：纯包含匹配。
		kw = store.SearchExpr{Valid: true, Kind: store.SearchText, Text: q.Keyword}
	}
	if kw.Valid {
		w = append(w, chSearchExpr(kw, []string{"message", "raw", "summary"}, true))
	}
	ct := q.ContentExpr
	if !ct.Valid && q.Content != "" {
		ct = store.SearchExpr{Valid: true, Kind: store.SearchText, Text: q.Content}
	}
	if ct.Valid {
		// 独立「内容」过滤只看正文三列，不扫 fields，避免和关键词框的 JSON 查找串味。
		w = append(w, chSearchExpr(ct, []string{"message", "raw", "summary"}, false))
	}
	return strings.Join(w, " AND ")
}

func quote(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `\'`)
}

// chSearchExpr 把统一解析后的检索表达式翻译成 ClickHouse 条件。
// includeFields=true 时关键词框还会扫描整段 fields JSON，支持没写字段名的裸搜。
func chSearchExpr(e store.SearchExpr, cols []string, includeFields bool) string {
	if e.Kind == store.SearchField && len(e.Field) > 0 {
		target := chJSONExtract(e.Field)
		if e.ValueKind == store.SearchRegex {
			return fmt.Sprintf("match(%s, '%s')", target, quote(store.CHRegexPattern(e.Value, e.Flags)))
		}
		return fmt.Sprintf("positionCaseInsensitive(%s, '%s') > 0", target, quote(e.Value))
	}
	parts := make([]string, 0, len(cols)+1)
	if e.Kind == store.SearchRegex {
		pat := quote(store.CHRegexPattern(e.Text, e.Flags))
		for _, c := range cols {
			parts = append(parts, fmt.Sprintf("match(%s, '%s')", c, pat))
		}
		if includeFields {
			parts = append(parts, fmt.Sprintf("match(fields, '%s')", pat))
		}
	} else {
		k := quote(e.Text)
		for _, c := range cols {
			parts = append(parts, fmt.Sprintf("positionCaseInsensitive(%s, '%s') > 0", c, k))
		}
		if includeFields {
			parts = append(parts, fmt.Sprintf("positionCaseInsensitive(fields, '%s') > 0", k))
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func chJSONExtract(path []string) string {
	args := make([]string, 0, len(path)+1)
	args = append(args, "fields")
	for _, p := range path {
		args = append(args, "'"+quote(p)+"'")
	}
	return "JSONExtractString(" + strings.Join(args, ", ") + ")"
}

// SearchLogs 检索日志并合并 PG 里的字段修正。
func (s *Store) SearchLogs(ctx context.Context, q store.LogQuery) ([]*store.LogEntry, int, error) {
	cond := whereClause(q)
	data, err := s.query(ctx, fmt.Sprintf("SELECT count() AS c FROM %s.logs WHERE %s", s.Database, cond))
	if err != nil {
		return nil, 0, err
	}
	// count() 单行聚合，JSONEachRow 输出的是单个对象而非数组。
	var cnt struct {
		C flexInt `json:"c"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &cnt); err != nil {
		return nil, 0, err
	}
	total := int(cnt.C)
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	data, err = s.query(ctx, fmt.Sprintf("SELECT %s FROM %s.logs WHERE %s ORDER BY ts DESC, id DESC LIMIT %d OFFSET %d",
		selectCols, s.Database, cond, limit, q.Offset))
	if err != nil {
		return nil, 0, err
	}
	items, err := scanRows(data)
	if err != nil {
		return nil, 0, err
	}
	// 日志号同样由主键派生，和 PG 后端保持一致的展示口径。
	for _, e := range items {
		e.LogID = codeid.LogIDLocal(e.ID, e.TS)
	}
	if s.PG != nil && len(items) > 0 {
		ids := make([]int64, 0, len(items))
		for _, e := range items {
			ids = append(ids, e.ID)
		}
		if ov, err := s.PG.GetFieldOverrides(ctx, ids); err == nil {
			for _, e := range items {
				if f, ok := ov[e.ID]; ok {
					e.Fields = f
				}
			}
		} else {
			log.Printf("[chstore] 合并字段修正失败: %v", err)
		}
	}
	return items, total, nil
}

type aggRow struct {
	Cat    string  `json:"cat"`
	Sev    string  `json:"sev"`
	Host   string  `json:"hostname"`
	Ev     string  `json:"event"`
	Bucket flexInt `json:"b"`
	C      flexInt `json:"c"`
}

func scanAgg(data []byte, f func(aggRow)) error {
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var r aggRow
		if err := json.Unmarshal(line, &r); err != nil {
			return err
		}
		f(r)
	}
	return nil
}

func timeRange(from, to time.Time) string {
	return fmt.Sprintf("ts >= toDateTime64(%d/1000,3) AND ts <= toDateTime64(%d/1000,3)", from.UnixMilli(), to.UnixMilli())
}

// LogStats 四类聚合，与 PG 后端返回结构完全一致。
func (s *Store) LogStats(ctx context.Context, from, to time.Time, step time.Duration) (*store.LogStats, error) {
	st := &store.LogStats{ByCategory: map[string]int{}, BySeverity: map[string]int{}, ByRisk: map[string]int{},
		ByHost: []store.HostCount{}, Timeline: []store.TimeBucket{}, TopEvents: []store.EventCount{},
		TopSources: []store.FieldCount{}}
	rng := timeRange(from, to)

	data, err := s.query(ctx, fmt.Sprintf("SELECT category AS cat, severity AS sev, count() AS c FROM %s.logs WHERE %s GROUP BY cat, sev", s.Database, rng))
	if err != nil {
		return nil, err
	}
	if err := scanAgg(data, func(r aggRow) {
		st.ByCategory[r.Cat] += int(r.C)
		st.BySeverity[r.Sev] += int(r.C)
		st.Total += int(r.C)
	}); err != nil {
		return nil, err
	}

	// 风险等级 0-7 分布。
	data, err = s.query(ctx, fmt.Sprintf("SELECT toString(risk) AS cat, count() AS c FROM %s.logs WHERE %s GROUP BY risk ORDER BY risk", s.Database, rng))
	if err != nil {
		return nil, err
	}
	if err := scanAgg(data, func(r aggRow) { st.ByRisk[r.Cat] += int(r.C) }); err != nil {
		return nil, err
	}

	// 高频源地址：fields 在 CH 里是 JSON 字符串，用 JSONExtractString 取。
	data, err = s.query(ctx, fmt.Sprintf(`SELECT JSONExtractString(fields, 'src_ip') AS hostname, count() AS c
		FROM %s.logs WHERE %s AND JSONExtractString(fields, 'src_ip') != '' GROUP BY hostname ORDER BY c DESC LIMIT 8`, s.Database, rng))
	if err == nil {
		if err := scanAgg(data, func(r aggRow) {
			st.TopSources = append(st.TopSources, store.FieldCount{Name: r.Host, Count: int(r.C)})
		}); err != nil {
			return nil, err
		}
	}

	data, err = s.query(ctx, fmt.Sprintf("SELECT hostname, count() AS c FROM %s.logs WHERE %s GROUP BY hostname ORDER BY c DESC LIMIT 10", s.Database, rng))
	if err != nil {
		return nil, err
	}
	if err := scanAgg(data, func(r aggRow) {
		st.ByHost = append(st.ByHost, store.HostCount{Hostname: r.Host, Count: int(r.C)})
	}); err != nil {
		return nil, err
	}

	bucket := int64(step.Seconds())
	if bucket < 1 {
		bucket = 3600
	}
	data, err = s.query(ctx, fmt.Sprintf(`SELECT toUnixTimestamp(toStartOfInterval(ts, INTERVAL %d SECOND)) * 1000 AS b, count() AS c
		FROM %s.logs WHERE %s GROUP BY b ORDER BY b`, bucket, s.Database, rng))
	if err != nil {
		return nil, err
	}
	if err := scanAgg(data, func(r aggRow) {
		st.Timeline = append(st.Timeline, store.TimeBucket{TS: time.UnixMilli(int64(r.Bucket)), Count: int(r.C)})
	}); err != nil {
		return nil, err
	}

	// 这里列的别名必须叫 event：scanAgg 按 aggRow 的 json tag 取值，
	// 早先写成 AS ev 导致取到的 Event 全是空串，总览「高频事件」和筛选候选都空。
	data, err = s.query(ctx, fmt.Sprintf("SELECT event AS event, count() AS c FROM %s.logs WHERE %s AND event != '' GROUP BY event ORDER BY c DESC LIMIT 8", s.Database, rng))
	if err != nil {
		return nil, err
	}
	if err := scanAgg(data, func(r aggRow) {
		st.TopEvents = append(st.TopEvents, store.EventCount{Event: r.Ev, Count: int(r.C)})
	}); err != nil {
		return nil, err
	}
	return st, nil
}

// EventOptions 给筛选框用：按触发次数优先列出事件候选。
func (s *Store) EventOptions(ctx context.Context, from, to time.Time, limit int) ([]store.EventCount, error) {
	if limit < 1 || limit > 200 { limit = 50 }
	data, err := s.query(ctx, fmt.Sprintf("SELECT event AS event, count() AS c FROM %s.logs WHERE %s AND event != '' GROUP BY event ORDER BY c DESC LIMIT %d",
		s.Database, timeRange(from, to), limit))
	if err != nil { return nil, err }
	out := []store.EventCount{}
	if err := scanAgg(data, func(r aggRow) {
		out = append(out, store.EventCount{Event: r.Ev, Count: int(r.C)})
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// CategoryTimeline 按分类按时间窗聚合。
func (s *Store) CategoryTimeline(ctx context.Context, from, to time.Time, step time.Duration) (map[string][]store.TimeBucket, error) {
	bucket := int64(step.Seconds())
	if bucket < 1 {
		bucket = 3600
	}
	rng := timeRange(from, to)
	data, err := s.query(ctx, fmt.Sprintf(`SELECT category AS cat, toUnixTimestamp(toStartOfInterval(ts, INTERVAL %d SECOND)) * 1000 AS b, count() AS c
		FROM %s.logs WHERE %s GROUP BY cat, b ORDER BY b`, bucket, s.Database, rng))
	if err != nil {
		return nil, err
	}
	out := map[string][]store.TimeBucket{}
	if err := scanAgg(data, func(r aggRow) {
		out[r.Cat] = append(out[r.Cat], store.TimeBucket{TS: time.UnixMilli(int64(r.Bucket)), Count: int(r.C)})
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateLogFields 把字段修正写入 PostgreSQL 覆盖表；CH 明细保持不可变。
func (s *Store) UpdateLogFields(ctx context.Context, id int64, fields map[string]interface{}) error {
	if s.PG == nil {
		return fmt.Errorf("ClickHouse 后端需要 PostgreSQL 连接以保存字段修正")
	}
	return s.PG.PutFieldOverride(ctx, id, fields, "")
}

// 编译期断言：确保满足接口。
var _ store.LogStore = (*Store)(nil)

// 供演示/压测工具使用的辅助函数：把毫秒转成 CH 可接受的 DateTime64 文本。
func FormatTS(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04:05.000")
}

// ParseID 把字符串 ID 转 int64，供生成器解析命令行参数。
func ParseID(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}
