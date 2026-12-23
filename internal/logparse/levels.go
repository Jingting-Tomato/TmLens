package logparse

// 两套可展示等级口径：Log-Level（日志等级 0-7）与 Sec-Level（安全等级 0-4）。
//
// 日志等级严格对齐 syslog 八级（debug/info/notice/warn/error/crit/alert/emerg），
// 用中文名从 L0 起共八级：调试/信息/提示 + 低级/中级/高级/重大/紧急风险。
// L0-L2 都归行为审计（Sec 0）；L3-L7 依次对应低/中/高/紧急告警（L6/L7 同归紧急）。
//
// 为什么和 risk(0-7) 并存：risk 是全站筛选/订阅/告警沿用的内部刻度，牵一发动全身；
// 新口径只按用户要求落在「解析规则库」与「日志详情」两处，内部继续用 risk 排序，
// 由下面的映射表互转，保证三套口径始终同增同减、不会出现倒挂。
//
// 规则库里每条规则自带「安全等级」开关 sec_enabled：
//   - 关闭：日志只做日志等级，详情里完全不出现安全等级；
//   - 开启：日志带 sec_on，安全等级直接按日志等级推导，规则不能另指定一档。

const (
	LogDebug     = 0 // 调试日志
	LogInfo      = 1 // 信息日志
	LogNotice    = 2 // 提示日志
	LogLow       = 3 // 低级风险
	LogMedium    = 4 // 中级风险
	LogHigh      = 5 // 高级风险
	LogMajor     = 6 // 重大风险
	LogEmergency = 7 // 紧急风险
)

// LogLevelNames 是 0-7 的中文名，规则库下拉与详情展示共用。
var LogLevelNames = []string{"调试日志", "信息日志", "提示日志", "低级风险", "中级风险", "高级风险", "重大风险", "紧急风险"}

const (
	SecAudit    = 0 // 行为审计
	SecLow      = 1 // 低危告警
	SecMedium   = 2 // 中危告警
	SecHigh     = 3 // 高危告警
	SecCritical = 4 // 紧急告警
)

// SecLevelNames 是 0-4 的中文名。
var SecLevelNames = []string{"行为审计", "低危告警", "中危告警", "高危告警", "紧急告警"}

// riskToLog 把内部 risk(0-7) 折到日志等级(0-7)。
// 0 流水与 1 调试都归「调试日志」；2 审计归「信息日志」；3 异常归「提示日志」；
// 4/5/6 依次对应低级/中级/高级风险；7 灾难对应紧急风险。
// 内部只有 8 档 risk，L6（重大风险）由 syslog alert 原文或规则显式指定。
var riskToLog = [8]int{0, 0, 1, 2, 3, 4, 5, 7}

// logToSec / secToLog 是用户给的兜底映射：只有一侧有值时，用它们补出另一侧。
// L0-L2 都归行为审计；L3-L7 依次对应低/中/高/紧急告警（L6/L7 同归紧急）。
var logToSec = [8]int{0, 0, 0, 1, 2, 3, 4, 4}
var secToLog = [5]int{2, 3, 4, 5, 6}

// logToRisk 把规则上显式指定的日志等级(0-7)折回内部 risk(0-7)，
// 让列表/筛选/订阅/告警继续按老口径工作，无需本轮改动。
// L6（重大）与 L7（紧急）共用 risk 7 最高档。
var logToRisk = [8]int{0, 2, 3, 4, 5, 6, 7, 7}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// RiskToLogLevel 把内部 risk 转成日志等级。
func RiskToLogLevel(r int) int { return riskToLog[clamp(r, 0, 7)] }

// LogToRisk 把日志等级折回内部 risk。
func LogToRisk(l int) int { return logToRisk[clamp(l, 0, 7)] }

// LogToSecLevel 日志等级 → 默认安全等级。
func LogToSecLevel(l int) int { return logToSec[clamp(l, 0, 7)] }

// SecToLogLevel 安全等级 → 默认日志等级。
func SecToLogLevel(s int) int { return secToLog[clamp(s, 0, 4)] }

func LogLevelName(l int) string {
	l = clamp(l, 0, 7)
	return LogLevelNames[l]
}

func SecLevelName(s int) string {
	s = clamp(s, 0, 4)
	return SecLevelNames[s]
}
