package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// 用途标签，与 Category 正交：Category 说「这条日志属于哪个技术域」，
// Tags 说「这条日志要不要留痕、要不要当安全事件看」。取值见
// logparse.TagAudit / logparse.TagSecurity，库里存逗号分隔的字符串。
//
// 为什么不再用排他型的 log_type：一条 syslog 流天然混合。同一个 auth.log 里
// sudo 命令要留痕、登录失败算安全、Disconnected 只是普通记录，而这些都是同桌
// 规则认领的同一族日志。把「告警/审计」钉死在规则上，等于假设这族日志全都是
// 那一种，前提本身不成立；「告警」更是判定结果，由 alert_rules 运行时决定，
// 不该在解析期贴静态标签。

// DecideCond 判定条件：拿一条字段和期望值比较，支持正则。
// op: has / eq / ne / contains / prefix / suffix / re（re 用 Go 正则）。
type DecideCond struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// DecideRule 一条判定分支：When 里的条件全部满足，就把非空的输出写到日志上。
// 多条按顺序判定，后面的覆盖前面的（方便先写通用再写特例）。
type DecideRule struct {
	// Kind 用来区分这条分支是「通用判定(空)」还是「解析工作台里的日志等级规则(level)」。
	// 引擎不关心它，只按 When/Set* 执行；工作台靠它把等级条件单独编辑，
	// 不至于在第三步的分支列表里被当成通用分支改坏。
	Kind        string       `json:"kind,omitempty"`
	When        []DecideCond `json:"when"`
	SetEvent    string       `json:"set_event"`
	SetCategory string       `json:"set_category"`
	SetLogLevel int          `json:"set_log_level"`
	SecEnabled  *bool        `json:"sec_enabled,omitempty"`
}

