package api

import (
	"context"
	"net/http"

	"github.com/loglens/loglens/internal/agent/settings"
)

// agent_defaults 存放平台级的 Agent 默认配置（采集项 + 熔断保护）。
// 新装 Agent 的安装脚本从这里取值，已注册的 Agent 由「下发到全部」生成 config 指令。
const settingAgentDefaults = "agent_defaults"

// agentDefaults 读取默认配置；没存过或解析失败时返回出厂值。
func (s *Server) agentDefaults(ctx context.Context) settings.Agent {
	cfg := settings.Defaults()
	raw, err := s.Store.GetSetting(ctx, settingAgentDefaults)
	if err != nil {
		return cfg
	}
	var v struct {
		V settings.Agent `json:"v"`
	}
	if jsonUnmarshal(raw, &v) != nil {
		return cfg
	}
	cfg = v.V
	cfg.Normalize()
	return cfg
}

// saveAgentDefaults 校验并落库，返回规范化后的配置。
func (s *Server) saveAgentDefaults(ctx context.Context, cfg settings.Agent) settings.Agent {
	cfg.Normalize()
	_ = s.Store.SetSetting(ctx, settingAgentDefaults, map[string]interface{}{"v": cfg})
	return cfg
}

// agentConfigFor 取某台主机当前生效的 Agent 配置：优先主机副本，其次平台默认。
func (s *Server) agentConfigFor(ctx context.Context, hostID string) settings.Agent {
	if cfg, ok, err := s.Store.GetHostAgentConfig(ctx, hostID); err == nil && ok {
		return cfg
	}
	return s.agentDefaults(ctx)
}

// handleAgentDefaultsApply 把当前默认配置下发给所有 Agent 接入的主机。
// 主机离线时指令会排队，Agent 上线后第一次心跳即拉取执行。
func (s *Server) handleAgentDefaultsApply(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	cfg := s.agentDefaults(r.Context())
	payload := cfg.Payload()

	hosts, err := s.Store.ListHosts(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	queued, offline := 0, 0
	for _, h := range hosts {
		if h.Mode != "agent" {
			continue
		}
		// 每台主机都留一份生效副本，页面据此回填，不再依赖指令历史。
		merged, err := s.Store.MergeHostAgentConfig(r.Context(), h.ID, cfg, payload)
		if err != nil {
			continue
		}
		if _, err := s.Store.EnqueueAgentTask(r.Context(), h.ID, "config", merged.Payload(), currentUser(r).Username); err != nil {
			continue
		}
		queued++
		if h.Status != "online" {
			offline++
		}
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "agent.defaults.apply", clientIP(r),
		map[string]interface{}{"queued": queued})
	ok(w, map[string]interface{}{
		"queued": queued, "offline": offline,
		"message": "配置已下发，Agent 会在下次心跳时拉取并重启生效",
	})
}
