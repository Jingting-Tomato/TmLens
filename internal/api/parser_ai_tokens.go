package api

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 本地正则生成：把日志里"长得像字段"的片段逐个找出来，按位置拼成一条
// 只认这一类日志、又能抽出结构化字段的正则。比整行一个 message Captures 有用得多。
//
// 做法：扫描原文，收集若干 token（时间、IP、端口、key=value、引号串、用户名…），
// 每个 token 记录起止位置、字段名、正则体和中文含义。按位置排序、去重叠后，
// 把 token 之间的原文转义成字面量，token 处换成 (?P<字段>正则体)。

type aiToken struct {
	start, end int
	field      string
	re         string
	label      string
	priority   int // 越大越优先（重叠时保留它）
}

var (
	reISOTime  = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	reSysTime  = regexp.MustCompile(`\b[A-Z][a-z]{2}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2}\b`)
	reIPv4Tok  = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	reKV       = regexp.MustCompile(`\b([A-Za-z][A-Za-z0-9_.-]{1,24})[=:]\s*("[^"]*"|'[^']*'|[^\s,;"']+)`)
	reQuoted   = regexp.MustCompile(`"[^"]{1,80}"|'[^']{1,80}'`)
	reWord     = regexp.MustCompile(`[A-Za-z0-9_./@-]{2,64}`)
	rePriTok   = regexp.MustCompile(`^<\d{1,3}>`)
	reHostTok  = regexp.MustCompile(`(?i)\b(?:from|src|source|client)\b\s*[:=]?\s*`)
	reDstTok   = regexp.MustCompile(`(?i)\b(?:to|dst|dest|destination|server)\b\s*[:=]?\s*`)
	reUserTok  = regexp.MustCompile(`(?i)\b(?:user|username|account|for)\b\s*[:=]?\s*`)
	rePortTok  = regexp.MustCompile(`(?i)\bport\b\s*[:=]?\s*`)
	// fallbackWords 逐段猜字段用：日期、时刻、方括号等级、程序名[PID]、主机名样式。
	reDateOnly = regexp.MustCompile(`^\d{4}[/-]\d{1,2}[/-]\d{1,2}$`)
	reTimeOnly = regexp.MustCompile(`^\d{1,2}:\d{2}:\d{2}(?:\.\d+)?$`)
	reLevelBr  = regexp.MustCompile(`^\[[A-Za-z]+\]$`)
	reAppPid   = regexp.MustCompile(`^[A-Za-z0-9_.-]+\[\d+\]:?$`)
	reHostLike = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{1,30}$`)
)

var aiFieldLabels = map[string]string{
	"pri": "优先级", "ts": "时间", "hostname": "主机名", "app": "程序名", "pid": "进程号",
	"src_ip": "源地址", "dst_ip": "目的地址", "src_port": "源端口", "dst_port": "目的端口",
	"user": "用户", "action": "动作", "status": "状态", "result": "结果", "reason": "原因",
	"proto": "协议", "method": "方法", "path": "路径", "url": "URL", "bytes": "字节数",
	"duration": "时长", "mac": "MAC 地址", "session": "会话", "service": "服务", "tag": "标签",
	"message": "正文", "systemd": "系统服务", "name": "名称", "unit": "服务单元",
	"comm": "命令", "label": "标签", "uid": "用户编号", "gid": "组编号",
}

// aiGenerateTokens 依据一行日志生成 token 列表与正则。
func aiGenerateTokens(line string) (pattern string, fields map[string]string, timeFmt string) {
	fields = map[string]string{}
	candidates := []aiToken{}

	add := func(start, end int, field, re, label string, priority int) {
		if start < 0 || end <= start || field == "" {
			return
		}
		candidates = append(candidates, aiToken{start, end, field, re, label, priority})
	}

	// syslog PRI
	if m := rePriTok.FindStringIndex(line); m != nil {
		add(m[0]+1, m[1]-1, "pri", `\d{1,3}`, aiFieldLabels["pri"], 90)
	}

	// 时间：优先 ISO，其次 syslog 短时间
	if m := reISOTime.FindStringIndex(line); m != nil {
		add(m[0], m[1], "ts", `\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`, aiFieldLabels["ts"], 95)
		raw := line[m[0]:m[1]]
		if strings.Contains(raw, "T") && (strings.HasSuffix(raw, "Z") || strings.Contains(raw, "+") || strings.Contains(raw, "-")) {
			timeFmt = "RFC3339"
		} else {
			timeFmt = "2006-01-02 15:04:05"
		}
	} else if m := reSysTime.FindStringIndex(line); m != nil {
		add(m[0], m[1], "ts", `[A-Z][a-z]{2}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2}`, aiFieldLabels["ts"], 95)
		timeFmt = "Jan 2 15:04:05"
	}

	// key=value 对（优先级高，避免被单词切碎）
	for _, loc := range reKV.FindAllStringSubmatchIndex(line, -1) {
		key := strings.ToLower(line[loc[2]:loc[3]])
		valStart, valEnd := loc[4], loc[5]
		val := line[valStart:valEnd]
		field := aiStdField(key)
		// 正则体：引号串保留引号，裸值用非空白
		body := `[^\s,;"']+`
		if strings.HasPrefix(val, `"`) || strings.HasPrefix(val, `'`) {
			q := val[:1]
			body = q + `[^` + q + `]{1,80}` + q
		}
		add(valStart, valEnd, field, body, aiFieldLabels[field], 80)
	}

	// IP 地址：看前文关键词判断源/目的
	for _, loc := range reIPv4Tok.FindAllStringIndex(line, -1) {
		prefix := ""
		if loc[0] >= 40 {
			prefix = line[loc[0]-40 : loc[0]]
		} else {
			prefix = line[:loc[0]]
		}
		field := "src_ip"
		if reDstTok.MatchString(prefix) {
			field = "dst_ip"
		}
		add(loc[0], loc[1], field, `\d{1,3}(?:\.\d{1,3}){3}`, aiFieldLabels[field], 85)
	}

	// 紧跟 port 的数字
	for _, loc := range rePortTok.FindAllStringIndex(line, -1) {
		rest := line[loc[1]:]
		m := reWord.FindStringIndex(rest)
		if m == nil || m[0] != 0 {
			continue
		}
		start, end := loc[1], loc[1]+m[1]
		if !allDigits(rest[:m[1]]) {
			continue
		}
		prefix := line[:loc[0]]
		field := "src_port"
		if reDstTok.MatchString(prefix) {
			field = "dst_port"
		}
		add(start, end, field, `\d{1,5}`, aiFieldLabels[field], 84)
	}

	// 紧跟 user/for 的用户名：只取紧跟的第一个单词，且排除常见 stopword
	for _, tok := range []*regexp.Regexp{reUserTok} {
		for _, loc := range tok.FindAllStringIndex(line, -1) {
			rest := line[loc[1]:]
			m := reWord.FindStringIndex(rest)
			if m == nil || m[0] != 0 {
				continue
			}
			word := rest[:m[1]]
			if aiStopword(word) {
				continue
			}
			add(loc[1], loc[1]+m[1], "user", `[A-Za-z0-9_./@-]{2,64}`, aiFieldLabels["user"], 83)
		}
	}

	// 引号串：把关键内容抓出来（避开已被 key=value 覆盖的）
	for _, loc := range reQuoted.FindAllStringIndex(line, -1) {
		if overlaps(candidates, loc[0], loc[1]) {
			continue
		}
		val := line[loc[0]:loc[1]]
		body := val[:1] + `[^` + val[:1] + `]{1,80}` + val[:1]
		add(loc[0], loc[1], "message", body, aiFieldLabels["message"], 60)
	}

	// 去重（同位置保留优先级高的）并按位置排序
	chosen := pickTokens(candidates)
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].start < chosen[j].start })

	// 命中数太少时，退化为按空白切词。每段按内容猜语义字段名，
	// 不再生成 part1/part2 这种看不出含义的名字。
	if len(chosen) < 2 {
		chosen = fallbackWords(line)
	}

	// 频名去重：同名第二个往后加 _2
	used := map[string]int{}
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, t := range chosen {
		if t.start < last {
			continue
		}
		b.WriteString(regexp.QuoteMeta(line[last:t.start]))
		used[t.field]++
		name := t.field
		if used[t.field] > 1 {
			name = fmt.Sprintf("%s_%d", t.field, used[t.field])
		}
		b.WriteString("(?P<" + name + ">" + t.re + ")")
		fields[name] = t.label
		last = t.end
	}
	if last < len(line) {
		b.WriteString(regexp.QuoteMeta(line[last:]))
	}
	b.WriteString("$")
	return b.String(), fields, timeFmt
}

