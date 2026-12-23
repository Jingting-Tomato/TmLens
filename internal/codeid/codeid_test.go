package codeid

import (
	"strings"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	ts := time.Date(2026, 12, 6, 10, 30, 0, 0, time.Local)
	ids := []int64{1, 9, 35, 36, 41, 112282, 987654321, 1850000000123456789}
	for _, id := range ids {
		for _, p := range []string{PrefixLog, PrefixAlert, PrefixEvent} {
			code := Format(p, id, ts)
			gotP, gotID, ok := Parse(code, false)
			if !ok || gotP != p || gotID != id {
				t.Fatalf("Parse(%s) = %s,%d,%v 期望 %s,%d", code, gotP, gotID, ok, p, id)
			}
		}
	}
}

func TestLocalRoundTrip(t *testing.T) {
	ts := time.Date(2026, 12, 6, 23, 59, 0, 0, time.Local)
	for _, seq := range []int64{1, 7, 1234, 999999} {
		id := LocalID(ts, seq)
		code := FormatLocal(PrefixLog, id, ts)
		want := "LOG-20261206-" + formatSeq(seq)
		if code != want {
			t.Fatalf("本地主键编号 = %s，期望 %s", code, want)
		}
		if gotP, gotID, ok := Parse(code, true); !ok || gotP != PrefixLog || gotID != id {
			t.Fatalf("Parse(%s) = %d,%v 期望 %d", code, gotID, ok, id)
		}
	}
}

func TestDateFormat(t *testing.T) {
	ts := time.Date(2026, 3, 7, 8, 0, 0, 0, time.Local)
	if got := Format(PrefixAlert, 4, ts); got != "ALT-20260307-A000000004" {
		t.Fatalf("告警号 = %s", got)
	}
	// 跨时区也要按本地日期展示，避免同一批日志出现两天
	ts2 := time.Date(2026, 3, 7, 23, 30, 0, 0, time.UTC)
	code := Format(PrefixEvent, 9, ts2)
	if !strings.HasPrefix(code, "EVT-2026030") {
		t.Fatalf("事件号日期异常：%s", code)
	}
}

func TestPadding(t *testing.T) {
	ts := time.Date(2026, 12, 6, 10, 0, 0, 0, time.Local)
	if got := Format(PrefixLog, 1, ts); got != "LOG-20261206-A000000001" {
		t.Fatalf("短编号应为 A + 9 位余数，得到 %s", got)
	}
	// 每天前 10 亿条在 A 段；满了自动进 B 段，宽度不变
	if got := Format(PrefixLog, 1200000000, ts); got != "LOG-20261206-B200000000" {
		t.Fatalf("跨段编号 = %s，期望 LOG-20261206-B200000000", got)
	}
	// 序号段宽度恒定，不会因为条数变多把表格列撑开
	for _, id := range []int64{1, 999999999, 1000000000, 2176782336} {
		if n := len(formatSeq(id)); n != seqRest+1 {
			t.Fatalf("序号 %d 宽度 %d，期望 %d", id, n, seqRest+1)
		}
	}
	// 超出 26 段（雪花主键）退回纯数字，不截断
	if got := Format(PrefixLog, 1850000000123456789, ts); !strings.HasSuffix(got, "1850000000123456789") {
		t.Fatalf("超长编号被截断：%s", got)
	}
}

func TestParseVariants(t *testing.T) {
	good := []string{"LOG-20261206-A000000017", "log-20261206-123",
		"  LOG#20261206-B200000000 ", "LOG-20261206-0000000017",
		"ALT-20261206-0000000004", "EVT-20261206-0000000010", "LOG-20261206-1811263349283749283",
		"LOG-0003K9", "ALT-00002J"}
	for _, s := range good {
		if _, id, ok := Parse(s, false); !ok || id <= 0 {
			t.Fatalf("Parse(%q) 应当成功", s)
		}
	}
	bad := []string{"", "LOG-", "LOG-XXXX!", "abc", "LOG-0", "LOG-20261206-", "LOG-2026-000123",
		"LOG-20261206-A", "LOG-20261206-A1234567890"}
	for _, s := range bad {
		if _, _, ok := Parse(s, true); ok {
			t.Fatalf("Parse(%q) 应当失败", s)
		}
	}
}

func TestFormatInvalid(t *testing.T) {
	if Format(PrefixLog, 0, time.Now()) != "" || Format("", 1, time.Now()) != "" {
		t.Fatal("非法输入应返回空串")
	}
}
