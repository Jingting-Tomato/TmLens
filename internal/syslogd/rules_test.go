package syslogd

import (
	"testing"
	"time"
)

// 台账里的两台设备：fw-core 正常收日志，db-01 在资产编辑里关掉了「日志审计」。
func testSources() []compiledSource {
	return []compiledSource{
		{id: 1, name: "fw-core", kind: "firewall", logEnabled: true, ips: []string{"10.0.1.1"}},
		{id: 2, name: "db-01", kind: "server", logEnabled: false, ips: []string{"10.0.2.5"}, globs: []string{"db-*"}},
	}
}

func TestApplyMatchesRegisteredSource(t *testing.T) {
	m := applyMatch(nil, testSources(), "10.0.1.1", "fw-core", "")
	if m.Drop {
		t.Fatalf("日志审计打开的设备不该被丢弃: %+v", m)
	}
	if m.SourceID != 1 || m.Name != "fw-core" || m.Kind != "firewall" {
		t.Fatalf("应当归并到已登记设备，得到 %+v", m)
	}
}

// 关掉日志审计后：按 IP 命中要丢，按报文主机名命中也要丢。
// 只按 IP 判断的话，经汇聚器改名的日志会漏进来——那正是要防的口子。
func TestApplyDropsWhenLogAuditOff(t *testing.T) {
	for _, tc := range []struct{ ip, host string }{
		{"10.0.2.5", ""},
		{"10.9.9.9", "db-01"},
		{"10.9.9.9", "DB-MASTER"}, // 通配 db-* 且大小写无关
	} {
		m := applyMatch(nil, testSources(), tc.ip, tc.host, "")
		if !m.Drop {
			t.Fatalf("关掉日志审计的资产应被丢弃，ip=%s host=%s 得到 %+v", tc.ip, tc.host, m)
		}
		if m.SourceID != 2 {
			t.Fatalf("丢弃时应带上命中的资产号便于对账，得到 %+v", m)
		}
	}
}

// 规则说「收」，台账说「这台不要日志」：以台账为准，否则开关等于没关。
func TestRuleCannotOverrideLogAuditOff(t *testing.T) {
	rules := []compiledRule{{
		id: 7, action: "accept", matchTyp: "ip", ips: []string{"10.0.2.5"},
		set: Match{Name: "db-01", Kind: "server"},
	}}
	m := applyMatch(rules, testSources(), "10.0.2.5", "db-01", "")
	if !m.Drop {
		t.Fatalf("规则 accept 不能覆盖台账的日志开关，得到 %+v", m)
	}
	if m.RuleID != 7 {
		t.Fatalf("丢弃时应记录命中规则，得到 %+v", m)
	}
}

func TestApplyRuleDropAndUnknownSource(t *testing.T) {
	rules := []compiledRule{{
		id: 9, action: "drop", matchTyp: "hostname", globs: []string{"noisy-*"},
	}}
	if m := applyMatch(rules, testSources(), "10.0.3.3", "noisy-01", ""); !m.Drop || m.RuleID != 9 {
		t.Fatalf("drop 规则应直接丢弃，得到 %+v", m)
	}
	// 谁都没命中：照收（审计不能因为没配规则就丢东西）
	if m := applyMatch(nil, testSources(), "10.0.3.3", "unknown-host", ""); m.Drop || m.SourceID != 0 {
		t.Fatalf("未登记来源应原样接收，得到 %+v", m)
	}
}

func TestLogAuditOffLookup(t *testing.T) {
	// at 置为「刚刚加载过」，免得 fresh() 去查库（单测没有 store）
	rs := &RuleSet{src: testSources(), at: time.Now()}
	if !rs.LogAuditOff("10.0.2.5", "db-01") {
		t.Fatal("关掉日志审计的资产应返回 true")
	}
	if rs.LogAuditOff("10.0.1.1", "fw-core") {
		t.Fatal("正常资产不该被拦")
	}
	if rs.LogAuditOff("10.0.0.99", "nobody") {
		t.Fatal("未登记来源不该被拦")
	}
}
