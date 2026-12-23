// Package codeid 生成对外可见的「日志号 / 告警号 / 事件号」。
//
// 背景：库里用的是自增主键，前端表格里只显示「#12345」这类裸数字，值班同事
// 在工单、群里沟通时没法直接引用某一条记录；导出的 CSV 也没有稳定编号。
//
// 格式：前缀-日期-序号，例如 LOG-20261206-A000000017 / ALT-20261206-A000000004。
//   - 日期段取自记录时间（本地时区），一眼看出是哪天的数据；
//   - 序号段定长 10 位：一位字母 + 九位数字（A000000017），比 36 进制的
//     「0003K9」好念也好搜，三类编号长度完全一致（22 个字符）。
//
// 为什么序号要带字母：纯数字 10 位看着像「每天最多 99 亿」，其实第 11 位一出现
// 编号就变长，表格列宽、口头报号全乱。改成「字母 + 9 位」后，A 段放前 10 亿条，
// B 段放 10~20 亿条，一天 260 亿条以内宽度都不变，也一眼看出落在哪一段。
//
// 两种序号来源：
//   - 日志（ClickHouse）：主键由本进程按「日块 + 自增序号」生成，见 LocalID，
//     序号可以直接从主键里取低位，所以不需要额外存列。
//   - 告警 / 事件 / PG 日志：主键是数据库自增，直接当序号用，长度也就几万位内。
//
// 老数据（改造前写入的雪花主键）已按新规则重排过一次；若再遇到非本地主键，
// 日期用记录时间、序号用完整主键十进制兜底（会比常规编号长），等 TTL 滚完自然消失。
package codeid

import (
	"strconv"
	"strings"
	"time"
)

// 三类记录的前缀。
const (
	PrefixLog   = "LOG"
	PrefixAlert = "ALT"
	PrefixEvent = "EVT"
)

const (
	// seqPerLetter 每个字母段承载的序号跨度（10 亿）。
	// 序号段 = 字母（A 起）+ 9 位余数：A000000000 ~ A999999999 是第一段，
	// B000000000 起进入第二段，一天 260 亿条以内宽度不变。
	seqPerLetter = 1000000000

	// seqRest 是字母后面那段的位数。
	seqRest = 9

	// localBlock 本地主键的「每天容量」。主键 = 日期(YYYYMMDD) * localBlock + seq，
	// 一天 100 亿条不会溢出；seq 全局递增不按天归零，跨重启补传也不会撞号。
	localBlock = 10000000000

	// 本地主键的取值区间：2020-01-01 * 1e10 ~ 2099-12-31 * 1e10。
	// 和自增主键（十万级）、老雪花主键（1.8e18）都不重叠，一眼能分辨。
	minDayKey = 20200101
	maxDayKey = 20991231
)

// LogID 返回一条日志的对外编号，如 LOG-20261206-A000000017。
// 主键是数据库自增（PostgreSQL 后端）时用它。
func LogID(id int64, ts time.Time) string { return Format(PrefixLog, id, ts) }

// LogIDLocal 给 ClickHouse 后端用：主键由 LocalID 生成，日期和序号都能从主键里读出来，
// 不受日志时间补传、时区影响。
func LogIDLocal(id int64, ts time.Time) string { return FormatLocal(PrefixLog, id, ts) }

// AlertID 返回一条告警的对外编号，如 ALT-20261206-A000000004。
func AlertID(id int64, ts time.Time) string { return Format(PrefixAlert, id, ts) }

// EventID 返回一条事件的对外编号，如 EVT-20261206-A000000002。
func EventID(id int64, ts time.Time) string { return Format(PrefixEvent, id, ts) }

// Format 拼出「前缀-日期-序号」，日期取自 ts，序号就是主键本身。
// 适用于数据库自增主键（告警、事件、PostgreSQL 后端的日志）。
func Format(prefix string, id int64, ts time.Time) string {
	if id <= 0 || prefix == "" {
		return ""
	}
	return prefix + "-" + dayStamp(ts) + "-" + formatSeq(id)
}

// FormatLocal 给本地生成的主键用：日期与序号都从主键里拆出来。
func FormatLocal(prefix string, id int64, ts time.Time) string {
	if id <= 0 || prefix == "" {
		return ""
	}
	if day, seq, ok := splitLocal(id); ok {
		return prefix + "-" + strconv.FormatInt(day, 10) + "-" + formatSeq(seq)
	}
	// 老数据的雪花主键：日期用记录时间，序号保留完整主键。
	return prefix + "-" + dayStamp(ts) + "-" + formatSeq(id)
}

// LocalID 生成本地主键：日期(YYYYMMDD) * localBlock + seq。
// seq 由调用方维护，需保证同一进程内单调递增且跨重启续号。
func LocalID(ts time.Time, seq int64) int64 {
	if seq <= 0 {
		seq = 1
	}
	return dayKey(ts)*localBlock + seq%localBlock
}

// MinLocalID / MaxLocalID 是本地主键的取值区间，供存储层「续号」时圈定范围。
const (
	MinLocalID = minDayKey * localBlock
	MaxLocalID = maxDayKey * localBlock
)

// IsLocal 判断主键是不是本地生成的「日块 + 序号」格式。
func IsLocal(id int64) bool {
	_, _, ok := splitLocal(id)
	return ok
}

