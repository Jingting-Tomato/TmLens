package store

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 统一的日志条件匹配：告警规则（alert_rules.target）和事件订阅
// （event_subscriptions.conditions）共用同一套键，保证「订阅条件」在两处语义一致。
//
// 支持的键（缺失/空值一律表示不限）：
//
//	event        string 或 []string   归一化事件名（基于事件定制）
//	category     string 或 []string
//	severity     string 或 []string
//	source       string                含子串即可
//	keyword      string 或 []string    对消息/摘要/原文做模糊匹配
//	host_ip      string                资产 IP（精确；支持逗号分隔多个）
//	hostname     string                资产名称（精确；支持逗号分隔多个）
//	src_ip       string                日志字段里的源 IP（精确/逗号分隔）
//	risk_min     number                日志等级下限（含）
//	risk_max     number                日志等级上限（含）
//	window_s     number                只匹配最近 N 秒内产生的日志（防回放老数据）
//	fields       []{key,op,value}      基于日志 JSON 字段的条件，见 matchFieldConditions
//	extract      []{pattern,source}    先用正则的命名捕获组从原文识别字段，再做字段条件匹配
//
// fields 的操作符：eq / ne / contains / not_contains / gt / gte / lt / lte / regex / exists / not_exists。
// 一条日志必须满足全部字段条件（AND）；同一字段可写多条实现区间。
func MatchLogConditions(cond map[string]interface{}, e *LogEntry) bool {
	if len(cond) == 0 || e == nil {
		return len(cond) == 0
	}
	// extract 用命名组 (?P<name>...) 从消息/原文里识别字段；只在本次匹配的副本上写入，
	// 不污染原始 LogEntry（同一条日志可能被多条规则依次匹配）。
	if ex := cond["extract"]; ex != nil {
		if got := extractConditionFields(ex, e); len(got) > 0 {
			cp := *e
			merged := make(map[string]interface{}, len(e.Fields)+len(got))
			for k, v := range e.Fields { merged[k] = v }
			for k, v := range got { merged[k] = v }
			cp.Fields = merged
			e = &cp
		}
	}
	if !oneOfCond(cond["event"], e.Event) {
		return false
	}
	if !oneOfCond(cond["category"], e.Category) {
		return false
	}
	if !oneOfCond(cond["severity"], e.Severity) {
		return false
	}
	if v, ok := cond["source"].(string); ok && v != "" &&
		!strings.Contains(strings.ToLower(e.Source), strings.ToLower(v)) {
		return false
	}
	if kws := condStrings(cond["keyword"]); len(kws) > 0 {
		blob := strings.ToLower(e.Message + " " + e.Summary + " " + e.Event + " " + e.Raw)
		hit := false
		for _, k := range kws {
			if k != "" && strings.Contains(blob, strings.ToLower(k)) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	if !oneOfCond(cond["host_ip"], e.HostIP) {
		return false
	}
	if !oneOfCond(cond["hostname"], e.Hostname) {
		return false
	}
	if v, ok := cond["src_ip"].(string); ok && v != "" {
		got, _ := e.Fields["src_ip"].(string)
		if !inList(v, got) {
			return false
		}
	}
	if v, ok := condNum(cond["risk_min"]); ok && e.Risk < v {
		return false
	}
	if v, ok := condNum(cond["risk_max"]); ok && e.Risk > v {
		return false
	}
	if v, ok := condNum(cond["window_s"]); ok && v > 0 && !e.TS.IsZero() {
		if time.Since(e.TS) > time.Duration(v)*time.Second || e.TS.After(time.Now().Add(time.Minute)) {
			return false
		}
	}
	if !matchFieldConditions(cond["fields"], e) {
		return false
	}
	return true
}

// ExtractLogFields 是 extractConditionFields 的公开入口：引擎把识别出来的字段
// 一并写进事件/告警的证据，方便在详情里看到正则抽出的值。
func ExtractLogFields(cond map[string]interface{}, e *LogEntry) map[string]interface{} {
	if cond == nil || e == nil { return map[string]interface{}{} }
	return extractConditionFields(cond["extract"], e)
}

// extractConditionFields 用一组正则的命名捕获组从日志正文里识别字段。
// 每条规则形如 {"pattern":"...(?P<user>\\S+)...","source":"message|raw|summary|all"}；
// source 缺省 message。命中后命名组写进返回 map，供后续 fields 条件使用，也能进详情证据。
func extractConditionFields(v interface{}, e *LogEntry) map[string]interface{} {
	out := map[string]interface{}{}
	var items []interface{}
	switch x := v.(type) {
	case []interface{}:
		items = x
	case map[string]interface{}:
		items = []interface{}{x}
	default:
		return out
	}
	for _, raw := range items {
		m, ok := raw.(map[string]interface{})
		if !ok { continue }
		pattern, _ := m["pattern"].(string)
		if pattern == "" { continue }
		re, err := regexp.Compile(pattern)
		if err != nil { continue }
		src, _ := m["source"].(string)
		text := ""
		switch src {
		case "raw":
			text = e.Raw
		case "summary":
			text = e.Summary
		case "all":
			text = e.Raw + "\n" + e.Message + "\n" + e.Summary
		default:
			text = e.Message
		}
		if text == "" { continue }
		names := re.SubexpNames()
		matches := re.FindStringSubmatch(text)
		if len(matches) == 0 { continue }
		for i, name := range names {
			if i == 0 || name == "" || i >= len(matches) || matches[i] == "" { continue }
			out[name] = matches[i]
		}
	}
	return out
}

// condStrings 把 string / []string / []interface{} / 逗号串统一成列表。
func condStrings(v interface{}) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		parts := strings.Split(x, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(x))
		for _, p := range x {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	case []interface{}:
		out := make([]string, 0, len(x))
		for _, i := range x {
			if s, ok := i.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	return nil
}

func oneOfCond(v interface{}, val string) bool {
	list := condStrings(v)
	if len(list) == 0 {
		return true
	}
	for _, x := range list {
		if strings.EqualFold(x, val) {
			return true
		}
	}
	return false
}

func inList(list, val string) bool {
	for _, x := range condStrings(list) {
		if strings.EqualFold(x, val) {
			return true
		}
	}
	return false
}

func condNum(v interface{}) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case float32:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	}
	return 0, false
}

// matchFieldConditions 逐条判断基于 JSON 字段的条件。
// fields 形如 [{"key":"cpu_pct","op":"gte","value":"90"}, ...]。
func matchFieldConditions(v interface{}, e *LogEntry) bool {
	items, ok := v.([]interface{})
	if !ok || len(items) == 0 {
		// 兼容旧的单字段写法 {key,value}
		if m, ok := v.(map[string]interface{}); ok {
			key, _ := m["key"].(string)
			if key == "" {
				return true
			}
			return matchOneField(key, "eq", m["value"], e)
		}
		return true
	}
	for _, raw := range items {
		m, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		key, _ := m["key"].(string)
		if key == "" {
			continue
		}
		op, _ := m["op"].(string)
		if op == "" {
			op = "eq"
		}
		if !matchOneField(key, op, m["value"], e) {
			return false
		}
	}
	return true
}

func matchOneField(key, op string, want interface{}, e *LogEntry) bool {
	got, exists := e.Fields[key]
	// 也允许匹配顶层标准字段（hostname/host_ip/event/category/severity/risk/source）
	switch key {
	case "hostname":
		got, exists = e.Hostname, true
	case "host_ip":
		got, exists = e.HostIP, true
	case "event":
		got, exists = e.Event, true
	case "category":
		got, exists = e.Category, true
	case "severity":
		got, exists = e.Severity, true
	case "source":
		got, exists = e.Source, true
	case "risk":
		got, exists = e.Risk, true
	case "message":
		got, exists = e.Message, true
	case "summary":
		got, exists = e.Summary, true
	}
	gs := toCondString(got)
	ws := toCondString(want)
	switch strings.ToLower(op) {
	case "exists":
		return exists && gs != ""
	case "not_exists":
		return !exists || gs == ""
	case "eq":
		return exists && strings.EqualFold(gs, ws)
	case "ne":
		return !exists || !strings.EqualFold(gs, ws)
	case "contains":
		return exists && strings.Contains(strings.ToLower(gs), strings.ToLower(ws))
	case "not_contains":
		return !exists || !strings.Contains(strings.ToLower(gs), strings.ToLower(ws))
	case "gt", "gte", "lt", "lte":
		gn, ge := strconv.ParseFloat(gs, 64)
		wn, we := strconv.ParseFloat(ws, 64)
		if ge != nil || we != nil {
			return false
		}
		switch strings.ToLower(op) {
		case "gt":
			return gn > wn
		case "gte":
			return gn >= wn
		case "lt":
			return gn < wn
		default:
			return gn <= wn
		}
	case "regex":
		if !exists || ws == "" {
			return false
		}
		re, err := regexp.Compile(ws)
		return err == nil && re.MatchString(gs)
	}
	return false
}

func toCondString(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		return strconv.FormatBool(x)
	default:
		b, _ := json.Marshal(v)
		return strings.TrimSpace(strings.ReplaceAll(string(b), "\n", " "))
	}
}
