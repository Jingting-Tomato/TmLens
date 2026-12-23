package logparse

import (
	"regexp"
	"testing"

	"github.com/loglens/loglens/internal/store"
)

// 字段映射是日志识别的核心链路：规则级映射 > 全局字段字典 > 内置别名 > 原名。
// 测试里显式恢复全局别名快照，避免用例之间互相污染。
func withAliases(t *testing.T, m map[string]string, fn func()) {
	t.Helper()
	SetFieldAliases(m)
	defer SetFieldAliases(nil)
	fn()
}

func TestNormalizeFieldKeyPrecedence(t *testing.T) {
	withAliases(t, map[string]string{"srcip": "client_ip", "user": "user"}, func() {
		if got := NormalizeFieldKey("srcip"); got != "client_ip" {
			t.Fatalf("字段字典应覆盖内置别名，srcip=%q", got)
		}
		if got := NormalizeFieldKey("USER"); got != "user" {
			t.Fatalf("显式同名映射应关闭内置别名，USER=%q", got)
		}
		if got := NormalizeFieldKey("dstip"); got != "dst_ip" {
			t.Fatalf("未配置的字段应走内置别名，dstip=%q", got)
		}
		if got := NormalizeFieldKey("weird_field"); got != "weird_field" {
			t.Fatalf("未知字段应保留原名，got=%q", got)
		}
	})
}

func TestPutMappedFieldRecordsProvenance(t *testing.T) {
	withAliases(t, nil, func() {
		f := map[string]interface{}{"src_ip": "already"}
		putMappedField(f, "srcip", "10.0.0.9", map[string]string{"srcip": "src_ip"})
		if f["src_ip"] != "already" {
			t.Fatalf("已有字段不应被覆盖: %v", f["src_ip"])
		}
		putMappedField(f, "srcip", "10.0.0.9", map[string]string{"srcip": "client_ip"})
		if f["client_ip"] != "10.0.0.9" {
			t.Fatalf("规则映射未生效: %v", f)
		}
		m, ok := f["field_map"].(map[string]string)
		if !ok || m["client_ip"] != "srcip" {
			t.Fatalf("映射溯源缺失: %v", f["field_map"])
		}
	})
}

func TestApplyLibraryUsesRuleFieldMap(t *testing.T) {
	withAliases(t, map[string]string{"username": "user"}, func() {
		re := regexp.MustCompile(`^(?P<srcip>[\d.]+) (?P<username>\S+)$`)
		SetLibrary([]*Rule{{
			ID: 1, Key: "custom.map", Name: "字段映射测试", Event: "test.map", Category: "app",
			Risk: -1, LogLevel: -1, SecLevel: -1,
			FieldMap: map[string]string{"srcip": "src_ip"},
			RE:       re,
		}})
		defer SetLibrary(nil)
		e := &store.LogEntry{
			Message: "10.0.0.9 root",
			Fields:  map[string]interface{}{"device_ip": "10.0.0.28"},
		}
		applyLibrary(e)
		if e.Fields["src_ip"] != "10.0.0.9" {
			t.Fatalf("规则级 srcip→src_ip 未生效: %v", e.Fields["src_ip"])
		}
		if e.Fields["user"] != "root" {
			t.Fatalf("全局别名字典未生效: %v", e.Fields["user"])
		}
		if e.Fields["device_ip"] != "10.0.0.28" {
			t.Fatal("设备地址不该被覆盖")
		}
		m, _ := e.Fields["field_map"].(map[string]string)
		if m["src_ip"] != "srcip" || m["user"] != "username" {
			t.Fatalf("映射溯源不完整: %v", m)
		}
	})
}

func TestTestRunShowsRawAndMappedFields(t *testing.T) {
	withAliases(t, nil, func() {
		rules := []*store.ParseRule{{
			Key: "custom.test", Name: "试跑映射", Pattern: `^(?P<srcip>[\d.]+) (?P<user>\S+)$`,
			FieldMap: map[string]string{"srcip": "src_ip"},
		}}
		hits, bad := Test(rules, "10.0.0.9 root")
		if len(bad) > 0 || len(hits) != 1 {
			t.Fatalf("试跑失败: hits=%d bad=%v", len(hits), bad)
		}
		if hits[0].Fields["src_ip"] != "10.0.0.9" || hits[0].RawFields["srcip"] != "10.0.0.9" {
			t.Fatalf("试跑映射字段不对: %+v", hits[0])
		}
		if hits[0].FieldMap["src_ip"] != "srcip" {
			t.Fatalf("试跑映射溯源缺失: %v", hits[0].FieldMap)
		}
	})
}

func TestParseJSONAppliesGlobalAlias(t *testing.T) {
	withAliases(t, map[string]string{"srcip": "src_ip"}, func() {
		e := &store.LogEntry{Fields: map[string]interface{}{}}
		if !parseJSON(`{"msg":"hello","srcip":"10.0.0.9"}`, e) {
			t.Fatal("JSON 解析失败")
		}
		if e.Fields["src_ip"] != "10.0.0.9" {
			t.Fatalf("JSON 字段别名未生效: %v", e.Fields)
		}
		if _, ok := e.Fields["srcip"]; ok {
			t.Fatal("原始字段不应重复保留")
		}
	})
}

// 判定条件可以直接读整行原文：不用先把原文塞进 fields，也不会污染日志详情字段。
func TestDecideRawRegex(t *testing.T) {
	d := store.DecideRule{
		When:     []store.DecideCond{{Field: DecideRawField, Op: "re", Value: `timedatectl show`}},
		SetEvent: "system.time",
	}
	rules, compiled := compileDecideRules([]store.DecideRule{d})
	if len(rules) != 1 || len(compiled) != 1 {
		t.Fatalf("判定规则编译失败: %d %d", len(rules), len(compiled))
	}
	if !matchDecide(rules[0], compiled[0], map[string]interface{}{},
		`systemd[1]: comm="timedatectl show -p Timezone"`) {
		t.Fatal("原文正则应命中")
	}
	if matchDecide(rules[0], compiled[0], map[string]interface{}{},
		`systemd[1]: comm="systemctl status"`) {
		t.Fatal("原文不匹配时不应命中")
	}
}
