package logparse

import (
	"testing"

	"github.com/loglens/loglens/internal/store"
)

// 程序内置解析器必须在规则库里有条目，并且库里的调整要真的生效。
//
// 起因：日志详情里对内置解析器只能显示「不在规则库里，所以搜不到、也改不了」。
// 对现场来说这条日志每天几千条，却没有入口调它的归类、等级，也没法关掉。
// 现在它们登记成 code_driven 条目，下面锁住四件事：
// 找得到（parser_rule / parser_rule_id 指向库条目）、停用生效、归类可改、事件可改名。
func internalRuleRow(over func(*store.ParseRule)) []*store.ParseRule {
	r := &store.ParseRule{
		ID: 77, Key: "service.stopped", Name: "服务已停止",
		Event: "service.stopped", Category: "system",
		Pattern: `(?:Stopped|Stopping|Finished) (\S+)`, Priority: 969,
		Risk: -1, LogLevel: -1, SecLevel: -1,
		CodeDriven: true, Enabled: true,
	}
	if over != nil {
		over(r)
	}
	return []*store.ParseRule{r}
}

func TestInternalRuleIsRegisteredInLibrary(t *testing.T) {
	defer Load(nil)
	if n, bad := Load(internalRuleRow(nil)); n != 0 || len(bad) != 0 {
		t.Fatalf("code_driven 条目不该当正则规则编译: n=%d bad=%v", n, bad)
	}
	e := ParseLine("loglens-server.service: Deactivated successfully.", "dev-01", "/var/log/syslog")
	if e.Event != "service.stopped" {
		t.Fatalf("event=%q", e.Event)
	}
	if got, _ := e.Fields["parser_rule"].(string); got != "服务已停止" {
		t.Errorf("命中规则名应来自规则库条目，实际 %q", got)
	}
	if got := toInt(e.Fields["parser_rule_id"]); got != 77 {
		t.Errorf("parser_rule_id 应指向规则库条目，实际 %v", e.Fields["parser_rule_id"])
	}
}

func TestInternalRuleDisableTakesEffect(t *testing.T) {
	defer Load(nil)
	Load(internalRuleRow(func(r *store.ParseRule) { r.Enabled = false }))
	e := ParseLine("loglens-server.service: Deactivated successfully.", "dev-01", "/var/log/syslog")
	// 停用 service.stopped 后不能留空：交给「单元名: 状态」兜底，仍然归类，只是换了事件
	if e.Event == "service.stopped" {
		t.Fatalf("停用后仍被判成 service.stopped，fields=%v", e.Fields)
	}
	if e.Event != "systemd.unit_state" {
		t.Errorf("停用后应落到兜底事件，实际 %q", e.Event)
	}
}

func TestInternalRuleCategoryAndEventAreEditable(t *testing.T) {
	defer Load(nil)
	Load(internalRuleRow(func(r *store.ParseRule) {
		r.Event = "systemd.service_stopped"
		r.Category = "ops"
		r.LogLevel = 3
		r.Tags = []string{TagAudit}
	}))
	e := ParseLine("loglens-server.service: Deactivated successfully.", "dev-01", "/var/log/syslog")
	if e.Event != "systemd.service_stopped" {
		t.Errorf("事件名应按规则库改成 systemd.service_stopped，实际 %q", e.Event)
	}
	if e.Category != "ops" {
		t.Errorf("归类应按规则库改成 ops，实际 %q", e.Category)
	}
	if got := toInt(e.Fields["log_rule"]); got != 3 {
		t.Errorf("日志等级应取规则库的 3，实际 %v", e.Fields["log_rule"])
	}
	if got, _ := e.Fields["tags"].(string); got != TagAudit {
		t.Errorf("标签应取规则库的 %s，实际 %q", TagAudit, got)
	}
}

// 字段规则（parser=field:xxx）同样要能在规则库里停用。
func TestFieldRuleDisableTakesEffect(t *testing.T) {
	defer Load(nil)
	Load([]*store.ParseRule{{
		ID: 88, Key: "ssh.login_success", Name: "SSH 登录成功", Event: "ssh.login_success",
		Category: "security", Pattern: `^Accepted`, Priority: 900,
		Risk: -1, LogLevel: -1, SecLevel: -1, CodeDriven: true, Enabled: false,
	}})
	e := ParseLine("Accepted password for root from 10.0.0.9 port 22 ssh2", "dev-01", "/var/log/auth.log")
	if e.Event == "ssh.login_success" {
		t.Fatalf("停用的字段规则仍在判定，fields=%v", e.Fields)
	}
}
