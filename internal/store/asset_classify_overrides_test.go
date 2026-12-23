package store

import "testing"

func TestApplyAssetClassifies(t *testing.T) {
	base := func(ip, event, parser, logType string) *LogEntry {
		f := map[string]interface{}{"log_type": logType, "user": "root"}
		if parser != "" {
			f["parser"] = parser
		}
		return &LogEntry{HostIP: ip, Event: event, Category: "app", Risk: 1, Fields: f}
	}
	rules := []*AssetClassifyOverride{
		{HostIP: "10.0.0.28", Scope: "host", MatchField: "log_type", MatchOp: "eq", MatchValue: "security",
			SetCategory: "security", SetRisk: -1},
		{HostIP: "10.0.0.28", Scope: "event", MatchKey: "ssh.login_failed", MatchField: "log_type", MatchOp: "eq",
			MatchValue: "security", SetCategory: "security", SetEvent: "ssh.brute_force", SetRisk: 6},
		{HostIP: "10.0.0.28", Scope: "parser", MatchKey: "builtin:service.started", MatchField: "log_type", MatchOp: "eq",
			MatchValue: "security", SetCategory: "audit", SetRisk: -1},
	}

	cases := []struct {
		name     string
		e        *LogEntry
		category string
		event    string
		risk     int
	}{
		{"不匹配的值不改", base("10.0.0.28", "ssh.login_failed", "", "app"), "app", "ssh.login_failed", 1},
		{"host 兜底改类型", base("10.0.0.28", "other", "", "security"), "security", "other", 1},
		{"event 覆盖 host 且三项都改", base("10.0.0.28", "ssh.login_failed", "", "security"), "security", "ssh.brute_force", 6},
		{"parser 优先级最高", base("10.0.0.28", "service.started", "builtin:service.started", "security"), "audit", "service.started", 1},
		{"其他 IP 不改", base("10.0.0.99", "ssh.login_failed", "", "security"), "app", "ssh.login_failed", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ApplyAssetClassifies([]*LogEntry{c.e}, rules)
			if c.e.Category != c.category {
				t.Errorf("category = %q, want %q", c.e.Category, c.category)
			}
			if c.e.Event != c.event {
				t.Errorf("event = %q, want %q", c.e.Event, c.event)
			}
			if c.e.Risk != c.risk {
				t.Errorf("risk = %d, want %d", c.e.Risk, c.risk)
			}
		})
	}
}

func TestApplyAssetClassifiesOperators(t *testing.T) {
	mk := func(v string) *LogEntry {
		return &LogEntry{HostIP: "10.0.0.28", Category: "app", Fields: map[string]interface{}{"msg": v}}
	}
	cases := []struct {
		name string
		op   string
		val  string
		got  string
		want bool
	}{
		{"eq 忽略大小写", "eq", "ERROR", "error", true},
		{"contains", "contains", "denied", "access DENIED for root", true},
		{"prefix", "prefix", "ssh.", "ssh.login_failed", true},
		{"regex", "regex", "^\\d{1,3}$", "404", true},
		{"regex 不匹配", "regex", "^\\d{1,3}$", "err", false},
		{"eq 不等", "eq", "error", "warning", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := mk(c.got)
			r := &AssetClassifyOverride{HostIP: "10.0.0.28", Scope: "host", MatchField: "msg", MatchOp: c.op,
				MatchValue: c.val, SetCategory: "security", SetRisk: -1}
			ApplyAssetClassifies([]*LogEntry{e}, []*AssetClassifyOverride{r})
			got := e.Category == "security"
			if got != c.want {
				t.Errorf("match=%v, want %v (fields=%v)", got, c.want, e.Fields)
			}
		})
	}
}

func TestApplyAssetClassifiesGlobalAndTrace(t *testing.T) {
	// 规则留空 IP=所有资产；字段可通过 field_map 溯源用原始名匹配。
	e := &LogEntry{HostIP: "10.0.0.99", Category: "app", Fields: map[string]interface{}{
		"src_ip":    "10.2.2.2",
		"field_map": map[string]interface{}{"src_ip": "srcip"},
	}}
	r := &AssetClassifyOverride{Scope: "host", MatchField: "srcip", MatchOp: "eq", MatchValue: "10.2.2.2",
		SetCategory: "network", SetRisk: 4}
	ApplyAssetClassifies([]*LogEntry{e}, []*AssetClassifyOverride{r})
	if e.Category != "network" || e.Risk != 4 {
		t.Errorf("全局规则+溯源应生效: category=%q risk=%d fields=%v", e.Category, e.Risk, e.Fields)
	}
	if e.Fields["classify_rule"] == nil {
		t.Errorf("应记录判定依据: %v", e.Fields)
	}
}

