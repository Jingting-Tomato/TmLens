// Package cli 收拢 tmlens / tmagent 两个命令行共用的终端输出工具：
// 中英文混排按显示列宽对齐、颜色跟随终端自适应、容量与时间格式化。
//
// 这两个命令都要求「一条命令就能看清状态」，所以输出以对齐的分行表格为主，
// 不用 box 边框（粘贴到工单、聊天窗口里也整齐）。
package cli

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
)

// colorOn：非终端（管道、日志收集）时不输出颜色码，避免 tmlens status > a.txt
// 里出现一堆 \x1b。NO_COLOR 也遵循通用约定。
var colorOn = func() bool {
	if os.Getenv("NO_COLOR") != "" || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	st, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}()

func paint(code, s string) string {
	if !colorOn || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// 语义色：正常绿、异常红、提醒黄、次要灰、标题加粗。
func OK(s string) string     { return paint("32", s) }
func Bad(s string) string    { return paint("31", s) }
func Warn(s string) string   { return paint("33", s) }
// Dim 用 256 色中灰：ANSI 90 在黑底终端上过暗，菜单说明几乎看不见；
// 245 在黑底和白底终端都能保持可读。
func Dim(s string) string    { return paint("38;5;245", s) }
func Strong(s string) string { return paint("1", s) }

// isWide 判断字符在等宽终端里占 2 列（中日韩文字与全角标点）。
func isWide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // 韩文字母
		r >= 0x2E80 && r <= 0xA4CF, // 中日韩部首、假名、汉字
		r >= 0xAC00 && r <= 0xD7A3, // 韩文音节
		r >= 0xF900 && r <= 0xFAFF, // 兼容汉字
		r >= 0xFE30 && r <= 0xFE6F, // 兼容标点
		r >= 0xFF00 && r <= 0xFF60, // 全角字符
		r >= 0xFFE0 && r <= 0xFFE6:
		return true
	}
	return false
}

// Width 计算字符串的显示列宽；组合字符与零宽空格按 0 列处理。
func Width(s string) int {
	w := 0
	for _, r := range s {
		switch {
		case r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff':
		case unicode.Is(unicode.Mn, r):
		case isWide(r):
			w += 2
		default:
			w++
		}
	}
	return w
}

// Pad 右补空格到 w 列；已超宽原样返回（宁可不齐也不截断内容）。
func Pad(s string, w int) string {
	if d := w - Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// Header 打印标题行 + 分隔线，例如「TmLens 服务端  v1.3.5」。
func Header(title, sub string) {
	line := Strong(title)
	if sub != "" {
		line += "  " + Dim(sub)
	}
	fmt.Println(line)
	fmt.Println(Dim(strings.Repeat("─", 52)))
}

// Line 打印「标签 值」，标签统一 12 列，保证多行对齐。
func Line(label, value string) {
	fmt.Printf("  %s%s\n", Pad(label, 12), value)
}

// Sub 打印与「标签 值」值列对齐的续行，用于路径列表、阈值说明这类多行内容。
func Sub(s string) { fmt.Println("  " + strings.Repeat(" ", 12) + s) }

// Note 打印缩进的次要说明。
func Note(s string) {
	fmt.Println("  " + Dim(s))
}

// Blank 空行，用于分隔功能块。
func Blank() { fmt.Println() }

// Bullet 状态圆点：正常绿实心，异常红空心。
func Bullet(healthy bool) string {
	if healthy {
		return OK("●")
	}
	return Bad("○")
}

// Cell 表格单元格；Tone 决定颜色，取值 ok / bad / warn / dim。
type Cell struct {
	Text string
	Tone string
}

// C 创建一个普通单元格。
func C(text string) Cell { return Cell{Text: text} }

// T 创建一个带色调的单元格。
func T(text, tone string) Cell { return Cell{Text: text, Tone: tone} }

// Table 简易等宽表格：按显示列宽对齐，首行为灰色表头。
type Table struct {
	Head []string
	Rows [][]Cell
}

// Add 追加一行。
func (t *Table) Add(cells ...Cell) { t.Rows = append(t.Rows, cells) }

// Print 输出表格，行首缩进两格。
func (t *Table) Print() {
	if len(t.Head) == 0 {
		return
	}
	widths := make([]int, len(t.Head))
	for i, h := range t.Head {
		widths[i] = Width(h)
	}
	for _, row := range t.Rows {
		for i, c := range row {
			if i < len(widths) && Width(c.Text) > widths[i] {
				widths[i] = Width(c.Text)
			}
		}
	}
	head := make([]string, len(t.Head))
	for i, h := range t.Head {
		head[i] = Dim(Pad(h, widths[i]))
	}
	fmt.Println("  " + strings.Join(head, "  "))
	for _, row := range t.Rows {
		out := make([]string, 0, len(row))
		for i, c := range row {
			w := 0
			if i < len(widths) {
				w = widths[i]
			}
			padded := Pad(c.Text, w)
			switch c.Tone {
			case "ok":
				padded = OK(padded)
			case "bad":
				padded = Bad(padded)
			case "warn":
				padded = Warn(padded)
			case "dim":
				padded = Dim(padded)
			}
			out = append(out, padded)
		}
		fmt.Println(strings.TrimRight("  "+strings.Join(out, "  "), " "))
	}
}

// Bytes 把字节数转成带单位的可读文本（保留 1 位小数）。
func Bytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	v := float64(n)
	i := -1
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// Age 把时长转成「3 天 2 小时」这类中文描述。
func Age(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%d 天 %d 小时", int(d.Hours())/24, int(d.Hours())%24)
	}
}

// Ago 描述某个时间点距今多久；空值返回「从未」。
func Ago(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "从未"
	}
	return Age(time.Since(*t)) + "前"
}

// Text 输出一行普通文本。
func Text(s string) { fmt.Println(s) }

// Hint 输出命令提示行（用于「下一步可以做什么」）。
func Hint(s string) {
	fmt.Println("  " + Dim("提示  ") + s)
}