// SeqOf 返回本地主键里的序号部分；非本地主键返回 0。
// 进程重启时用它把序号续上，避免同一天出现重复编号。
func SeqOf(id int64) int64 {
	if _, seq, ok := splitLocal(id); ok {
		return seq
	}
	return 0
}

// splitLocal 判断主键是不是本地生成的「日期 + 序号」，是则拆出日期与序号。
func splitLocal(id int64) (day int64, seq int64, ok bool) {
	if id < MinLocalID || id >= MaxLocalID {
		return 0, 0, false
	}
	d := id / localBlock
	if d < minDayKey || d > maxDayKey {
		return 0, 0, false
	}
	return d, id % localBlock, true
}

// dayKey 返回 ts 所在本地日的 YYYYMMDD 整数。
func dayKey(ts time.Time) int64 {
	y, m, d := ts.In(time.Local).Date()
	return int64(y)*10000 + int64(m)*100 + int64(d)
}

// dayStamp 返回 yyyymmdd 形式的日期段。
func dayStamp(ts time.Time) string {
	if ts.IsZero() {
		return time.Now().Format("20060102")
	}
	return ts.In(time.Local).Format("20060102")
}

// formatSeq 把序号写成「字母 + 9 位数字」：17 → A000000017，12 亿 → B200000000。
//
// 超过 26 个字母段（260 亿条）时退回纯十进制，宁可变长也不能撞号；
// 老数据的雪花主键也走这条兜底分支，编号会比常规长，等 TTL 滚完自然消失。
func formatSeq(seq int64) string {
	if seq <= 0 {
		seq = 1
	}
	block := seq / seqPerLetter
	if block >= 26 {
		return strconv.FormatInt(seq, 10)
	}
	rest := strconv.FormatInt(seq%seqPerLetter, 10)
	return string(rune('A'+block)) + strings.Repeat("0", seqRest-len(rest)) + rest
}

// parseSeq 是 formatSeq 的逆运算；纯数字的老编号同样接受。
func parseSeq(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	if c := s[0]; c >= 'A' && c <= 'Z' {
		rest, err := strconv.ParseInt(s[1:], 10, 64)
		if err != nil || rest < 0 || rest >= seqPerLetter {
			return 0, false
		}
		v := int64(c-'A')*seqPerLetter + rest
		return v, v > 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// Parse 把编号解析回（类型, 主键）。大小写、前后空格都容忍，方便直接粘贴。
//
// local 表示当前后端的主键是不是 LocalID 生成的（ClickHouse 为 true）：
// 「日期-序号」这种形式在两个后端含义不同，必须由调用方指明。
//
// 支持：
//   - LOG-20261206-A000000017   本地格式，local=true 时按日期段还原日块，否则序号即主键
//   - LOG-20261206-0000000017   旧版纯数字序号，含义同上，仅少了字母段
//   - LOG-20261206-1811263349283749283  老数据，序号段就是完整主键
//   - LOG-0003K9            最早那版 36 进制编号，保留兼容
func Parse(s string, local bool) (prefix string, id int64, ok bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" {
		return "", 0, false
	}
	for _, p := range []string{PrefixLog, PrefixAlert, PrefixEvent} {
		if !strings.HasPrefix(s, p) {
			continue
		}
		rest := strings.TrimPrefix(s, p)
		rest = strings.TrimLeft(rest, "-_# ")
		if rest == "" {
			return "", 0, false
		}
		parts := strings.Split(rest, "-")
		switch len(parts) {
		case 1:
			// 老格式：整段 36 进制
			v, err := decode36(parts[0])
			if err != nil || v <= 0 {
				return "", 0, false
			}
			return p, int64(v), true
		case 2:
			day, err := strconv.Atoi(parts[0])
			if err != nil || parts[0] < "20200101" || day < 20200101 || day > 20991231 {
				return "", 0, false
			}
			seq, okSeq := parseSeq(parts[1])
			if !okSeq || seq <= 0 {
				return "", 0, false
			}
			if seq < localBlock {
				if !local {
					// 自增主键后端：序号段就是主键
					return p, seq, true
				}
				return p, int64(day)*localBlock + seq, true
			}
			// 老数据：序号段就是完整主键
			return p, seq, true
		}
		return "", 0, false
	}
	return "", 0, false
}

// encode36 把无符号整数写成 36 进制大写串（兼容最早那版编号）。
func encode36(v uint64) string {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if v == 0 {
		return "0"
	}
	var buf [13]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = alphabet[v%36]
		v /= 36
	}
	return string(buf[i:])
}

// decode36 解析 36 进制串；越界或含非法字符时返回错误，
// 避免粘贴错一位就查到一条不相干的记录。
func decode36(s string) (uint64, error) {
	var v uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		var d byte
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'A' && c <= 'Z':
			d = c - 'A' + 10
		case c >= 'a' && c <= 'z':
			d = c - 'a' + 10
		default:
			return 0, errInvalid
		}
		if v > (1<<62)/36 {
			return 0, errInvalid
		}
		v = v*36 + uint64(d)
	}
	if v == 0 {
		return 0, errInvalid
	}
	return v, nil
}

type codeErr string

func (e codeErr) Error() string { return string(e) }

const errInvalid = codeErr("非法编号")
