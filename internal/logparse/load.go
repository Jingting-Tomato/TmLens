package logparse

import (
	"regexp"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// Load 把数据库里的规则编译进内存快照，返回生效条数与编译失败的规则。
// 一条坏正则不应该拖垮整张规则库，所以逐条编译、收集错误继续。
//
// 传入的应该是全量规则（含停用的）：code_driven 条目要连停用的一起装载，
// 否则「查不到这条」和「这条被停用了」分不开——前者放行，后者必须跳过。
func Load(rules []*store.ParseRule) (int, []string) {
	out := make([]*Rule, 0, len(rules))
	internal := make([]*store.ParseRule, 0, len(rules))
	overrides := make([]*Rule, 0, 8)
	var bad []string
	for _, r := range rules {
		if r == nil {
			continue
		}
		// 程序代码里实现的解析器：库里的 pattern 是默认口径，只在用户改写后生效。
		// 改写过的（pattern_override 非空）编译成「优先规则」，解析期先跑它。
		if r.CodeDriven {
			internal = append(internal, r)
			if !r.Enabled || strings.TrimSpace(r.PatternOverride) == "" {
				continue
			}
			re, err := regexp.Compile(r.PatternOverride)
			if err != nil {
				bad = append(bad, r.Key+"（改写正则·"+r.Name+"）: "+err.Error())
				continue
			}
			dr, dre := compileDecideRules(r.DecideRules)
			overrides = append(overrides, &Rule{
				ID: r.ID, Key: r.Key, Name: r.Name, Event: r.Event,
				Category: r.Category, Severity: r.Severity, Risk: r.Risk,
				LogLevel: r.LogLevel, SecEnabled: r.SecEnabled, Tags: r.Tags,
				FieldMap: r.FieldMap, SummaryTpl: r.SummaryOverride,
				HostIDs: r.HostIDs, DecideRules: dr, DecideRE: dre, FieldFormats: r.FieldFormats,
				RE: re, Names: re.SubexpNames(),
			})
			continue
		}
		if !r.Enabled || r.Pattern == "" {
			continue
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			bad = append(bad, r.Key+"（"+r.Name+"）: "+err.Error())
			continue
		}
		dr, dre := compileDecideRules(r.DecideRules)
		out = append(out, &Rule{
			ID:         r.ID,
			Key:        r.Key,
			Name:       r.Name,
			Event:      r.Event,
			Category:   r.Category,
			Severity:   r.Severity,
			Risk:       r.Risk,
			LogLevel:   r.LogLevel,
			SecLevel:   r.SecLevel,
			SecEnabled: r.SecEnabled,
			Tags:       r.Tags,
			Keyword:    BuiltinKeyword(r.Key),
			SourceIDs:  r.SourceIDs,
			HostIDs:    r.HostIDs,
			FieldMap:   r.FieldMap,
			SummaryTpl: r.SummaryOverride,
			DecideRules: dr, DecideRE: dre, FieldFormats: r.FieldFormats,
			RE:         re,
		})
	}
	SetInternalRules(InternalRulesFromStore(internal))
	SetLibrary(out)
	SetOverrides(overrides)
	return len(out) + len(overrides), bad
}

// TestHit 试跑结果：命中的规则与提取到的字段。
type TestHit struct {
	RuleKey  string   `json:"rule_key"`
	RuleName string   `json:"rule_name"`
	Vendor   string   `json:"vendor"`
	Model    string   `json:"model"`
	Tags     []string `json:"tags"`
	Event    string   `json:"event"`
	Category string   `json:"category"`
	Severity string   `json:"severity"`
	// Fields 是归一后的标准字段；RawFields 保留捕获组原名；FieldMap 记录
	// 「标准字段 → 原始字段」，让试跑界面能直接看到映射前后。
	Fields    map[string]string `json:"fields"`
	RawFields map[string]string `json:"raw_fields"`
	FieldMap  map[string]string `json:"field_map"`
}

// Test 用未启用的规则也能试跑 —— 页面上的「试跑」按钮就是让人在启用前
// 确认这条正则到底命中什么，所以这里绕开 enabled 过滤，只按优先级顺序尝试。
//
// code_driven 条目也参与试跑：它们登记的正则正是代码里的匹配口径，
// 让人能在规则库里直接看到「这条内置解析到底命中哪些日志」。
func Test(rules []*store.ParseRule, msg string, sourceID ...int64) ([]TestHit, []string) {
	out := []TestHit{}
	var bad []string
	for _, r := range rules {
		if r == nil {
			continue
		}
		pattern := r.EffectivePattern()
		if pattern == "" {
			continue
		}
		// 试跑指定了日志源时，只列出对该源生效的规则。
		if len(sourceID) > 0 && len(r.SourceIDs) > 0 {
			ok := false
			for _, id := range r.SourceIDs {
				if id == sourceID[0] {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			bad = append(bad, r.Key+": "+err.Error())
			continue
		}
		m := re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		names := re.SubexpNames()
		fields := map[string]string{}
		raw := map[string]string{}
		applied := map[string]string{}
		for i, name := range names {
			if i == 0 || i >= len(m) || name == "" || m[i] == "" {
				continue
			}
			target := ResolveFieldKey(name, r.FieldMap)
			if ruleFieldSkip[target] {
				continue
			}
			raw[name] = m[i]
			if _, exists := fields[target]; exists {
				continue
			}
			fields[target] = m[i]
			if target != name {
				applied[target] = name
			}
		}
		out = append(out, TestHit{
			RuleKey: r.Key, RuleName: r.Name, Vendor: r.Vendor, Model: r.Model, Tags: r.Tags,
			Event: r.Event, Category: r.Category, Severity: r.Severity,
			Fields: fields, RawFields: raw, FieldMap: applied,
		})
		if len(out) >= 5 {
			break
		}
	}
	return out, bad
}
