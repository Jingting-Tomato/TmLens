package store

import (
	"testing"
	"time"
)

func TestExtractConditionFields(t *testing.T) {
	e := &LogEntry{
		Message: "Failed password for invalid user admin from 1.2.3.4 port 22 ssh2",
		Fields:  map[string]interface{}{},
	}
	cond := map[string]interface{}{
		"extract": []interface{}{
			map[string]interface{}{
				"pattern": `Failed password for (?:invalid user )?(?P<user>\S+) from (?P<src_ip>\S+) port`,
				"source":  "message",
			},
		},
		"fields": []interface{}{
			map[string]interface{}{"key": "user", "op": "eq", "value": "admin"},
			map[string]interface{}{"key": "src_ip", "op": "eq", "value": "1.2.3.4"},
		},
	}
	got := ExtractLogFields(cond, e)
	if got["user"] != "admin" || got["src_ip"] != "1.2.3.4" {
		t.Errorf("extract = %#v", got)
	}
	if !MatchLogConditions(cond, e) {
		t.Errorf("extracted fields should satisfy field conditions")
	}
	if len(e.Fields) != 0 {
		t.Errorf("original entry fields must not be mutated: %#v", e.Fields)
	}
}

func TestExtractPercentCondition(t *testing.T) {
	e := &LogEntry{Message: "cpu=95.5% mem=40.1%", Fields: map[string]interface{}{}}
	cond := map[string]interface{}{
		"extract": []interface{}{
			map[string]interface{}{"pattern": `cpu=(?P<cpu_pct>[\d.]+)%`, "source": "message"},
			map[string]interface{}{"pattern": `mem=(?P<mem_pct>[\d.]+)%`, "source": "message"},
		},
		"fields": []interface{}{
			map[string]interface{}{"key": "cpu_pct", "op": "gte", "value": "90"},
			map[string]interface{}{"key": "mem_pct", "op": "lt", "value": "50"},
		},
	}
	if !MatchLogConditions(cond, e) {
		t.Errorf("percent conditions via extracted regex should match")
	}
}

func testEntry() *LogEntry {
	return &LogEntry{
		TS: time.Now(), HostIP: "10.0.0.28", Hostname: "web-01",
		Event: "ssh.login_failed", Category: "security", Severity: "warning",
		Source: "/var/log/auth.log", Risk: 4,
		Fields: map[string]interface{}{"src_ip": "1.2.3.4", "user": "root", "cpu_pct": 95.5},
	}
}

func TestMatchLogConditions(t *testing.T) {
	cases := []struct {
		name string
		cond map[string]interface{}
		want bool
	}{
		{"空条件匹配全部", map[string]interface{}{}, true},
		{"事件精确", map[string]interface{}{"event": "ssh.login_failed"}, true},
		{"事件多选", map[string]interface{}{"event": []string{"sudo.command", "ssh.login_failed"}}, true},
		{"事件不匹配", map[string]interface{}{"event": "sudo.command"}, false},
		{"资产IP", map[string]interface{}{"host_ip": "10.0.0.28"}, true},
		{"资产IP不符", map[string]interface{}{"host_ip": "10.0.0.99"}, false},
		{"资产名", map[string]interface{}{"hostname": "web-01"}, true},
		{"等级下限", map[string]interface{}{"risk_min": 4}, true},
		{"等级下限不符", map[string]interface{}{"risk_min": 5}, false},
		{"等级区间", map[string]interface{}{"risk_min": 3, "risk_max": 5}, true},
		{"字段eq", map[string]interface{}{"fields": []interface{}{map[string]interface{}{"key": "user", "op": "eq", "value": "root"}}}, true},
		{"字段contains", map[string]interface{}{"fields": []interface{}{map[string]interface{}{"key": "user", "op": "contains", "value": "ro"}}}, true},
		{"字段gte数值", map[string]interface{}{"fields": []interface{}{map[string]interface{}{"key": "cpu_pct", "op": "gte", "value": "90"}}}, true},
		{"字段gte不符", map[string]interface{}{"fields": []interface{}{map[string]interface{}{"key": "cpu_pct", "op": "gte", "value": "99"}}}, false},
		{"多字段AND", map[string]interface{}{"fields": []interface{}{
			map[string]interface{}{"key": "user", "op": "eq", "value": "root"},
			map[string]interface{}{"key": "src_ip", "op": "eq", "value": "1.2.3.4"},
		}}, true},
		{"时间窗内", map[string]interface{}{"window_s": 300}, true},
		{"老日志被时间窗排除", map[string]interface{}{"window_s": 1}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := testEntry()
			if c.name == "老日志被时间窗排除" {
				e.TS = time.Now().Add(-time.Hour)
			}
			if got := MatchLogConditions(c.cond, e); got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
