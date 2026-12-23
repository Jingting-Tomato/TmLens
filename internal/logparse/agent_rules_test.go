package logparse

import (
	"testing"
)

// Agent 自身日志（log.Printf 经 journald / 日志文件采回）要能被内置规则识别：
// 事件名、等级、关键字段都要落到日志上，否则规则库里摆着也是摆设。
func TestAgentBuiltinRules(t *testing.T) {
	loadBuiltinLibrary(t)

	cases := []struct {
		name  string
		line  string
		event string
		field string // 至少要提取到的字段
		risk  int
	}{
		{"熔断触发", "[breaker] 触发熔断：CPU 使用率 95% 达到阈值 90%，暂停日志上报，指标降频至 30s", "agent.breaker_on", "metric", RiskMedium},
		{"熔断解除", "[breaker] 负载回落，熔断解除，恢复日志上报", "agent.breaker_off", "", RiskAudit},
		{"指标上报失败", "[metrics] 上报失败: 服务端返回 502", "agent.metrics_fail", "reason", RiskError},
		{"日志上报失败", "[logs] 上报失败（丢弃 12 条）: connection refused", "agent.logs_fail", "dropped", RiskError},
		{"心跳失败", "[heartbeat] 失败: context deadline exceeded", "agent.heartbeat_fail", "reason", RiskError},
		{"指令失败", "[task] 指令 7(upgrade) 执行失败: 版本包不存在", "agent.task_fail", "task_type", RiskError},
		{"指令成功", "[task] 指令 8(config) 执行成功", "agent.task_ok", "task_id", RiskAudit},
		{"配置更新", "[task] 配置已更新（log_paths=[/var/log/syslog]，熔断=true），重启生效", "agent.config", "breaker", RiskAudit},
		{"journald 缺失", "[journald] 未找到 journalctl，跳过系统 journal 采集", "agent.collect_error", "tool", RiskError},
		{"缓冲丢弃", "[tailer] 缓冲已满，丢弃 /var/log/auth.log 的一行日志", "agent.collect_drop", "path", RiskLow},
		{"Windows 事件失败", "[winevent] 读取 Security 失败: access denied", "agent.collect_error", "channel", RiskError},
		{"agent 启动", "TmLens Agent v1.3.30 启动 | 服务端 http://10.0.0.28:8088 | 采集间隔 10s", "agent.start", "version", RiskDebug},
		{"注册成功", "注册成功：host_id=abc123 hostname=node-01", "agent.register", "host_id", RiskAudit},
		{"agent 退出", "Agent 正在退出…", "agent.stop", "", RiskDebug},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := ParseLine(c.line, "agent-host", "journald/loglens-agent.service")
			if e == nil {
				t.Fatal("ParseLine 返回 nil")
			}
			if e.Event != c.event {
				t.Errorf("event=%q，期望 %q（parser=%v）", e.Event, c.event, e.Fields["parser"])
			}
			if c.field != "" {
				if v, ok := e.Fields[c.field]; !ok || v == "" {
					t.Errorf("字段 %q 未提取，fields=%v", c.field, e.Fields)
				}
			}
			if e.Risk != c.risk {
				t.Errorf("risk=%d，期望 %d（event=%s）", e.Risk, c.risk, e.Event)
			}
			if e.Fields["parser_rule"] == nil {
				t.Error("parser_rule 未写入，日志详情看不到命中规则")
			}
		})
	}
}

// 规则库总数要包含新增的 Agent 规则，避免误删后测试仍通过。
func TestAgentRulesCounted(t *testing.T) {
	n := 0
	for _, r := range builtinRules {
		if r.Vendor == "Agent" {
			n++
		}
	}
	if n < 15 {
		t.Fatalf("Agent 内置规则只有 %d 条，期望至少 15 条", n)
	}
}
