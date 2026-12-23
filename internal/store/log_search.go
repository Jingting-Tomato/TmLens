package store

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// SearchKind 区分「包含 / 正则 / JSON 字段」三种检索写法。
// 界面上只有一个搜索框，靠前缀把写法分开，避免再多一排输入框。
type SearchKind int

const (
	SearchText  SearchKind = iota // 普通包含匹配
	SearchRegex                   // /pattern/flags 或 re:pattern
	SearchField                   // $.user:jingting / fields.user:jingting / user:jingting
)

// SearchExpr 是解析后的检索条件。Text/Value 在正则模式下是「原始正则正文」，
// Flags 单独保存，方便 ClickHouse（内联 (?i)）和 PostgreSQL（~* / 无 i）各自拼接。
type SearchExpr struct {
	Valid     bool
	Kind      SearchKind
	Text      string
	Field     []string
	Value     string
	ValueKind SearchKind
	Flags     string
}

// 只有这些「一眼就知道是字段名」的 key 才允许裸写 user:xxx。
// 其余字段请用 $.key / fields.key / @key 显式前缀，避免把 http://x、14:30:00
// 这类正文误判成字段查询。
var bareLogFields = map[string]bool{
	"user": true, "username": true, "src_ip": true, "dst_ip": true,
	"src_port": true, "dst_port": true, "session": true, "session_id": true,
	"status": true, "service": true, "task": true, "command": true, "cmd": true,
	"proc": true, "pid": true, "port": true, "file": true, "url": true,
	"result": true, "group": true, "reason": true, "duration": true,
	"action": true, "event": true, "category": true, "tags": true,
	"parser": true, "parser_rule": true, "nat_src_ip": true, "nat_dst_ip": true,
	"level": true, "message": true, "summary": true, "raw": true,
}

// ParseSearchExpr 解析日志检索框的内容。allowField=false 时（独立「内容」过滤）
// 只识别文本/正则，不把 `a:b` 当字段查询。
func ParseSearchExpr(input string, allowField bool) (SearchExpr, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return SearchExpr{}, nil
	}
	if allowField {
		if field, val, ok := splitFieldQuery(s); ok {
			path, err := parseFieldPath(field)
			if err != nil {
				return SearchExpr{}, err
			}
			expr := SearchExpr{Valid: true, Kind: SearchField, Field: path}
			expr.Value, expr.ValueKind, expr.Flags, err = parseSearchValue(val)
			if err != nil {
				return SearchExpr{}, fmt.Errorf("字段 %s：%w", field, err)
			}
			return expr, nil
		}
	}
	expr := SearchExpr{Valid: true}
	var err error
	expr.Text, expr.Kind, expr.Flags, err = parseSearchValue(s)
	if err != nil {
		return SearchExpr{}, err
	}
	return expr, nil
}

func splitFieldQuery(s string) (field, value string, ok bool) {
	// 正则整体（/a:b/）和 URL（http://x）不拆字段。
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "re:") {
		return "", "", false
	}
	i := strings.IndexAny(s, ":=")
	if i <= 0 || i == len(s)-1 {
		return "", "", false
	}
	field = strings.TrimSpace(s[:i])
	value = strings.TrimSpace(s[i+1:])
	if field == "" || value == "" {
		return "", "", false
	}
	explicit := strings.HasPrefix(field, "$") || strings.HasPrefix(field, "@") ||
		strings.HasPrefix(field, "fields.") || strings.HasPrefix(field, "json.")
	if !explicit {
		if strings.HasPrefix(value, "//") || !bareLogFields[field] {
			return "", "", false
		}
	}
	return field, value, true
}

func parseFieldPath(field string) ([]string, error) {
	field = strings.TrimSpace(field)
	field = strings.TrimPrefix(field, "$")
	field = strings.TrimPrefix(field, "@")
	field = strings.TrimPrefix(field, ".")
	field = strings.TrimPrefix(field, "fields.")
	field = strings.TrimPrefix(field, "json.")
	parts := strings.Split(field, ".")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("字段名不能为空")
		}
		for _, r := range p {
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
				return nil, fmt.Errorf("字段名「%s」含不支持的字符", p)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func parseSearchValue(s string) (text string, kind SearchKind, flags string, err error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "/") {
		// 最后一个未逃逸的 / 作为结束符；后面只接受 imsU 这些 RE2 标志。
		end := -1
		for i := len(s) - 1; i > 0; i-- {
			if s[i] == '/' {
				back := 0
				for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
					back++
				}
				if back%2 == 0 {
					end = i
					break
				}
			}
		}
		if end > 1 {
			f := s[end+1:]
			if validFlags(f) {
				pat := s[1:end]
				if e := checkRegex(pat, f); e != nil {
					return "", SearchText, "", e
				}
				return pat, SearchRegex, f, nil
			}
		}
	}
	if strings.HasPrefix(s, "re:") {
		pat := strings.TrimSpace(strings.TrimPrefix(s, "re:"))
		if pat == "" {
			return "", SearchText, "", fmt.Errorf("正则不能为空")
		}
		if e := checkRegex(pat, ""); e != nil {
			return "", SearchText, "", e
		}
		return pat, SearchRegex, "", nil
	}
	return s, SearchText, "", nil
}

func validFlags(f string) bool {
	for _, r := range f {
		if !strings.ContainsRune("imsU", r) {
			return false
		}
	}
	return true
}

func checkRegex(pattern, flags string) error {
	if flags == "" {
		_, err := regexp.Compile(pattern)
		return err
	}
	_, err := regexp.Compile("(?" + flags + ")" + pattern)
	return err
}

// CHRegexPattern 把「原始正则 + 标志」拼成 ClickHouse match() 能用的 RE2 表达式。
func CHRegexPattern(raw, flags string) string {
	if flags == "" {
		return raw
	}
	return "(?" + flags + ")" + raw
}

// PGRegexFlags 只保留 PostgreSQL 支持的 ig CASE 标志；m/s 由正文行为决定，
// 界面上即使写了也只影响 ClickHouse，避免 PG 后端直接报错。
func PGRegexFlags(flags string) string {
	if strings.Contains(flags, "i") {
		return "i"
	}
	return ""
}
