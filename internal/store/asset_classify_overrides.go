package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AssetClassifyOverride 是「资产规则库调整」里的一条解析编辑规则：
// 按原始日志里某个字段的取值，决定这条日志的日志类型 / 日志分析 / 日志等级，
// 并能补字段、改字段、重写摘要。
//
// 这是「一条日志是什么由它自己带来的字段决定」这条原则的落地：
// 字段值优先于规则库/关键词兜底。和等级覆盖、字段映射一样在查询时生效，
// 改一次，历史与后续日志一起变，不回填已落库的字段。
//
// 匹配条件：host_ip + scope(event/parser 的 match_key) + match_field 的取值操作符。
// 命中后按 set_* 覆盖对应属性，空/-1 表示该项不改。
type AssetClassifyOverride struct {
	ID          int64     `json:"id"`
	HostIP      string    `json:"host_ip"`
	Scope       string    `json:"scope"`
	MatchKey    string    `json:"match_key"`
	MatchField  string    `json:"match_field"`
	MatchOp     string    `json:"match_op"`
	MatchValue  string    `json:"match_value"`
	SetCategory string    `json:"set_category"`
	SetEvent    string    `json:"set_event"`
	SetRisk     int       `json:"set_risk"`
	// ExtractPattern 是从原始日志补字段的正则，命名捕获组即字段名，如 (?<src_ip>\d+\.\d+\.\d+\.\d+)。
	// 只补缺失/空值字段，不覆盖日志本身已有的字段。
	ExtractPattern string            `json:"extract_pattern,omitempty"`
	// SetFields 是强制写死的字段；值为空字符串表示把该字段删掉。
	SetFields map[string]string `json:"set_fields,omitempty"`
	// SetSummary 命中后重写中文摘要，支持 {字段名} 占位。
	SetSummary string    `json:"set_summary,omitempty"`
	Note       string    `json:"note"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const assetClassifyCols = `id, host_ip, scope, match_key, match_field, match_op, match_value,
	set_category, set_event, set_risk, extract_pattern, set_fields, set_summary,
	note, enabled, created_at, updated_at`

func normalizeMatchOp(op string) string {
	switch op {
	case "eq", "contains", "prefix", "regex", "all":
		return op
	default:
		return "eq"
	}
}

func validateClassify(in *AssetClassifyOverride) error {
	in.Scope = normalizeScope(in.Scope)
	in.MatchOp = normalizeMatchOp(in.MatchOp)
	in.MatchField = strings.TrimSpace(in.MatchField)
	in.MatchValue = strings.TrimSpace(in.MatchValue)
	in.ExtractPattern = strings.TrimSpace(in.ExtractPattern)
	in.SetSummary = strings.TrimSpace(in.SetSummary)
	// op=all 表示「该作用域内全部日志」，不需要字段和取值；其余算子必须给全。
	if normalizeMatchOp(in.MatchOp) != "all" {
		if in.MatchField == "" {
			return errors.New("匹配字段不能为空")
		}
		if in.MatchValue == "" {
			return errors.New("匹配值不能为空")
		}
	} else {
		in.MatchField = strings.TrimSpace(in.MatchField)
		in.MatchValue = ""
	}
	if in.Scope != "host" && in.MatchKey == "" {
		return errors.New("事件名 / 规则 key 不能为空")
	}
	if in.SetRisk < -1 || in.SetRisk > 7 {
		return errors.New("日志等级须在 0-7 之间，-1 表示不改")
	}
	// 抽取正则必须能编译，并且至少带一个命名捕获组——否则抽不到任何字段，
	// 用户以为配好了实际没效果。
	if in.ExtractPattern != "" {
		re, err := regexp.Compile(in.ExtractPattern)
		if err != nil {
			return errors.New("抽取正则无法编译：" + err.Error())
		}
		named := 0
		for _, name := range re.SubexpNames() {
			if name != "" {
				named++
			}
		}
		if named == 0 {
			return errors.New("抽取正则至少要有一个命名捕获组，如 (?<src_ip>\\d+\\.\\d+\\.\\d+\\.\\d+)")
		}
	}
	in.SetFields = normalizeSetFields(in.SetFields)
	if in.SetCategory == "" && in.SetEvent == "" && in.SetRisk < 0 &&
		in.SetSummary == "" && len(in.SetFields) == 0 && in.ExtractPattern == "" {
		return errors.New("至少设置一项：日志类型 / 事件归类 / 日志等级 / 字段 / 摘要")
	}
	return nil
}

// normalizeSetFields 清掉空字段名，保留「空值 = 删除该字段」的语义。
func normalizeSetFields(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		out[k] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func scanAssetClassify(row interface{ Scan(...any) error }) (*AssetClassifyOverride, error) {
	var o AssetClassifyOverride
	var setFields []byte
	err := row.Scan(&o.ID, &o.HostIP, &o.Scope, &o.MatchKey, &o.MatchField, &o.MatchOp, &o.MatchValue,
		&o.SetCategory, &o.SetEvent, &o.SetRisk, &o.ExtractPattern, &setFields, &o.SetSummary,
		&o.Note, &o.Enabled, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	o.SetFields = map[string]string{}
	_ = json.Unmarshal(setFields, &o.SetFields)
	if len(o.SetFields) == 0 {
		o.SetFields = nil
	}
	return &o, nil
}

// ListAssetClassifies 返回全部字段判定规则，按 IP、作用域排列。
func (s *Store) ListAssetClassifies(ctx context.Context) ([]*AssetClassifyOverride, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+assetClassifyCols+`
		FROM asset_classify_overrides ORDER BY host_ip, scope DESC, match_key, match_field, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AssetClassifyOverride{}
	for rows.Next() {
		o, err := scanAssetClassify(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ResolveAssetClassifies 取全部启用的规则，供查询时判定日志类型/归类/等级。
func (s *Store) ResolveAssetClassifies(ctx context.Context) ([]*AssetClassifyOverride, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+assetClassifyCols+`
		FROM asset_classify_overrides WHERE enabled ORDER BY host_ip, scope, match_key, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AssetClassifyOverride{}
	for rows.Next() {
		o, err := scanAssetClassify(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpsertAssetClassify 新增或更新（同一 IP+作用域+匹配键+字段+值 去重）。
func (s *Store) UpsertAssetClassify(ctx context.Context, in *AssetClassifyOverride) (*AssetClassifyOverride, error) {
	if err := validateClassify(in); err != nil {
		return nil, err
	}
	sf, _ := json.Marshal(in.SetFields)
	if len(in.SetFields) == 0 {
		sf = []byte("{}")
	}
	// 先按业务键更新。表上没有唯一约束（历史数据里可能已有重复行），
	// 只靠 ON CONFLICT 兜不住：同一套条件每次保存都会插一条新行，
	// 同一条日志就被多条规则反复覆盖，摘要在页面上还会叠加。
	upd := s.Pool.QueryRow(ctx, `
		UPDATE asset_classify_overrides SET match_op=$5, set_category=$7, set_event=$8, set_risk=$9,
			extract_pattern=$10, set_fields=$11::jsonb, set_summary=$12,
			note=$13, enabled=$14, updated_at=now()
		WHERE id = (SELECT id FROM asset_classify_overrides
			WHERE host_ip=$1 AND scope=$2 AND match_key=$3 AND match_field=$4 AND match_value=$6
			ORDER BY id LIMIT 1)
		RETURNING `+assetClassifyCols,
		in.HostIP, in.Scope, in.MatchKey, in.MatchField, in.MatchOp, in.MatchValue,
		in.SetCategory, in.SetEvent, in.SetRisk, in.ExtractPattern, string(sf), in.SetSummary,
		in.Note, in.Enabled)
	if o, err := scanAssetClassify(upd); err == nil {
		return o, nil
	}
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO asset_classify_overrides(host_ip, scope, match_key, match_field, match_op, match_value,
			set_category, set_event, set_risk, extract_pattern, set_fields, set_summary, note, enabled)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12,$13,$14)
		RETURNING `+assetClassifyCols,
		in.HostIP, in.Scope, in.MatchKey, in.MatchField, in.MatchOp, in.MatchValue,
		in.SetCategory, in.SetEvent, in.SetRisk, in.ExtractPattern, string(sf), in.SetSummary,
		in.Note, in.Enabled)
	return scanAssetClassify(row)
}

// UpdateAssetClassify 按 ID 改一条规则。
func (s *Store) UpdateAssetClassify(ctx context.Context, in *AssetClassifyOverride) error {
	if err := validateClassify(in); err != nil {
		return err
	}
	sf, _ := json.Marshal(in.SetFields)
	if len(in.SetFields) == 0 {
		sf = []byte("{}")
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE asset_classify_overrides SET host_ip=$2, scope=$3, match_key=$4, match_field=$5,
			match_op=$6, match_value=$7, set_category=$8, set_event=$9, set_risk=$10,
			extract_pattern=$11, set_fields=$12::jsonb, set_summary=$13,
			note=$14, enabled=$15, updated_at=now() WHERE id=$1`,
		in.ID, in.HostIP, in.Scope, in.MatchKey, in.MatchField, in.MatchOp, in.MatchValue,
		in.SetCategory, in.SetEvent, in.SetRisk, in.ExtractPattern, string(sf), in.SetSummary,
		in.Note, in.Enabled)
	return err
}

// LogAttrOverrideInput 是日志详情里「调整属性」的入参：
// 只允许改日志类型 / 事件归类 / 日志等级 / 用途标签四项，按 IP + 作用域生效。
// 日志原文与解析字段保持不变——这是查询时覆盖，不改写已落库的日志。
type LogAttrOverrideInput struct {
	HostIP   string
	Scope    string
	MatchKey string
	Category string
	Event    string
	SetRisk  int // 内部 risk 0-7（由 API 层从 Log-Level 折算）
	LogLevel int // 用户选的 Log-Level 0-7，原样留给展示（L6/L7 在 risk 里同为 7）
	Tags     []string
	Note     string
}

var validLogCategories = map[string]bool{
	"security": true, "system": true, "audit": true, "app": true,
	"network": true, "metric": true, "database": true, "unknown": true,
}

// normalizeLogTags 规范化用途标签：去空格、小写、去重，按逗号拼成 fields.tags 口径。
func normalizeLogTags(tags []string) string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		for _, part := range strings.Split(t, ",") {
			p := strings.ToLower(strings.TrimSpace(part))
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

// UpsertLogAttrOverride 保存一条「按 IP 调整日志属性」的覆盖：
// 复用 asset_classify_overrides（kind=classify, match_op=all），和编辑解析、
// 资产规则库调整共用同一张表，资产规则页里能看到也能删除。
//
// 同一 IP+作用域+匹配键的规则已存在时只合并这四项（保留原有正则抽字段 / 摘要等），
// 不再整条覆盖——避免在详情里改个标签就把之前配好的解析编辑冲掉。
func (s *Store) UpsertLogAttrOverride(ctx context.Context, in *LogAttrOverrideInput) (*AssetClassifyOverride, error) {
	hostIP := strings.TrimSpace(in.HostIP)
	if hostIP == "" {
		return nil, errors.New("这条日志没有资产 IP，无法按 IP 调整")
	}
	scope := normalizeScope(in.Scope)
	matchKey := strings.TrimSpace(in.MatchKey)
	if scope == "host" {
		matchKey = ""
	} else if matchKey == "" {
		return nil, errors.New("缺少事件名 / 规则 key")
	}
	cat := strings.TrimSpace(in.Category)
	if cat == "" || !validLogCategories[cat] {
		return nil, errors.New("日志类型无效")
	}
	if in.LogLevel < 0 || in.LogLevel > 7 || in.SetRisk < 0 || in.SetRisk > 7 {
		return nil, errors.New("日志等级须在 0-7 之间")
	}
	event := strings.TrimSpace(in.Event)
	tags := normalizeLogTags(in.Tags)
	// 用途标签固定放进 set_fields：空值表示删掉日志原有的 tags（清空标签）。
	// log_level_override 保留用户选的 0-7 原值（内部 risk 只有 8 档，L6/L7 会合并）。
	tagField := map[string]string{
		"tags":               tags,
		"log_level_override": strconv.Itoa(in.LogLevel),
	}

	var existingID int64
	var existingFieldsRaw []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT id, set_fields FROM asset_classify_overrides
		WHERE host_ip=$1 AND scope=$2 AND match_key=$3
		  AND match_op='all' AND match_field='' AND match_value=''
		ORDER BY id LIMIT 1`, hostIP, scope, matchKey).Scan(&existingID, &existingFieldsRaw)
	if err == nil {
		merged := map[string]string{}
		_ = json.Unmarshal(existingFieldsRaw, &merged)
		for k, v := range tagField {
			merged[k] = v
		}
		mb, _ := json.Marshal(merged)
		note := strings.TrimSpace(in.Note)
		if note != "" {
			row := s.Pool.QueryRow(ctx, `
				UPDATE asset_classify_overrides SET set_category=$2, set_event=$3, set_risk=$4,
					set_fields=$5::jsonb, note=$6, enabled=TRUE, updated_at=now()
				WHERE id=$1 RETURNING `+assetClassifyCols,
				existingID, cat, event, in.SetRisk, string(mb), note)
			if o, e := scanAssetClassify(row); e == nil {
				return o, nil
			}
		}
		row := s.Pool.QueryRow(ctx, `
			UPDATE asset_classify_overrides SET set_category=$2, set_event=$3, set_risk=$4,
				set_fields=$5::jsonb, enabled=TRUE, updated_at=now()
			WHERE id=$1 RETURNING `+assetClassifyCols,
			existingID, cat, event, in.SetRisk, string(mb))
		return scanAssetClassify(row)
	}
	// 没有旧规则：新建一条只包含这四项的覆盖。
	sf, _ := json.Marshal(tagField)
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO asset_classify_overrides(host_ip, scope, match_key, match_field, match_op, match_value,
			set_category, set_event, set_risk, set_fields, note, enabled)
		VALUES($1,$2,$3,'','all','',$4,$5,$6,$7::jsonb,$8,TRUE)
		RETURNING `+assetClassifyCols,
		hostIP, scope, matchKey, cat, event, in.SetRisk, string(sf), strings.TrimSpace(in.Note))
	return scanAssetClassify(row)
}

// DeleteAssetClassify 删除一条规则。
func (s *Store) DeleteAssetClassify(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM asset_classify_overrides WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// fieldValueForMatch 取字段值用于匹配：先按原名（含标准字段名），
// 再通过 fields["field_map"] 溯源找原始字段名，值统一转成字符串。
func fieldValueForMatch(fields map[string]interface{}, name string) (string, bool) {
	if v, ok := fields[name]; ok {
		return toFieldString(v), true
	}
	trace := traceFieldMap(fields)
	for std, origin := range trace {
		if std == name || origin == name {
			if v, ok := fields[std]; ok {
				return toFieldString(v), true
			}
			if v, ok := fields[origin]; ok {
				return toFieldString(v), true
			}
		}
	}
	return "", false
}

func toFieldString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

// regexpCache 避免每条日志都编译同一条正则（查询热路径）。
var classifyReCache = struct {
	mu sync.Map
}{}

// ApplyAssetClassifies 把解析编辑规则作用到一批日志上。
//
// 同一条日志可能同时命中多条规则（例如一条按资产补字段、一条按事件改等级）。
// 这里按作用域从宽到窄依次应用：host → event → parser，窄的落在后面覆盖宽的。
// 这跟「只取最窄一条」在同一个属性上等价，但允许不同属性来自不同规则——
// 否则给一台机器加完字段，再想单独改某类事件的等级就怎么也生效不了。
func ApplyAssetClassifies(items []*LogEntry, rules []*AssetClassifyOverride) {
	if len(items) == 0 || len(rules) == 0 {
		return
	}
	for _, it := range items {
		if it == nil || it.Fields == nil {
			continue
		}
		parserKey, _ := it.Fields["parser"].(string)
		type hit struct {
			rule  *AssetClassifyOverride
			rank  int
			value string
		}
		var hits []hit
		for _, o := range rules {
			// 规则留空 IP 表示对所有资产生效；日志自身没 IP 时不参与匹配。
			if o.HostIP != "" && o.HostIP != it.HostIP {
				continue
			}
			scopeName := normalizeScope(o.Scope) // 空/异常值兜底为 host
			match := false
			switch scopeName {
			case "host":
				match = true
			case "event":
				match = o.MatchKey == it.Event
			case "parser":
				match = o.MatchKey == parserKey
			}
			if !match {
				continue
			}
			// op=all：该作用域内的日志一律命中，不再看字段取值。
			// 用于「这台机器 / 这类日志整体换个类型或等级」，不必先挑一个字段当条件。
			val := "（不限字段）"
			if normalizeMatchOp(o.MatchOp) != "all" {
				v, ok := fieldValueForMatch(it.Fields, o.MatchField)
				if !ok || !matchFieldValue(v, o) {
					continue
				}
				val = v
			}
			rank := map[string]int{"host": 0, "event": 1, "parser": 2}[scopeName]
			hits = append(hits, hit{rule: o, rank: rank, value: val})
		}
		if len(hits) == 0 {
			continue
		}
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank < hits[j].rank })
		for _, h := range hits {
			applyOneClassify(it, h.rule, h.value)
		}
	}
}

// applyOneClassify 应用一条已命中的规则：补字段 → 覆盖字段 → 类型/归类/等级 → 摘要。
func applyOneClassify(it *LogEntry, o *AssetClassifyOverride, matchVal string) {
	// ① 从原文补字段：命名捕获组即字段名，只填空缺，不覆盖日志自身已识别的值。
	if o.ExtractPattern != "" {
		if re, err := compileClassifyRe(o.ExtractPattern); err == nil {
			// 规则自带的正则多按正文（去掉 syslog 头）写，手写覆盖正则可能按整行原文写：
			// 先试原文、再试正文，避免带出来的规则正则保存后匹配不上。
			var m []string
			for _, src := range []string{it.Raw, it.Message} {
				if strings.TrimSpace(src) == "" {
					continue
				}
				if mm := re.FindStringSubmatch(src); mm != nil {
					m = mm
					break
				}
			}
			if m != nil {
				for i, name := range re.SubexpNames() {
					if name == "" || i >= len(m) || strings.TrimSpace(m[i]) == "" {
						continue
					}
					if cur, ok := it.Fields[name]; !ok || strings.TrimSpace(toFieldString(cur)) == "" {
						it.Fields[name] = m[i]
					}
				}
			}
		}
	}
	// ② 强制写死的字段；值为空表示删掉（比如设备填了 0.0.0.0 这种占位地址）。
	for k, v := range o.SetFields {
		if strings.TrimSpace(v) == "" {
			delete(it.Fields, k)
			continue
		}
		it.Fields[k] = v
	}
	// ③ 类型 / 归类 / 等级
	if o.SetCategory != "" {
		it.Category = o.SetCategory
	}
	if o.SetEvent != "" {
		// 记下改写前的事件名：日志详情里再次调整时仍要按原事件匹配，
		// 不能拿覆盖后的新事件当条件（否则只认得出被改过名的日志）。
		if it.Event != o.SetEvent {
			if _, exists := it.Fields["event_original"]; !exists {
				it.Fields["event_original"] = it.Event
			}
		}
		it.Event = o.SetEvent
	}
	if o.SetRisk >= 0 {
		if _, exists := it.Fields["risk_original"]; !exists {
			it.Fields["risk_original"] = it.Risk
		}
		it.Fields["risk_override"] = true
		it.Risk = o.SetRisk
	}
	// ④ 摘要模板
	if o.SetSummary != "" {
		it.Summary = renderSummaryTemplate(o.SetSummary, it.Fields)
		// 自定义摘要按用户模板给的口径展示，前端不再补「源地址/源端口」标签
		it.Fields["summary_custom"] = true
	}
	// ⑤ 记录判定依据，详情里能解释「这条日志为什么被判成这个类型」
	cond := "（范围内全部日志）"
	if normalizeMatchOp(o.MatchOp) != "all" {
		cond = o.MatchField + "=" + matchVal + " " + o.MatchOp + ":" + o.MatchValue
	}
	trace := "解析编辑 · " + cond
	if prev, ok := it.Fields["classify_rule"].(string); ok && prev != "" {
		trace = prev + "；" + trace
	}
	it.Fields["classify_rule"] = trace
	if o.ID > 0 {
		it.Fields["classify_rule_id"] = o.ID
	}
}

var summaryPlaceholderRe = regexp.MustCompile(`\{([A-Za-z0-9_.]+)\}`)
var summaryMultiSepRe = regexp.MustCompile(`[，,、]\s*(?:[，,、]\s*)+`)

// renderSummaryTemplate 用字段值填 {字段名} 占位。
// 占位取不到值时整段留空，再把连续的分隔符并掉，避免出现「协议：，源地址：」这种空档。
func renderSummaryTemplate(tpl string, fields map[string]interface{}) string {
	out := summaryPlaceholderRe.ReplaceAllStringFunc(tpl, func(s string) string {
		name := s[1 : len(s)-1]
		if v, ok := fieldValueForMatch(fields, name); ok {
			return v
		}
		return ""
	})
	out = summaryMultiSepRe.ReplaceAllString(out, "，")
	out = strings.ReplaceAll(out, "：，", "：")
	out = strings.ReplaceAll(out, "：,", "：")
	out = strings.Trim(out, " ，,、；;")
	return out
}

func matchFieldValue(v string, o *AssetClassifyOverride) bool {
	switch normalizeMatchOp(o.MatchOp) {
	case "contains":
		return strings.Contains(strings.ToLower(v), strings.ToLower(o.MatchValue))
	case "prefix":
		return strings.HasPrefix(strings.ToLower(v), strings.ToLower(o.MatchValue))
	case "regex":
		re, err := compileClassifyRe(o.MatchValue)
		return err == nil && re.MatchString(v)
	default:
		return strings.EqualFold(v, o.MatchValue)
	}
}

func compileClassifyRe(expr string) (*regexp.Regexp, error) {
	if v, ok := classifyReCache.mu.Load(expr); ok {
		return v.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	classifyReCache.mu.Store(expr, re)
	return re, nil
}
