package store

import "testing"

func TestApplyAssetFieldMaps(t *testing.T) {
	base := func(ip, event, parser string, trace map[string]interface{}) *LogEntry {
		f := map[string]interface{}{
			"src_ip": "10.1.1.1",
			"user":   "root",
		}
		if parser != "" {
			f["parser"] = parser
		}
		if trace != nil {
			f["field_map"] = trace
		}
		return &LogEntry{HostIP: ip, Event: event, Fields: f}
	}
	traceMapStr := map[string]interface{}{"src_ip": "srcip", "user": "username"}
	rules := []*AssetFieldMapOverride{
		{HostIP: "10.0.0.28", Scope: "host", FieldMap: map[string]string{"username": "account"}},
		{HostIP: "10.0.0.28", Scope: "event", MatchKey: "ssh.login_failed", FieldMap: map[string]string{"srcip": "client_ip"}},
		{HostIP: "10.0.0.28", Scope: "parser", MatchKey: "builtin:service.started", FieldMap: map[string]string{"srcip": "device_ip"}},
	}

	cases := []struct {
		name       string
		e          *LogEntry
		wantKey    string
		wantGone   string
		wantTrace  string
	}{
		{"无 IP 不映射", base("", "ssh.login_failed", "", traceMapStr), "src_ip", "", ""},
		{"其他 IP 不映射", base("10.0.0.99", "ssh.login_failed", "", traceMapStr), "src_ip", "", ""},
		{"host 兜底按溯源改名", base("10.0.0.28", "other", "", traceMapStr), "account", "user", "username"},
		{"event 覆盖 host", base("10.0.0.28", "ssh.login_failed", "", traceMapStr), "client_ip", "src_ip", "srcip"},
		{"parser 优先级最高", base("10.0.0.28", "service.started", "builtin:service.started", traceMapStr), "device_ip", "src_ip", "srcip"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ApplyAssetFieldMaps([]*LogEntry{c.e}, rules)
			if c.wantGone != "" {
				if _, ok := c.e.Fields[c.wantGone]; ok {
					t.Errorf("原字段 %q 应被移除: %v", c.wantGone, c.e.Fields)
				}
			}
			if c.wantTrace != "" {
				tr := traceFieldMap(c.e.Fields)
				if tr[c.wantKey] != c.wantTrace {
					t.Errorf("溯源 %q = %q, want %q: %v", c.wantKey, tr[c.wantKey], c.wantTrace, tr)
				}
			}
		})
	}
}

func TestApplyAssetFieldMapsNoTrace(t *testing.T) {
	// 没有溯源时，字段名本身就是原始名，也应能改名。
	e := &LogEntry{
		HostIP: "10.0.0.28", Event: "ssh.login_failed",
		Fields: map[string]interface{}{"srcip": "10.2.2.2"},
	}
	rules := []*AssetFieldMapOverride{
		{HostIP: "10.0.0.28", Scope: "event", MatchKey: "ssh.login_failed",
			FieldMap: map[string]string{"srcip": "src_ip"}},
	}
	ApplyAssetFieldMaps([]*LogEntry{e}, rules)
	if e.Fields["src_ip"] != "10.2.2.2" {
		t.Errorf("应按原名字段改名: %v", e.Fields)
	}
	if _, ok := e.Fields["srcip"]; ok {
		t.Errorf("原字段应移除: %v", e.Fields)
	}
}

func TestApplyAssetFieldMapsTraceMapString(t *testing.T) {
	// 内存里溯源可能是 map[string]string（未落库），也要兼容。
	e := &LogEntry{
		HostIP: "10.0.0.28", Event: "ssh.login_failed",
		Fields: map[string]interface{}{
			"src_ip":   "10.3.3.3",
			"field_map": map[string]string{"src_ip": "srcip"},
		},
	}
	rules := []*AssetFieldMapOverride{
		{HostIP: "10.0.0.28", Scope: "event", MatchKey: "ssh.login_failed",
			FieldMap: map[string]string{"srcip": "client_ip"}},
	}
	ApplyAssetFieldMaps([]*LogEntry{e}, rules)
	if e.Fields["client_ip"] != "10.3.3.3" {
		t.Errorf("应兼容 map[string]string 溯源: %v", e.Fields)
	}
	if _, ok := e.Fields["src_ip"]; ok {
		t.Errorf("原字段应移除: %v", e.Fields)
	}
}
