package logparse

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// DecideRawField 是判定条件的特殊对象：不读归一后的字段，直接读整条原始日志。
// 这样「按原文正则判断」不用先把原文塞进 fields，也不会把内部字段写进日志详情。
const DecideRawField = "__raw__"

// matchDecide 一条判定分支的所有条件都满足才算命中（AND）。空条件视为命中，
// 用来兜底「前面特例都没中」的默认结论。
func matchDecide(d store.DecideRule, res []*regexp.Regexp, fields map[string]interface{}, raw string) bool {
	if len(d.When) == 0 {
		return true
	}
	for i, c := range d.When {
		var re *regexp.Regexp
		if i < len(res) {
			re = res[i]
		}
		if !condMatch(c, re, fields, raw) {
			return false
		}
	}
	return true
}

// applyFieldFormats 按用户选的样式规范化字段值。时间字段支持 Go 布局与常见的
// strftime 写法（%Y-%m-%d %H:%M:%S），解析不出来就保留原值，绝不改写坏数据。
func applyFieldFormats(fields map[string]interface{}, formats map[string]string) {
	for key, layout := range formats {
		v, ok := fields[key]
		if !ok || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			continue
		}
		layout = strings.TrimSpace(layout)
		if layout == "" {
			continue
		}
		// 工作台下拉里写的是 RFC3339 这个名字，Go 的 time.Parse 要的是真实布局，
		// 否则解析失败后会把字段值改成字面量 "RFC3339"。
		// 输出默认不带时区：解析仍兼容带 Z / +08:00 的原文，但归一化后统一去掉时区后缀，
		// 与工作台预览一致（用户口径：时间默认不带时区）。
		noZone := false
		if strings.EqualFold(layout, "RFC3339") {
			layout = time.RFC3339
			noZone = true
		}
		// strftime 风格转成 Go 布局
		goLayout := layout
		if strings.Contains(goLayout, "%") {
			goLayout = strings.NewReplacer(
				"%Y", "2006", "%m", "01", "%d", "02",
				"%H", "15", "%M", "04", "%S", "05", "%f", "000",
			).Replace(goLayout)
		}
		parsed := time.Time{}
		found := false
		for _, l := range []string{
			goLayout,
			"2006-01-02 15:04:05", "2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05",
			"2006/01/02 15:04:05", "Jan 2 15:04:05", "02/Jan/2006:15:04:05 -0700",
			time.RFC3339, time.RFC1123,
		} {
			if t, err := time.Parse(l, s); err == nil {
				parsed, found = t, true
				break
			}
		}
		if found {
			if noZone {
				fields[key] = parsed.Format("2006-01-02T15:04:05")
			} else {
				fields[key] = parsed.Format(goLayout)
			}
		}
	}
}

// compileDecideRules 把规则上的判定条件预编译成 Rule 可直接用的快照。
// re 操作符的正则在装载期编译一次，解析期不再反复编译；坏正则跳过该条件。
func compileDecideRules(in []store.DecideRule) ([]store.DecideRule, [][]*regexp.Regexp) {
	if len(in) == 0 {
		return nil, nil
	}
	rules := make([]store.DecideRule, 0, len(in))
	compiled := make([][]*regexp.Regexp, 0, len(in))
	for _, d := range in {
		res := make([]*regexp.Regexp, len(d.When))
		for i, c := range d.When {
			if strings.EqualFold(c.Op, "re") {
				if re, err := regexp.Compile(c.Value); err == nil {
					res[i] = re
				}
			}
		}
		rules = append(rules, d)
		compiled = append(compiled, res)
	}
	return rules, compiled
}

// condMatch 判断一条条件是否成立。fields 是归一后的标准字段集合；
// field = __raw__ 时直接拿整行原文判断（支持正则/包含/开头/结尾）。
func condMatch(c store.DecideCond, re *regexp.Regexp, fields map[string]interface{}, rawLine string) bool {
	field := strings.TrimSpace(c.Field)
	if field == DecideRawField || strings.EqualFold(field, "raw") || strings.EqualFold(field, "_raw") {
		val := strings.TrimSpace(rawLine)
		op := strings.ToLower(strings.TrimSpace(c.Op))
		want := c.Value
		switch op {
		case "has":
			return val != ""
		case "eq":
			return val != "" && strings.EqualFold(val, strings.TrimSpace(want))
		case "ne":
			return !strings.EqualFold(val, strings.TrimSpace(want))
		case "contains":
			return strings.Contains(strings.ToLower(val), strings.ToLower(want))
		case "prefix":
			return strings.HasPrefix(strings.ToLower(val), strings.ToLower(want))
		case "suffix":
			return strings.HasSuffix(strings.ToLower(val), strings.ToLower(want))
		case "re":
			return re != nil && re.MatchString(rawLine)
		default:
			return false
		}
	}
	raw, exists := fields[field]
	val := ""
	switch v := raw.(type) {
	case string:
		val = v
	case nil:
	default:
		val = strconv.FormatFloat(toFloat64(v), 'f', -1, 64)
	}
	op := strings.ToLower(strings.TrimSpace(c.Op))
	want := c.Value
	switch op {
	case "has":
		return exists && strings.TrimSpace(val) != ""
	case "eq":
		return exists && strings.EqualFold(strings.TrimSpace(val), strings.TrimSpace(want))
	case "ne":
		return !exists || !strings.EqualFold(strings.TrimSpace(val), strings.TrimSpace(want))
	case "contains":
		return exists && strings.Contains(strings.ToLower(val), strings.ToLower(want))
	case "prefix":
		return exists && strings.HasPrefix(strings.ToLower(val), strings.ToLower(want))
	case "suffix":
		return exists && strings.HasSuffix(strings.ToLower(val), strings.ToLower(want))
	case "re":
		return re != nil && re.MatchString(val)
	default:
		return false
	}
}

func toFloat64(v interface{}) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}
