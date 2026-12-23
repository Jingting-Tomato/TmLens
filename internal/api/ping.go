package api

import "net/http"

// handlePing 是最小化的公开健康检查：服务端命令行（tmlens status）和 Agent
// 命令行（tmagent status）用它确认「服务在监听、版本与授权是否正常」。
// 只返回版本、版本类型、启动时间这类非敏感信息，不涉及任何主机或日志数据。
func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	edition, maxHosts := "", 0
	if s.Lic != nil {
		edition = s.Lic.Current().Edition
		maxHosts = s.Lic.Current().MaxHosts
	}
	ok(w, map[string]interface{}{
		"ok":         true,
		"name":       "TmLens 日志监控平台",
		"version":    s.Version,
		"edition":    edition,
		"max_hosts":  maxHosts,
		"backend":    s.Backend,
		"started_at": s.StartedAt,
	})
}