func aiStdField(key string) string {
	k := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
	switch k {
	case "ip", "ipaddr", "ip_address", "client_ip", "source_ip", "srcip":
		return "src_ip"
	case "dstip", "destination_ip", "dest_ip":
		return "dst_ip"
	case "port", "srcport", "source_port":
		return "src_port"
	case "dstport", "destination_port":
		return "dst_port"
	case "user", "username", "account", "uid":
		return "user"
	case "hostname", "host":
		return "hostname"
	case "prog", "program", "process":
		return "app"
	case "pid":
		return "pid"
	case "status", "code", "http_status":
		return "status"
	case "method":
		return "method"
	case "path", "uri":
		return "path"
	case "bytes", "size":
		return "bytes"
	case "duration", "elapsed", "time_taken":
		return "duration"
	case "protocol", "proto":
		return "proto"
	case "mac", "macaddr":
		return "mac"
	case "result", "action":
		return k
	default:
		return k
	}
}

func aiStopword(w string) bool {
	switch strings.ToLower(w) {
	case "the", "and", "from", "to", "for", "with", "port", "user", "invalid", "failed", "success":
		return true
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func overlaps(tokens []aiToken, start, end int) bool {
	for _, t := range tokens {
		if t.start < end && start < t.end {
			return true
		}
	}
	return false
}

func pickTokens(in []aiToken) []aiToken {
	sort.Slice(in, func(i, j int) bool {
		if in[i].start != in[j].start {
			return in[i].start < in[j].start
		}
		return in[i].priority > in[j].priority
	})
	out := []aiToken{}
	lastEnd := -1
	for _, t := range in {
		if t.start < lastEnd {
			continue
		}
		out = append(out, t)
		lastEnd = t.end
	}
	return out
}

// fallbackWords 原文太短/无结构时，按空白切成几段抓出来，避免只有一个 message。
// 每段按内容猜一个语义字段名（时间/日期/时刻/等级/程序名/主机名/正文），
// 实在认不出来才叫 fieldN —— 不再用 partN + "片段N" 这种用户看不懂的名字。
func fallbackWords(line string) []aiToken {
	out := []aiToken{}
	re := regexp.MustCompile(`\S+`)
	for _, loc := range re.FindAllStringIndex(line, -1) {
		if len(out) >= 6 {
			break
		}
		w := line[loc[0]:loc[1]]
		if len(w) < 2 {
			continue
		}
		field, label := guessFallbackField(w, len(out)+1)
		out = append(out, aiToken{loc[0], loc[1], field, `\S+`, label, 10})
	}
	return out
}

// guessFallbackField 根据一段原文的内容猜字段名和中文名。
func guessFallbackField(w string, idx int) (field, label string) {
	switch {
	case reISOTime.MatchString(w):
		return "ts", "时间"
	case reDateOnly.MatchString(w):
		return "date", "日期"
	case reTimeOnly.MatchString(w):
		return "time", "时刻"
	case reLevelBr.MatchString(w):
		return "severity", "等级"
	case reAppPid.MatchString(w):
		return "app", "程序名"
	case reIPv4Tok.MatchString(w):
		return "src_ip", "源地址"
	case reHostLike.MatchString(w) && !allDigits(w):
		return "hostname", "主机名"
	default:
		return fmt.Sprintf("field%d", idx), "字段" + fmt.Sprint(idx)
	}
}
