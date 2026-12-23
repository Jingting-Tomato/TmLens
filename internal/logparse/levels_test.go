package logparse

import (
	"regexp"
	"testing"
)

func TestLevelMappings(t *testing.T) {
	// 用户给的四张表：Log 0-7 / Sec 0-5 / 双向兜底 / risk 折回
	wantLog := []string{"调试日志", "信息日志", "提示日志", "低级风险", "中级风险", "高级风险", "重大风险", "紧急风险"}
	wantSec := []string{"行为审计", "低危告警", "中危告警", "高危告警", "紧急告警"}
	for i, s := range wantLog {
		if LogLevelName(i) != s {
			t.Errorf("LogLevelName(%d)=%s, want %s", i, LogLevelName(i), s)
		}
	}
	for i, s := range wantSec {
		if SecLevelName(i) != s {
			t.Errorf("SecLevelName(%d)=%s, want %s", i, SecLevelName(i), s)
		}
	}
	// 日志 → 安全兜底：L0-L2 行为审计，L3-L7 低/中/高/紧急告警（L6/L7 同归紧急）
	logToSecWant := []int{0, 0, 0, 1, 2, 3, 4, 4}
	for l, want := range logToSecWant {
		if got := LogToSecLevel(l); got != want {
			t.Errorf("LogToSecLevel(%d)=%d, want %d", l, got, want)
		}
	}
	// 安全 → 日志兜底
	secToLogWant := []int{2, 3, 4, 5, 6}
	for s, want := range secToLogWant {
		if got := SecToLogLevel(s); got != want {
			t.Errorf("SecToLogLevel(%d)=%d, want %d", s, got, want)
		}
	}
	// risk → 日志单调不倒挂
	prev := -1
	for r := 0; r <= 7; r++ {
		l := RiskToLogLevel(r)
		if l < prev {
			t.Errorf("RiskToLogLevel(%d)=%d 比前一级 %d 低，倒挂了", r, l, prev)
		}
		prev = l
	}
	// 日志 → risk → 日志 往返一致（L6 重大与 L7 紧急共用 risk 7，允许折到 L7）
	for l := 0; l <= 7; l++ {
		want := l
		if l == LogMajor {
			want = LogEmergency
		}
		if got := RiskToLogLevel(LogToRisk(l)); got != want {
			t.Errorf("往返 Log %d → Risk %d → Log %d 不一致，期望 %d", l, LogToRisk(l), got, want)
		}
	}
	// 越界钳制
	if RiskToLogLevel(99) != 7 || RiskToLogLevel(-1) != 0 {
		t.Error("RiskToLogLevel 越界钳制失败")
	}
	if LogToSecLevel(99) != 4 || SecToLogLevel(-1) != 2 {
		t.Error("安全等级越界钳制失败")
	}
}

// 规则打开「安全等级」开关时，命中日志只带 sec_on；
// 档位由日志等级推导，规则里即使存了旧 sec_level 也不能再透传。
func TestSecLevelRulePassthrough(t *testing.T) {
	rule := &Rule{
		Key: "test.sec", Name: "安全等级测试", Event: "v38.verify", Category: "security",
		Keyword: "v38verify",
		LogLevel: LogMedium, SecLevel: SecHigh, SecEnabled: true, Risk: -1,
	}
	re := regexp.MustCompile(`^V38VERIFY\s+(?P<user>\S+)`)
	rule.RE = re
	for i, n := range re.SubexpNames() {
		if i > 0 && n != "" {
			rule.Names = append(rule.Names, n)
		}
	}
	SetLibrary([]*Rule{rule})
	e := ParseLine("V38VERIFY alice", "host", "syslog")
	if e == nil {
		t.Fatal("ParseLine 返回 nil")
	}
	if e.Fields["sec_on"] != 1 {
		t.Errorf("sec_on 未透传: %v", e.Fields)
	}
	if v, ok := e.Fields["sec_rule"]; ok {
		t.Errorf("安全等级应由日志等级推导，不应再写 sec_rule: %v", v)
	}
	if e.Fields["log_rule"] != LogMedium {
		t.Errorf("log_rule=%v, want %d", e.Fields["log_rule"], LogMedium)
	}
	if e.Risk != LogToRisk(LogMedium) {
		t.Errorf("内部 risk=%d, want %d", e.Risk, LogToRisk(LogMedium))
	}

	// 关闭开关后不应带安全等级字段（这条规则的 parser 指向规则 key，不会被默认打开覆盖）
	rule.SecEnabled = false
	SetLibrary([]*Rule{rule})
	e2 := ParseLine("V38VERIFY alice", "host", "syslog")
	if _, ok := e2.Fields["sec_on"]; ok {
		t.Errorf("开关关闭却仍写了 sec_on: %v", e2.Fields)
	}
}

// 安全日志默认参与安全判定：内置解析出来的安全事件没有规则开关，也要带 sec_on。
// 反过来，pam/logind 的会话开闭属于高频机制心跳（每个 cron 任务都刷一次），
// 归系统日志、不带 sec_on —— 否则详情里会给一条普通会话打上「安全日志」。
func TestSecurityCategoryDefaultsSecOn(t *testing.T) {
	SetLibrary(nil)
	defer SetLibrary(nil)
	e := ParseLine("Failed password for root from 1.2.3.4 port 52000 ssh2", "host", "syslog")
	if e == nil {
		t.Fatal("ParseLine 返回 nil")
	}
	if e.Category != "security" {
		t.Fatalf("category=%q, want security", e.Category)
	}
	if e.Fields["sec_on"] != 1 {
		t.Errorf("安全日志未默认开启安全判定: %v", e.Fields)
	}

	sess := ParseLine("pam_unix(sshd:session): session opened for user alice", "host", "syslog")
	if sess == nil {
		t.Fatal("ParseLine 返回 nil")
	}
	if sess.Category != "system" {
		t.Errorf("会话开闭是系统日志，category=%q", sess.Category)
	}
	if _, ok := sess.Fields["sec_on"]; ok {
		t.Errorf("系统日志不该带安全等级: %v", sess.Fields)
	}
}
