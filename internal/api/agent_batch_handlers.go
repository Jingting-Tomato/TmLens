package api

import (
	"net/http"
	"strconv"
)

// handleAgentBatch 对多台 Agent 主机批量下发同一操作：upgrade / stop / uninstall。
// stop 用采集开关实现（服务端立即不再接收该主机的日志与指标，Agent 进程仍在，
// 可随时恢复）；upgrade / uninstall 走指令队列，等 Agent 心跳拉取执行。
// 只处理 mode=agent 的主机，缺包或无效主机单独计入 skipped，不影响其余主机。
func (s *Server) handleAgentBatch(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		HostIDs []string `json:"host_ids"`
		Action  string   `json:"action"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	switch in.Action {
	case "upgrade", "restart", "stop", "uninstall":
	default:
		fail(w, http.StatusBadRequest, "不支持的批量操作")
		return
	}
	if len(in.HostIDs) == 0 {
		fail(w, http.StatusBadRequest, "请先选择主机")
		return
	}
	if len(in.HostIDs) > 500 {
		fail(w, http.StatusBadRequest, "单次最多处理 500 台主机")
		return
	}

	user := currentUser(r).Username
	done, skipped, failed := 0, 0, 0
	for _, id := range in.HostIDs {
		h, err := s.Store.GetHost(r.Context(), id)
		if err != nil || h.Mode != "agent" {
			skipped++
			continue
		}
		switch in.Action {
		case "stop":
			if err := s.Store.SetHostAgentEnabled(r.Context(), id, false); err != nil {
				failed++
				continue
			}
		case "upgrade", "restart", "uninstall":
			payload := map[string]any{}
			if in.Action == "upgrade" {
				rel := s.resolveAgentRelease(r, h.OSName, h.OS, h.Arch)
				if !rel.Available {
					// 该平台的包还没构建，跳过这台而不是下一条永远无法执行的指令
					skipped++
					continue
				}
				payload["url"] = agentDownloadURL(r, rel.File)
				if rel.Version != "" {
					payload["version"] = rel.Version
				}
			}
			if _, err := s.Store.EnqueueAgentTask(r.Context(), id, in.Action, payload, user); err != nil {
				failed++
				continue
			}
		}
		done++
	}
	s.Store.Audit(r.Context(), user, "agent.batch."+in.Action, clientIP(r),
		map[string]interface{}{"done": done, "skipped": skipped, "failed": failed, "hosts": in.HostIDs})

	label := map[string]string{"upgrade": "升级", "restart": "重启", "stop": "停止采集", "uninstall": "卸载"}[in.Action]
	msg := "已对 " + strconv.Itoa(done) + " 台主机下发" + label
	if skipped > 0 {
		msg += "，" + strconv.Itoa(skipped) + " 台跳过（非 Agent 接入或平台未备好对应包）"
	}
	if failed > 0 {
		msg += "，" + strconv.Itoa(failed) + " 台失败"
	}
	ok(w, map[string]interface{}{
		"done": done, "skipped": skipped, "failed": failed, "message": msg,
	})
}
