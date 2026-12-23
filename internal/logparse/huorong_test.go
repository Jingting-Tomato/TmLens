package logparse

import (
	"testing"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// 火绒 syslog：外层时间 + 优先级 + 中心 IP + 内层 ISO 时间 + 主机 + APP[PID]: JSON。
// 这条样例来自《火绒-syslog字段说明》的「病毒查杀」章节。
func TestHuorongVirusScan(t *testing.T) {
	loadBuiltinLibrary(t)
	line := `2022-07-12 11:03:35 Kernel.Info 192.168.5.130 2022-07-12T11:03:35+08:00 DESKTOP-7E5HVGK HRESS[13900]: {"center_version":"2.0.5.2","event":{"client_name":"DESKTOP-7E5HVGK","ip_addr":"192.168.5.130","recname":"Trojan/BAT.Pwrsch.a","result_view":"已处理，删除文件"},"event_type":"病毒查杀"}`
	e := ParseLine(line, "", "probe", "192.168.5.130")
	if e == nil {
		t.Fatal("解析结果为空")
	}
	if e.Hostname != "DESKTOP-7E5HVGK" {
		t.Errorf("hostname=%q，内层 ISO 时间应被识别而不是把优先级当主机", e.Hostname)
	}
	if e.App != "HRESS" {
		t.Errorf("app=%q，应为 HRESS 而不是中心 IP", e.App)
	}
	if e.Category != "security" {
		t.Errorf("category=%q，event_type=病毒查杀 应判为安全日志", e.Category)
	}
	if e.Event != "病毒查杀" {
		t.Errorf("event=%q，应直接用 event_type 原值作为日志分析", e.Event)
	}
	wantTS, _ := time.Parse(time.RFC3339, "2022-07-12T11:03:35+08:00")
	if !e.TS.Equal(wantTS) {
		t.Errorf("ts=%v，应取内层事件时间 %v", e.TS, wantTS)
	}
	for k, want := range map[string]string{
		"event_type":      "病毒查杀",
		"recname":         "Trojan/BAT.Pwrsch.a",
		"result_view":     "已处理，删除文件",
		"client_name":     "DESKTOP-7E5HVGK",
		"pid":             "13900",
		"center_ip":       "192.168.5.130",
		"syslog_priority": "Kernel.Info",
	} {
		if got := toStr(e.Fields[k]); got != want {
			t.Errorf("fields[%s]=%q，期望 %q", k, got, want)
		}
	}
	if p := toStr(e.Fields["parser"]); p != "" && p != "huorong.hress" {
		t.Errorf("parser=%q，应标记为火绒规则库命中", p)
	}
}

// 升级 / 漏洞修复在文档里不属于「安全日志」章节，归到系统维护。
func TestHuorongSystemEventTypes(t *testing.T) {
	loadBuiltinLibrary(t)
	for _, c := range []struct{ et, cat string }{
		{"升级日志", "system"},
		{"漏洞修复", "system"},
		{"黑客入侵拦截", "security"},
		{"日志", "security"},
	} {
		line := `2022-07-12 10:21:17 Kernel.Info 192.168.5.130 2022-07-12T10:21:17+08:00 DESKTOP-7E5HVGK HRESS[16460]: {"center_version":"2.0.5.2","event":{"result":"升级成功"},"event_type":"` + c.et + `"}`
		e := ParseLine(line, "", "probe", "")
		if e.Event != c.et {
			t.Errorf("event_type=%s 时 event=%q，期望 %q", c.et, e.Event, c.et)
		}
		if e.Category != c.cat {
			t.Errorf("event_type=%s 时 category=%q，期望 %q", c.et, e.Category, c.cat)
		}
	}
}

// 完整闭环：解析先把 event_type 从原文提取出来，资产规则库调整的「字段判定」
// 才能拿它当匹配字段，按字段取值重新决定日志分析与等级。
func TestHuorongEventTypeDrivesClassifyOverride(t *testing.T) {
	loadBuiltinLibrary(t)
	line := `2022-07-12 11:03:35 Kernel.Info 192.168.5.130 2022-07-12T11:03:35+08:00 DESKTOP-7E5HVGK HRESS[13900]: {"center_version":"2.0.5.2","event":{"recname":"Trojan/BAT.Pwrsch.a"},"event_type":"病毒查杀"}`
	e := ParseLine(line, "", "probe", "192.168.5.130")
	if got := toStr(e.Fields["event_type"]); got != "病毒查杀" {
		t.Fatalf("原文未提取出 event_type=%q", got)
	}
	rules := []*store.AssetClassifyOverride{{
		ID: 1, Scope: "host", HostIP: "", MatchField: "event_type", MatchOp: "eq",
		MatchValue: "病毒查杀", SetCategory: "security", SetEvent: "e2e.huorong",
		SetRisk: 6, Enabled: true,
	}}
	store.ApplyAssetClassifies([]*store.LogEntry{e}, rules)
	if e.Event != "e2e.huorong" {
		t.Errorf("字段判定未生效，event=%q", e.Event)
	}
	if e.Risk != 6 {
		t.Errorf("字段判定未改等级，risk=%d", e.Risk)
	}
	if trace := toStr(e.Fields["classify_rule"]); trace == "" {
		t.Error("未记录判定依据 classify_rule")
	}
}

// 嵌套 event 里的业务字段也要展开（例如漏洞修复的 level=高危漏洞补丁）。
func TestHuorongNestedFieldsFlattened(t *testing.T) {
	loadBuiltinLibrary(t)
	line := `2022-07-12 10:43:53 Kernel.Info 192.168.5.130 2022-07-12T10:43:53+08:00 DESKTOP-7E5HVGK HRESS[6428]: {"center_version":"2.0.5.2","event":{"level":"高危漏洞补丁","result_view":"下载失败","kbid":"5008212"},"event_type":"漏洞修复"}`
	e := ParseLine(line, "", "probe", "")
	for k, want := range map[string]string{
		"level":       "高危漏洞补丁",
		"result_view": "下载失败",
		"kbid":        "5008212",
	} {
		if got := toStr(e.Fields[k]); got != want {
			t.Errorf("fields[%s]=%q，期望 %q", k, got, want)
		}
	}
}