// ParseRule 一条日志解析规则。
type ParseRule struct {
	ID       int64    `json:"id"`
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Vendor   string   `json:"vendor"`
	Device   string   `json:"device"`
	// OSName / OSVersion 是设备身份的第三级：服务器与终端填系统类型+系统版本
	// （Ubuntu / 22.04），数据库填数据库类型+版本（KingbaseES / V8R6）。
	// 网络/安全/应用设备走 Vendor+Model，这两列留空。
	OSName   string   `json:"os_name"`
	OSVersion string  `json:"os_version"`
	Model    string   `json:"model"`
	Tags     []string `json:"tags"`
	Category string   `json:"category"`
	Severity string   `json:"severity"`
	// Risk 是业务日志等级（0-7）；-1 表示按事件/设备级别自动推导。
	// 允许一条 syslog 同时被判成审计留痕和告警关注：标签可叠加，等级由更具体的规则给出。
	Risk int `json:"risk"`
	// 双等级口径（规则库与详情展示用，内部筛选/告警仍走 Risk）：
	// LogLevel 0-7 日志等级；SecLevel 已废弃（安全等级按日志等级推导）；SecEnabled 安全等级开关。
	// -1 表示自动推导；SecEnabled=false 时详情不展示安全等级。
	LogLevel   int    `json:"log_level"`
	SecLevel   int    `json:"sec_level"`
	SecEnabled bool   `json:"sec_enabled"`
	Event      string `json:"event"`
	Pattern    string `json:"pattern"`
	// PatternOverride 是用户在规则库里改写过的正则。非空时解析期优先用它
	// （见 logparse.applyOverrides），内置条目的 Pattern 只作「默认口径 / 恢复默认」。
	PatternOverride string `json:"pattern_override"`
	// SummaryOverride 是用户改写过的摘要模板（{字段} 占位，取不到值的段整段丢弃）；
	// 空表示仍用代码默认摘要。
	SummaryOverride string `json:"summary_override"`
	// Edited 表示这条规则被人在页面上动过：内置种子升级时不再覆盖它的身份字段
	// （名称、厂商、系统、型号、归类、等级、标签），只刷新默认正则与样例。
	Edited bool `json:"edited"`
	Note       string `json:"note"`
	// Sample 是这条规则对应的真实日志样例（来自厂商文档/现场抓包）。
	// 规则库里最常被问的一句话是「这条规则到底认哪种日志」，一行样例比一段说明有用。
	Sample string `json:"sample"`
	Builtin bool `json:"builtin"`
	// CodeDriven 表示这条解析由程序代码实现（字段识别 + 字段条件，或写死的内置正则），
	// 库里的 pattern 只作展示与克隆模板，不参与匹配。这类条目照样能改等级、归类、
	// 标签和启用状态——『不在规则库里』曾经让用户既搜不到也改不了，那是设计缺陷。
	CodeDriven bool `json:"code_driven"`
	Enabled    bool   `json:"enabled"`
	Priority   int    `json:"priority"`
	// SourceIDs 为空表示对所有日志源生效；非空时只对这些登记日志源生效。
	SourceIDs []int64 `json:"source_ids"`
	// HostIDs 为空表示对所有资产生效；非空时只对这些资产（hosts.id）生效。
	HostIDs []string `json:"host_ids"`
	// FieldMap 规则级字段映射：正则捕获组名 → 标准字段名，优先于全局字段别名。
	FieldMap map[string]string `json:"field_map"`
	// DecideRules 判定条件：正则命中后，再按这些字段条件决定事件归类/日志类型/日志等级。
	// 空数组表示不做条件判定，沿用规则上的固定结论。
	DecideRules []DecideRule `json:"decide_rules"`
	// FieldFormats 字段输出格式：字段名 → strftime 风格样式（时间字段用），解析时据此规范化。
	FieldFormats map[string]string `json:"field_formats"`
	// FieldLabels 字段中文名：捕获组名 → 中文含义。AI 识别或用户修改后保存，
	// 工作台的「中文 · 字段名」前置标签直接从这里取，不再只靠内置字典。
	FieldLabels map[string]string `json:"field_labels"`
	Hits        int64             `json:"hits"`
	LastHit   *time.Time        `json:"last_hit"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// EffectivePattern 解析期真正用的正则：用户改写过的优先，否则用默认口径。
// 规则库页面的「试跑」与解析引擎都走它，保证「看到的即生效的」。
func (r *ParseRule) EffectivePattern() string {
	if r == nil {
		return ""
	}
	if s := strings.TrimSpace(r.PatternOverride); s != "" {
		return s
	}
	return r.Pattern
}

// ParseRuleSeed 内置规则的种子结构。
type ParseRuleSeed struct {
	Key      string
	Name     string
	Vendor   string
	Device   string
	Model    string
	Tags     []string
	Category string
	Severity string
	Risk     int
	Event    string
	Keyword  string // 只用于运行时预筛，不落库
	Pattern  string
	Note     string
	Sample   string
	// SummaryTpl 摘要模板（{字段} 占位），写入 summary_override 作为这条规则的默认摘要；
	// 用户改过摘要（edited=TRUE）后升级不再覆盖。
	SummaryTpl string
	Priority   int
	// SecEnabled 只用于内置规则首次插入：安全日志类型默认开启安全风险判断。
	// ON CONFLICT 时不会覆盖，避免冲掉用户在页面上手调过的开关。
	SecEnabled bool
}

// 标签在库里存成逗号分隔的单个 TEXT 列：标签集合很小、只用于展示和筛选，
// 不值得为它引入数组类型和一套扫描代码。空集合要写成 ""，不能是 NULL。
func joinTags(tags []string) string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, ",")
}

func splitTags(s string) []string {
	out := make([]string, 0, 2)
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

const parseRuleSelect = `
	SELECT id, key, name, vendor, device, os_name, os_version, model, tags, category, severity, risk, log_level, sec_level, sec_enabled, event, pattern, pattern_override, summary_override, edited, note, sample,
	       builtin, code_driven, enabled, priority, COALESCE(source_ids, '[]'::jsonb), COALESCE(field_map, '{}'::jsonb),
	       COALESCE(decide_rules, '[]'::jsonb), COALESCE(field_formats, '{}'::jsonb), COALESCE(field_labels, '{}'::jsonb), COALESCE(host_ids, '[]'::jsonb),
	       hits, last_hit, created_at, updated_at
	FROM parse_rules`

func scanParseRule(row interface{ Scan(...any) error }) (*ParseRule, error) {
	var r ParseRule
	var src []byte
	var fm []byte
	var dr []byte
	var ff []byte
	var fl []byte
	var hids []byte
	var tags string
	err := row.Scan(&r.ID, &r.Key, &r.Name, &r.Vendor, &r.Device, &r.OSName, &r.OSVersion, &r.Model, &tags,
		&r.Category, &r.Severity, &r.Risk, &r.LogLevel, &r.SecLevel, &r.SecEnabled, &r.Event, &r.Pattern, &r.PatternOverride, &r.SummaryOverride, &r.Edited, &r.Note, &r.Sample, &r.Builtin, &r.CodeDriven, &r.Enabled,
		&r.Priority, &src, &fm, &dr, &ff, &fl, &hids, &r.Hits, &r.LastHit, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.Tags = splitTags(tags)
	if len(src) > 0 {
		_ = json.Unmarshal(src, &r.SourceIDs)
	}
	if len(fm) > 0 {
		_ = json.Unmarshal(fm, &r.FieldMap)
	}
	if len(dr) > 0 {
		_ = json.Unmarshal(dr, &r.DecideRules)
	}
	if len(ff) > 0 {
		_ = json.Unmarshal(ff, &r.FieldFormats)
	}
	if len(fl) > 0 {
		_ = json.Unmarshal(fl, &r.FieldLabels)
	}
	if len(hids) > 0 {
		_ = json.Unmarshal(hids, &r.HostIDs)
	}
	return &r, nil
}

// SeedParseRules 把内置规则写入数据库。
// 只更新内容字段，不动 enabled —— 用户禁用过的规则升级后不该自己打开；
// 也不动 risk —— 内置规则没带等级，页面上手调过的等级不能被模板覆盖。
func (s *Store) SeedParseRules(ctx context.Context, seeds []ParseRuleSeed) (int, error) {
	n := 0
	for _, r := range seeds {
		_, err := s.Pool.Exec(ctx, `
			INSERT INTO parse_rules(key, name, vendor, device, model, tags, category, severity, risk, event, pattern, note, sample, builtin, code_driven, priority, sec_enabled, summary_override)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,TRUE,FALSE,$14,$15,$16)
			ON CONFLICT(key) DO UPDATE SET
				pattern = EXCLUDED.pattern,
				sample = EXCLUDED.sample,
				summary_override = CASE WHEN parse_rules.edited THEN parse_rules.summary_override ELSE EXCLUDED.summary_override END,
				name = CASE WHEN parse_rules.edited THEN parse_rules.name ELSE EXCLUDED.name END,
				vendor = CASE WHEN parse_rules.edited THEN parse_rules.vendor ELSE EXCLUDED.vendor END,
				device = CASE WHEN parse_rules.edited THEN parse_rules.device ELSE EXCLUDED.device END,
				model = CASE WHEN parse_rules.edited THEN parse_rules.model ELSE EXCLUDED.model END,
				tags = CASE WHEN parse_rules.edited THEN parse_rules.tags ELSE EXCLUDED.tags END,
				category = CASE WHEN parse_rules.edited THEN parse_rules.category ELSE EXCLUDED.category END,
				severity = CASE WHEN parse_rules.edited THEN parse_rules.severity ELSE EXCLUDED.severity END,
				event = CASE WHEN parse_rules.edited THEN parse_rules.event ELSE EXCLUDED.event END,
				note = CASE WHEN parse_rules.edited THEN parse_rules.note ELSE EXCLUDED.note END,
				priority = CASE WHEN parse_rules.edited THEN parse_rules.priority ELSE EXCLUDED.priority END,
				updated_at = now()`,
			r.Key, r.Name, r.Vendor, r.Device, r.Model, joinTags(r.Tags), r.Category, r.Severity, r.Risk,
			r.Event, r.Pattern, r.Note, r.Sample, r.Priority, r.SecEnabled, r.SummaryTpl)
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// SeedInternalRules 把「程序代码里实现的内置解析器」登记进规则库。
//
// 这些解析器以前只活在代码里，日志详情里只能说一句「程序内置、搜不到也改不了」。
// 现在它们是规则库里完整的条目：名称、厂商/系统/型号、正则、字段映射、摘要模板、
// 归类、等级、标签全都能改，改完立即生效（正则改写走 pattern_override）。
//
// 升级策略（关键）：
//   - pattern / note / sample 永远跟随代码刷新 —— 它们是「默认口径」，
//     用户改写的正则另存 pattern_override，恢复默认时要用到最新的一份。
//   - edited = FALSE 的行（没人动过）连 name/vendor/device/model/category/
//     severity/tags/event 一起刷新：内置规则改口径要能跟着升级走，
//     否则「代码改了、库里还是旧值」会再次出现（v1.7.11 踩过）。
//   - edited = TRUE 的行只刷默认正则与样例，其余一律保留用户的选择。
func (s *Store) SeedInternalRules(ctx context.Context, seeds []ParseRuleSeed) (int, error) {
	n := 0
	for _, r := range seeds {
		_, err := s.Pool.Exec(ctx, `
			INSERT INTO parse_rules(key, name, vendor, device, model, tags, category, severity, risk, event, pattern, note, sample, builtin, code_driven, priority, sec_enabled)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,TRUE,TRUE,$14,$15)
			ON CONFLICT(key) DO UPDATE SET
				pattern = EXCLUDED.pattern,
				sample = EXCLUDED.sample,
				note = CASE WHEN parse_rules.edited THEN parse_rules.note ELSE EXCLUDED.note END,
				name = CASE WHEN parse_rules.edited THEN parse_rules.name ELSE EXCLUDED.name END,
				vendor = CASE WHEN parse_rules.edited THEN parse_rules.vendor ELSE EXCLUDED.vendor END,
				device = CASE WHEN parse_rules.edited THEN parse_rules.device ELSE EXCLUDED.device END,
				model = CASE WHEN parse_rules.edited THEN parse_rules.model ELSE EXCLUDED.model END,
				category = CASE WHEN parse_rules.edited THEN parse_rules.category ELSE EXCLUDED.category END,
				severity = CASE WHEN parse_rules.edited THEN parse_rules.severity ELSE EXCLUDED.severity END,
				tags = CASE WHEN parse_rules.edited THEN parse_rules.tags ELSE EXCLUDED.tags END,
				event = CASE WHEN parse_rules.edited THEN parse_rules.event ELSE EXCLUDED.event END,
				sec_enabled = CASE WHEN parse_rules.edited THEN parse_rules.sec_enabled ELSE EXCLUDED.sec_enabled END,
				code_driven = TRUE,
				updated_at = now()`,
			r.Key, r.Name, r.Vendor, r.Device, r.Model, joinTags(r.Tags), r.Category, r.Severity, r.Risk,
			r.Event, r.Pattern, r.Note, r.Sample, r.Priority, r.SecEnabled)
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ListParseRules 返回全量规则（按优先级），供页面与解析引擎加载。
func (s *Store) ListParseRules(ctx context.Context) ([]*ParseRule, error) {
	rows, err := s.Pool.Query(ctx, parseRuleSelect+` ORDER BY priority, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ParseRule{}
	for rows.Next() {
		r, err := scanParseRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EnabledParseRules 只取启用的规则，用于装载解析引擎。
func (s *Store) EnabledParseRules(ctx context.Context) ([]*ParseRule, error) {
	rows, err := s.Pool.Query(ctx, parseRuleSelect+` WHERE enabled ORDER BY priority, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ParseRule{}
	for rows.Next() {
		r, err := scanParseRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetParseRule(ctx context.Context, id int64) (*ParseRule, error) {
	return scanParseRule(s.Pool.QueryRow(ctx, parseRuleSelect+` WHERE id = $1`, id))
}

// CreateParseRule 新增自定义规则，key 用时间戳生成，避免与内置冲突。
func (s *Store) CreateParseRule(ctx context.Context, r *ParseRule) (*ParseRule, error) {
	key := r.Key
	if key == "" {
		key = "custom." + time.Now().Format("20060102150405.000000")
	}
	src, _ := json.Marshal(r.SourceIDs)
	if r.SourceIDs == nil {
		src = []byte("[]")
	}
	fm, _ := json.Marshal(r.FieldMap)
	if len(fm) == 0 {
		fm = []byte("{}")
	}
	dr, _ := json.Marshal(r.DecideRules)
	if len(dr) == 0 {
		dr = []byte("[]")
	}
	ff, _ := json.Marshal(r.FieldFormats)
	if len(ff) == 0 {
		ff = []byte("{}")
	}
	fl, _ := json.Marshal(r.FieldLabels)
	if len(fl) == 0 {
		fl = []byte("{}")
	}
	hids, _ := json.Marshal(r.HostIDs)
	if len(hids) == 0 {
		hids = []byte("[]")
	}
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO parse_rules(key, name, vendor, device, model, os_name, os_version, tags, category, severity, risk, log_level, sec_level, sec_enabled, event, pattern, pattern_override, summary_override, note, sample, builtin, code_driven, priority, source_ids, field_map, decide_rules, field_formats, field_labels, host_ids)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,FALSE,FALSE,$21,$22::jsonb,$23::jsonb,$24::jsonb,$25::jsonb,$26::jsonb,$27::jsonb)
		RETURNING id, key, name, vendor, device, os_name, os_version, model, tags, category, severity, risk, log_level, sec_level, sec_enabled, event, pattern, pattern_override, summary_override, edited, note, sample,
		          builtin, code_driven, enabled, priority, COALESCE(source_ids, '[]'::jsonb), COALESCE(field_map, '{}'::jsonb),
		          COALESCE(decide_rules, '[]'::jsonb), COALESCE(field_formats, '{}'::jsonb), COALESCE(field_labels, '{}'::jsonb), COALESCE(host_ids, '[]'::jsonb),
		          hits, last_hit, created_at, updated_at`,
		key, r.Name, r.Vendor, r.Device, r.Model, r.OSName, r.OSVersion, joinTags(r.Tags), r.Category, r.Severity, r.Risk,
		r.LogLevel, r.SecLevel, r.SecEnabled, r.Event, r.Pattern, r.PatternOverride, r.SummaryOverride,
		r.Note, r.Sample, r.Priority, src, fm, dr, ff, fl, hids)
	return scanParseRule(row)
}

// UpdateParseRule 更新规则；内置规则允许改 pattern/分类/启用状态（用户可能需要适配固件差异）。
func (s *Store) UpdateParseRule(ctx context.Context, r *ParseRule) error {
	src, _ := json.Marshal(r.SourceIDs)
	if r.SourceIDs == nil {
		src = []byte("[]")
	}
	fm, _ := json.Marshal(r.FieldMap)
	if len(fm) == 0 {
		fm = []byte("{}")
	}
	dr, _ := json.Marshal(r.DecideRules)
	if len(dr) == 0 {
		dr = []byte("[]")
	}
	ff, _ := json.Marshal(r.FieldFormats)
	if len(ff) == 0 {
		ff = []byte("{}")
	}
	fl, _ := json.Marshal(r.FieldLabels)
	if len(fl) == 0 {
		fl = []byte("{}")
	}
	hids, _ := json.Marshal(r.HostIDs)
	if len(hids) == 0 {
		hids = []byte("[]")
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE parse_rules SET name=$2, vendor=$3, device=$4, model=$5, tags=$6, category=$7, severity=$8,
			risk=$9, log_level=$10, sec_level=$11, sec_enabled=$12, event=$13, pattern=$14, note=$15,
			sample = CASE WHEN $16 = '' THEN sample ELSE $16 END,
			priority=$17, enabled=$18, source_ids=$19::jsonb, field_map=$20::jsonb,
			pattern_override=$21, summary_override=$22, decide_rules=$23::jsonb, field_formats=$24::jsonb,
			field_labels=$25::jsonb, host_ids=$26::jsonb, os_name=$27, os_version=$28,
			edited=TRUE, updated_at=now()
		WHERE id=$1`,
		r.ID, r.Name, r.Vendor, r.Device, r.Model, joinTags(r.Tags), r.Category, r.Severity, r.Risk,
		r.LogLevel, r.SecLevel, r.SecEnabled, r.Event, r.Pattern, r.Note, r.Sample, r.Priority, r.Enabled, src, fm,
		r.PatternOverride, r.SummaryOverride, dr, ff, fl, hids, r.OSName, r.OSVersion)
	return err
}

func (s *Store) SetParseRuleEnabled(ctx context.Context, id int64, on bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE parse_rules SET enabled=$2, updated_at=now() WHERE id=$1`, id, on)
	return err
}

// DeleteParseRule 只允许删自定义规则，内置规则留着（可禁用）。
func (s *Store) DeleteParseRule(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM parse_rules WHERE id=$1 AND NOT builtin`, id)
	return err
}

// FlushParseRuleHits 把内存里的命中计数写回库，并记录最后命中时间。
func (s *Store) FlushParseRuleHits(ctx context.Context, hits map[int64]int64) error {
	if len(hits) == 0 {
		return nil
	}
	b := &batchBuilder{}
	for id, n := range hits {
		b.add(`UPDATE parse_rules SET hits = hits + $2, last_hit = now() WHERE id = $1`, id, n)
	}
	return s.execBatch(ctx, b)
}

// ParseRuleStats 页面顶部的统计。
type ParseRuleStats struct {
	Total    int `json:"total"`
	Builtin  int `json:"builtin"`
	Custom   int `json:"custom"`
	Enabled  int `json:"enabled"`
	Disabled int `json:"disabled"`
	// CodeDriven 是 Builtin 的子集：由程序代码实现、在规则库里只调参数的那些。
	CodeDriven int `json:"code_driven"`
}

func (s *Store) ParseRuleStats(ctx context.Context) (*ParseRuleStats, error) {
	st := &ParseRuleStats{}
	err := s.Pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE builtin), count(*) FILTER (WHERE NOT builtin),
		       count(*) FILTER (WHERE enabled), count(*) FILTER (WHERE NOT enabled),
		       count(*) FILTER (WHERE code_driven)
		FROM parse_rules`).Scan(&st.Total, &st.Builtin, &st.Custom, &st.Enabled, &st.Disabled, &st.CodeDriven)
	return st, err
}
