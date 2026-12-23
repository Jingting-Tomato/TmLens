package store

import (
	"testing"

	"github.com/loglens/loglens/internal/agent/settings"
)

// 只改一项时要保住其它项：现场就是因为「只下发分区白名单」把日志路径清空了。
func TestMergeAgentConfigKeepsUntouchedFields(t *testing.T) {
	base := settings.Defaults()
	base.LogPaths = []string{"/var/log/syslog", "/var/log/auth.log"}
	base.IntervalSec = 7
	base.Breaker.CPUPct = 85

	got := mergeAgentConfig(base, map[string]any{"disk_mounts": []any{"/", "/data"}})
	if len(got.LogPaths) != 2 || got.LogPaths[0] != "/var/log/syslog" {
		t.Errorf("日志路径被清掉了：%v", got.LogPaths)
	}
	if got.IntervalSec != 7 || got.Breaker.CPUPct != 85 {
		t.Errorf("其它字段被改动：interval=%d cpu=%v", got.IntervalSec, got.Breaker.CPUPct)
	}
	if len(got.DiskMounts) != 2 || got.DiskMounts[1] != "/data" {
		t.Errorf("白名单没合并进来：%v", got.DiskMounts)
	}
}

// 显式清空仍然有效：用户真把路径删完，要能保存。
func TestMergeAgentConfigExplicitClear(t *testing.T) {
	base := settings.Defaults()
	base.LogPaths = []string{"/var/log/syslog"}
	got := mergeAgentConfig(base, map[string]any{"log_paths": []any{}})
	if len(got.LogPaths) != 0 {
		t.Errorf("显式清空没生效：%v", got.LogPaths)
	}
}

// 动作类参数（probe 的 paths、upgrade 的 url）不能被写进采集配置。
func TestMergeAgentConfigIgnoresUnknownKeys(t *testing.T) {
	base := settings.Defaults()
	got := mergeAgentConfig(base, map[string]any{"paths": []any{"/tmp/x"}, "url": "http://x"})
	if len(got.LogPaths) != 0 {
		t.Errorf("未知键不该影响配置：%v", got.LogPaths)
	}
}
