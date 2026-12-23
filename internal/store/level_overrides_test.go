package store

import "testing"

func TestApplyLevelOverrides(t *testing.T) {
	base := func(ip, event, parser string) *LogEntry {
		e := &LogEntry{HostIP: ip, Event: event, Risk: 2, Fields: map[string]interface{}{}}
		if parser != "" {
			e.Fields["parser"] = parser
		}
		return e
	}
	rules := []*LevelOverride{
		{HostIP: "10.0.0.28", Scope: "host", Risk: 5},
		{HostIP: "10.0.0.28", Scope: "event", MatchKey: "ssh.login_failed", Risk: 6},
		{HostIP: "10.0.0.28", Scope: "parser", MatchKey: "builtin:service.started", Risk: 7},
	}

	cases := []struct {
		name string
		e    *LogEntry
		want int
	}{
		{"无 IP 不覆盖", base("", "ssh.login_failed", ""), 2},
		{"其他 IP 不覆盖", base("10.0.0.99", "ssh.login_failed", ""), 2},
		{"host 兜底", base("10.0.0.28", "service.started", ""), 5},
		{"event 覆盖 host", base("10.0.0.28", "ssh.login_failed", ""), 6},
		{"parser 优先级最高", base("10.0.0.28", "service.started", "builtin:service.started"), 7},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ApplyLevelOverrides([]*LogEntry{c.e}, rules)
			if c.e.Risk != c.want {
				t.Errorf("risk = %d, want %d", c.e.Risk, c.want)
			}
			if c.want != 2 && c.e.Fields["risk_override"] != true {
				t.Errorf("应记录 risk_override 标记")
			}
		})
	}
}
