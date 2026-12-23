package logparse

import (
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// 业务风险等级（risk）与 syslog 严重度（severity/level）是两个正交维度：
//
//	severity 是设备自己说的「这条日志有多急」，0=emergency 最急、7=debug 最闲，
//	          由网管/内核按 PRI 字段给出，方向和风险等级相反；
//	risk     是我们按处置优先级重排的「该不该马上处理」，0 最不急、7 最急。
//
// 之所以不直接改 severity：设备上报的事实字段一旦改语义，历史数据、告警阈值、
// 原始报文回放全部对不上；而且「流水」「审计」说的是日志性质，不是紧急程度，
// 塞进同一列会让「正常登录」和「配置错误」没法比较。
const (
	RiskFlow     = 0 // 流水会话：全量连接/访问流水，只存不分析
	RiskDebug    = 1 // 调试排障：开发期细节，生产默认无关
	RiskAudit    = 2 // 正常审计：登录成功、sudo、配置变更，无异常
	RiskError    = 3 // 错误异常：局部功能失效，工作日修复
	RiskLow      = 4 // 低危风险：单次登录失败、策略拒绝、扫描探测
	RiskMedium   = 5 // 中危风险：暴力破解达阈值、异常访问扩大
	RiskHigh     = 6 // 高危风险：管理员异常登录、审计日志被清除
	RiskCritical = 7 // 紧急灾难：全站不可用、数据泄露确认
)

// RiskNames 是 0-7 的中文名，前端与导出共用同一份口径。
var RiskNames = []string{"流水", "调试", "审计", "异常", "低危", "中危", "高危", "灾难"}

// RiskName 返回风险等级的中文名，越界时给「未知」而不是空串。
func RiskName(r int) string {
	if r < 0 || r >= len(RiskNames) {
		return "未知"
	}
	return RiskNames[r]
}

// eventRisk 按归一化事件名定风险等级。
//
// 只列「不能靠级别推出来」的事件：
//   - 流水类：本来就是全量数据，级别再高也只是访问记录；
//   - 安全类：登录失败在 syslog 里是 warning，但它比很多 error 更该处理；
//   - 审计类：服务启停、sudo 是 notice/info，属于「要留痕但不用处置」。
//
// 不在表里的事件交给 severity 兜底（见 riskFloor）。
var eventRisk = map[string]int{
	// —— 流水会话：只存不分析 ——
	"http.access":            RiskFlow,
	"fw.session":             RiskFlow,
	"dns.query":              RiskFlow,
	"dhcp.lease":             RiskFlow,
	"lb.event":               RiskFlow,
	"mq.event":               RiskFlow,
	"container.event":        RiskFlow,
	"k8s.event":              RiskFlow,
	"virt.event":             RiskFlow,
	"storage.event":          RiskFlow,
	"mail.event":             RiskFlow,
	"wifi.event":             RiskFlow,
	"db.log":                 RiskFlow,
	"app.es":                 RiskFlow,
	"service.scope_consumed": RiskFlow,
	"net.cisco":              RiskFlow,
	"net.mikrotik":           RiskFlow,
	"net.ruijie":             RiskFlow,
	"net.module":             RiskFlow,

	// —— 正常审计：关键操作留痕，无需处置 ——
	"ssh.login_success":      RiskAudit,
	"ssh.disconnected":       RiskAudit,
	"ssh.connection_closed":  RiskAudit,
	"auth.session":           RiskAudit,
	"sudo.command":           RiskAudit,
	"cron.job":               RiskAudit,
	"user.created":           RiskAudit,
	"user.password_changed":  RiskAudit,
	"systemd.boot":           RiskAudit,
	"service.started":        RiskAudit,
	"win.login_success":      RiskAudit,
	"win.logoff":             RiskAudit,
	"win.explicit_logon":     RiskAudit,
	"win.special_privileges": RiskAudit,
	"win.process_created":    RiskAudit,
	"win.user_created":       RiskAudit,
	"win.user_deleted":       RiskAudit,
	"win.group_member_added": RiskAudit,
	"win.service_state":      RiskAudit,

	// —— 错误异常：功能失效但范围有限 ——
	"service.stopped": RiskError,
	"service.failed":  RiskError,
	"http.error":      RiskError,
	"kernel.segfault": RiskError,
	"kernel.oom_kill": RiskError,
	"db.error":        RiskError,
	"net.link_state":  RiskError,

	// —— 低危：单次失败、策略拒绝，巡检关注 ——
	"ssh.login_failed":   RiskLow,
	"ssh.invalid_user":   RiskLow,
	"auth.failure":       RiskLow,
	"selinux.denied":     RiskLow,
	"fw.policy":          RiskLow,
	"ids.alert":          RiskLow,
	"win.login_failed":   RiskLow,
	"win.account_locked": RiskLow,

	// —— 中危：已经能看出攻击意图 ——
	"ssh.auth_exceeded": RiskMedium,

	// —— 高危：日志被动手脚，等于证据链断了 ——
	"win.audit_log_cleared": RiskHigh,

	// —— Agent 自身：采集器健康度 ——
	"agent.start":         RiskDebug,
	"agent.register":      RiskAudit,
	"agent.register_fail": RiskError,
	"agent.breaker_on":    RiskMedium,
	"agent.breaker_off":   RiskAudit,
	"agent.metrics_fail":  RiskError,
	"agent.heartbeat_fail": RiskError,
	"agent.task_fail":     RiskError,
	"agent.task_ok":       RiskAudit,
	"agent.logs_fail":     RiskError,
	"agent.config":        RiskAudit,
	"agent.upgrade":       RiskAudit,
	"agent.uninstall":     RiskAudit,
	"agent.collect_error": RiskError,
	"agent.collect_drop":  RiskLow,
	"agent.stop":          RiskDebug,
}

// riskFloor 是「事件没收录时」按设备级别给的兜底值。
//
// 故意偏保守：critical 只到 4（低危）而不是 6，因为设备把应用崩溃也报成
// critical，真正的灾难级要靠事件（全站不可用、数据泄露）判定，不能由级别代替。
var riskFloor = map[string]int{
	"debug":     RiskDebug,
	"info":      RiskAudit,
	"notice":    RiskAudit,
	"warning":   RiskError,
	"error":     RiskError,
	"critical":  RiskLow,
	"alert":     RiskHigh,
	"emergency": RiskCritical,
}

// DecideRisk 推导一条日志的业务风险等级。
//
// 顺序：事件表 → 网络类归流水 → 级别兜底 → 级别只能往上抬不能往下压。
// 「只能往上抬」很重要：一条 http.access 正常情况下是流水(0)，但如果设备
// 明确报了 error，说明这条访问出了真问题，不能被归到「只存不分析」里。
func DecideRisk(e *store.LogEntry) int {
	if e == nil {
		return RiskAudit
	}
	base, ok := eventRisk[e.Event]
	if !ok {
		if e.Category == "network" {
			return RiskFlow
		}
		base = RiskAudit
	}
	// 级别兜底只抬不压，且只对 warning 及以上生效：
	// info/notice 的抬升没有信息量（本来 base 就是 2），反而会让流水类凭空变成审计级。
	if f, okf := riskFloor[strings.ToLower(e.Severity)]; okf && f > base && f >= RiskError {
		base = f
	}
	// 安全类日志被降级是常见事故：规则把 ssh 登录失败判成 info 时，
	// 至少要保住 4（低危），否则安全视图里一条都看不见。
	if base < RiskLow && hasTag(e, TagSecurity) && e.Severity != "info" && e.Severity != "debug" {
		base = RiskLow
	}
	return base
}

// hasTag 判断日志是否带某个用途标签（fields.tags 为逗号分隔串）。
func hasTag(e *store.LogEntry, tag string) bool {
	if e == nil || e.Fields == nil {
		return false
	}
	s, _ := e.Fields["tags"].(string)
	if s == "" {
		return false
	}
	for _, t := range strings.Split(s, ",") {
		if strings.TrimSpace(t) == tag {
			return true
		}
	}
	return false
}
