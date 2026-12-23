package logparse

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
)

// Charset 是一个可选的报文编码。
// 为什么需要它：国产防火墙/交换机/老版本 rsyslog 默认用 GBK 发中文，
// 平台按 UTF-8 解析会把「管理员登录」变成一串问号或乱码，
// 事后检索、告警关键词全都对不上——必须在解析前按设备声明的编码解码。
type Charset struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Note  string `json:"note"`
}

// Charsets 是界面上编码下拉框的数据源。
var Charsets = []Charset{
	{Key: "utf-8", Label: "UTF-8", Note: "默认，绝大多数 Linux 设备"},
	{Key: "gbk", Label: "GBK", Note: "国产网络设备、老版 Windows 常见"},
	{Key: "gb18030", Label: "GB18030", Note: "GBK 的超集，兼容生僻字"},
	{Key: "big5", Label: "Big5", Note: "中国台湾地区设备常用"},
	{Key: "latin1", Label: "ISO-8859-1", Note: "部分欧美设备与老系统"},
	{Key: "utf-16le", Label: "UTF-16LE", Note: "Windows 事件导出、部分 Agent"},
	{Key: "utf-16be", Label: "UTF-16BE", Note: "少数 Java 应用上报"},
}

var encodings = map[string]encoding.Encoding{
	"gbk":      simplifiedchinese.GBK,
	"gb18030":  simplifiedchinese.GB18030,
	"big5":     traditionalchinese.Big5,
	"latin1":   charmap.ISO8859_1,
	"utf-16le": unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM),
	"utf-16be": unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM),
}

// NormalizeCharset 把各种写法收敛成内部 key，未知值一律按 UTF-8 处理。
// 接受 GB2312、cp936、UTF8、utf_8 这类常见别名——用户不该为拼写差异买单。
func NormalizeCharset(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	v = strings.ReplaceAll(v, "_", "-")
	switch v {
	case "", "utf-8", "utf8", "utf":
		return "utf-8"
	case "gbk", "cp936", "ms936", "windows-936":
		return "gbk"
	case "gb2312", "gb-2312", "gb18030", "gb-18030":
		// GB2312 是 GBK 的子集，用 GBK 解不会坏；GB18030 直接归一
		if strings.HasPrefix(v, "gb1") {
			return "gb18030"
		}
		return "gbk"
	case "big5", "big-5", "cp950":
		return "big5"
	case "latin1", "latin-1", "iso-8859-1", "iso8859-1":
		return "latin1"
	case "utf-16", "utf16", "utf-16le", "utf16le":
		return "utf-16le"
	case "utf-16be", "utf16be":
		return "utf-16be"
	}
	return "utf-8"
}

// CharsetAvailable 判断某个 key 是否在内置清单里（用于接口校验）。
func CharsetAvailable(key string) bool {
	key = NormalizeCharset(key)
	if key == "utf-8" {
		return true
	}
	_, ok := encodings[key]
	return ok
}

// DecodeBytes 按编码把报文转成 UTF-8。
//
// 两个刻意的设计：
//  1. UTF-8 直接原样返回，不做无谓的拷贝；
//  2. 声明了非 UTF-8 编码但内容本身就是合法 UTF-8 时，保持原样。
//     设备改配置后经常忘了通知，或者同一台机器上 rsyslog 与应用用不同编码，
//     盲转反而会把本来正确的中文转成乱码。GBK 的双字节汉字几乎不可能
//     凑成合法 UTF-8 序列，所以这个判断在实践中很可靠。
//
// 转换失败时返回原文与 false，调用方应照常入库——审计宁可留下乱码，
// 也不能因为编码猜错把整条日志丢掉。
func DecodeBytes(b []byte, charset string) ([]byte, bool) {
	cs := NormalizeCharset(charset)
	if cs == "utf-8" || len(b) == 0 {
		return b, true
	}
	if utf8.Valid(b) {
		return b, true
	}
	enc, ok := encodings[cs]
	if !ok {
		return b, false
	}
	out, err := enc.NewDecoder().Bytes(b)
	if err != nil {
		return b, false
	}
	// 转换后仍是非法 UTF-8，说明猜错了，宁可留原文
	if !utf8.Valid(out) {
		return b, false
	}
	return out, true
}

// DecodeString 是 DecodeBytes 的字符串版本。
func DecodeString(s, charset string) (string, bool) {
	cs := NormalizeCharset(charset)
	if cs == "utf-8" {
		return s, true
	}
	out, ok := DecodeBytes([]byte(s), cs)
	if !ok || bytes.Equal(out, []byte(s)) {
		return s, ok
	}
	return string(out), true
}