// 编辑解析：从原文抽字段、强制写字段、删字段、重写摘要。
func TestApplyClassifyEditFields(t *testing.T) {
	e := &LogEntry{
		HostIP: "10.0.0.28", Category: "app", Risk: 1,
		Raw:    `%ASA-4-106023: Deny tcp src outside:203.0.113.10/52100 dst inside:10.0.0.50/22 by access-group "acl"`,
		Fields: map[string]interface{}{"nat_src_ip": "0.0.0.0"},
	}
	r := &AssetClassifyOverride{
		Scope: "host", MatchOp: "all", SetRisk: -1,
		ExtractPattern: `src outside:(?<src_ip>[0-9.]+)/(?<src_port>\d+) dst inside:(?<dst_ip>[0-9.]+)/(?<dst_port>\d+)`,
		SetFields:      map[string]string{"vendor": "Cisco ASA", "nat_src_ip": ""},
		SetSummary:     "策略拒绝，源地址：{src_ip}，源端口：{src_port} → 目的地址：{dst_ip}，目的端口：{dst_port}",
	}
	ApplyAssetClassifies([]*LogEntry{e}, []*AssetClassifyOverride{r})

	for k, want := range map[string]string{
		"src_ip": "203.0.113.10", "src_port": "52100", "dst_ip": "10.0.0.50", "dst_port": "22",
		"vendor": "Cisco ASA",
	} {
		if got := toFieldString(e.Fields[k]); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if _, ok := e.Fields["nat_src_ip"]; ok {
		t.Errorf("空值赋值应删掉字段: %v", e.Fields)
	}
	want := "策略拒绝，源地址：203.0.113.10，源端口：52100 → 目的地址：10.0.0.50，目的端口：22"
	if e.Summary != want {
		t.Errorf("summary = %q, want %q", e.Summary, want)
	}
	if e.Risk != 1 {
		t.Errorf("没设等级不该动 risk: %d", e.Risk)
	}
}

// 抽取只补空字段，不覆盖日志自己已经识别出来的值。
func TestApplyClassifyExtractKeepsExisting(t *testing.T) {
	e := &LogEntry{HostIP: "10.0.0.28", Risk: 1, Raw: "user=alice src=1.2.3.4",
		Fields: map[string]interface{}{"src_ip": "9.9.9.9"}}
	r := &AssetClassifyOverride{Scope: "host", MatchOp: "all", SetRisk: -1,
		ExtractPattern: `src=(?<src_ip>[0-9.]+)`, SetFields: map[string]string{"note2": "x"}}
	ApplyAssetClassifies([]*LogEntry{e}, []*AssetClassifyOverride{r})
	if e.Fields["src_ip"] != "9.9.9.9" {
		t.Errorf("不该覆盖已有字段: %v", e.Fields["src_ip"])
	}
}

// 不同属性可以来自不同规则：按资产补字段 + 按事件改等级，两条都要生效。
func TestApplyClassifyStackScopes(t *testing.T) {
	e := &LogEntry{HostIP: "10.0.0.28", Event: "ssh.login_failed", Risk: 1,
		Fields: map[string]interface{}{"user": "root"}}
	rules := []*AssetClassifyOverride{
		// 窄的排在后面（event 比 host 窄）
		{Scope: "host", MatchOp: "all", SetRisk: -1, SetFields: map[string]string{"asset_tag": "core"}},
		{Scope: "event", MatchKey: "ssh.login_failed", MatchOp: "all", SetRisk: 6,
			SetCategory: "security"},
	}
	ApplyAssetClassifies([]*LogEntry{e}, rules)
	if e.Fields["asset_tag"] != "core" {
		t.Errorf("host 规则的字段没生效: %v", e.Fields)
	}
	if e.Risk != 6 || e.Category != "security" {
		t.Errorf("event 规则没生效: risk=%d category=%q", e.Risk, e.Category)
	}
}

// 摘要占位取不到值时要留空并把多余分隔符并掉，不能出现「协议：，源地址：」。
func TestRenderSummaryTemplate(t *testing.T) {
	got := renderSummaryTemplate("策略拒绝，{proto}，源地址：{src_ip}，目的地址：{dst_ip}",
		map[string]interface{}{"src_ip": "1.2.3.4", "dst_ip": "5.6.7.8"})
	want := "策略拒绝，源地址：1.2.3.4，目的地址：5.6.7.8"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
