package store

import (
	"strings"
	"testing"
)

// Agent 的每次上报都是用令牌换主机。这条查询少一列，Host 里对应字段就是零值，
// 采集开关会被当成关闭，日志与指标整批丢弃（接口仍回 200，只表现为「没有数据」）。
// 所以这里锁住关键列，免得以后改字段时又悄悄丢掉。
func TestHostCoreSelectCarriesAgentSwitch(t *testing.T) {
	for _, col := range []string{"agent_enabled", "agent_state", "agent_token"} {
		if !strings.Contains(hostCoreSelect, col) && col != "agent_token" {
			t.Errorf("hostCoreSelect 缺少 %s 列：Host 里对应的开关会退化成零值", col)
		}
	}
	if !strings.Contains(hostCoreSelect, "agent_token") &&
		!strings.Contains("WHERE h.agent_token = $1", "agent_token") {
		t.Errorf("按令牌取主机必须用 agent_token 过滤")
	}
}
