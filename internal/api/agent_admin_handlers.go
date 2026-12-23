package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// handleHostAgent 返回主机的 Agent 信息与指令历史，供「主机详情 → Agent 管理」面板使用。
func (s *Server) handleHostAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	tasks, _ := s.Store.ListAgentTasks(r.Context(), id)
	if tasks == nil {
		tasks = []*store.AgentTask{}
	}
	// 一并给出平台这边备好的 Agent 包：前端据此决定要不要显示「升级」，
	// 以及升级时下发的下载地址（不再让用户手填 URL 或上传文件）。
	rel := s.resolveAgentRelease(r, h.OSName, h.OS, h.Arch)
	// 当前生效配置一并返回：指令历史有长度上限，页面不能拿「最近一条 config」
	// 当唯一依据，否则那条记录被挤出列表后，页面会把日志路径当成空。
	ok(w, map[string]interface{}{
		"host": h, "tasks": tasks, "agent_release": rel,
		"config": s.agentConfigFor(r.Context(), id).Payload(),
	})
}

// handleHostAgentTaskCreate 下发一条指令（config / restart / upgrade / uninstall）。
func (s *Server) handleHostAgentTaskCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	if h.Mode != "agent" {
		fail(w, http.StatusBadRequest, "该主机不是 Agent 接入，无法下发指令")
		return
	}
	var in struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	switch in.Type {
	case "config", "restart", "upgrade", "uninstall", "probe":
	default:
		fail(w, http.StatusBadRequest, "不支持的指令类型")
		return
	}
	if in.Payload == nil {
		in.Payload = map[string]any{}
	}
	if in.Type == "config" {
		// 只带上被改动的字段也没关系：以主机当前生效配置为底合并，
		// 下发的始终是完整配置，避免「改个分区白名单」顺手把日志路径清空。
		merged, err := s.Store.MergeHostAgentConfig(r.Context(), id, s.agentConfigFor(r.Context(), id), in.Payload)
		if err != nil {
			fail(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		in.Payload = merged.Payload()
	}
	if in.Type == "upgrade" {
		// 升级包就在平台本机（release 目录），由服务端补全地址与目标版本，
		// 前端不需要用户填 URL、也不需要再上传一次文件。
		rel := s.resolveAgentRelease(r, h.OSName, h.OS, h.Arch)
		if !rel.Available {
			fail(w, http.StatusBadRequest, "平台还没有备好 "+rel.Platform+" 的 Agent 包，请先在服务端构建 Agent")
			return
		}
		if _, ok := in.Payload["url"]; !ok {
			in.Payload["url"] = agentDownloadURL(r, rel.File)
		}
		if _, ok := in.Payload["version"]; !ok && rel.Version != "" {
			in.Payload["version"] = rel.Version
		}
	}
	t, err := s.Store.EnqueueAgentTask(r.Context(), id, in.Type, in.Payload, currentUser(r).Username)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "agent.task."+in.Type, clientIP(r),
		map[string]interface{}{"host_id": id, "task_id": t.ID})
	ok(w, map[string]interface{}{"task": t, "message": "指令已下发，等待 Agent 心跳拉取执行"})
}

// handleHostAgentTaskGet 返回单条指令状态与结果。
// 路径测试 / 升级这类异步指令需要前端轮询，单独查一条避免整份配置被反复重载。
func (s *Server) handleHostAgentTaskGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	taskID, err := strconv.ParseInt(r.PathValue("taskId"), 10, 64)
	if err != nil {
		fail(w, http.StatusBadRequest, "无效的指令 ID")
		return
	}
	t, err := s.Store.GetAgentTask(r.Context(), id, taskID)
	if err != nil {
		fail(w, http.StatusNotFound, "指令不存在")
		return
	}
	ok(w, t)
}

// handleHostAgentEnabled 开关某台主机的 Agent 采集：关闭后服务端丢弃该主机的日志与指标，
// Agent 进程继续运行、心跳照常，随时可以再打开。
func (s *Server) handleHostAgentEnabled(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id := r.PathValue("id")
	if _, err := s.Store.GetHost(r.Context(), id); err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := s.Store.SetHostAgentEnabled(r.Context(), id, in.Enabled); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "agent.toggle", clientIP(r),
		map[string]interface{}{"host_id": id, "enabled": in.Enabled})
	msg := "Agent 采集已开启"
	if !in.Enabled {
		msg = "Agent 采集已关闭，服务端不再接收这台主机的日志与指标"
	}
	ok(w, map[string]interface{}{"agent_enabled": in.Enabled, "message": msg})
}

// handleHostAgentCollectConfig 返回该 Agent 主机可配置的采集项：
// 分区/网口清单来自最近一次采集的明细快照，当前白名单来自平台保存值（空=采集全部）。
func (s *Server) handleHostAgentCollectConfigGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	if h.Mode != "agent" {
		fail(w, http.StatusBadRequest, "只有 Agent 接入的主机才能配置采集项")
		return
	}
	filter, err := s.Store.GetAgentCollectFilter(r.Context(), id)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	details, ts, _ := s.Store.LatestDetails(r.Context(), id)
	disks, ifaces := []map[string]interface{}{}, []map[string]interface{}{}
	if details != nil {
		for _, d := range details.Disks {
			disks = append(disks, map[string]interface{}{
				"mount": d.Mount, "device": d.Device, "fstype": d.FSType,
				"total": d.Total, "used_pct": d.UsedPct,
			})
		}
		for _, x := range details.Interfaces {
			// 历史样本里 addrs 可能是对象或被二次编码的 JSON 串，统一取出地址文本。
			addrs := make([]string, 0, len(x.Addrs))
			for _, a := range x.Addrs {
				a = strings.TrimSpace(a)
				if strings.HasPrefix(a, "{") {
					var o struct {
						Addr string `json:"addr"`
					}
					if jsonUnmarshal([]byte(a), &o) == nil && o.Addr != "" {
						a = o.Addr
					}
				}
				if a != "" {
					addrs = append(addrs, a)
				}
			}
			ifaces = append(ifaces, map[string]interface{}{
				"name": x.Name, "mac": x.MAC, "state": x.State, "addrs": addrs,
			})
		}
	}
	ok(w, map[string]interface{}{
		"host_id": id, "hostname": h.Hostname, "online": h.Status == "online",
		"disks": disks, "interfaces": ifaces, "sample_ts": ts,
		"disk_mounts": filter.DiskMounts, "selected_interfaces": filter.Interfaces,
		"all_disks": len(filter.DiskMounts) == 0, "all_interfaces": len(filter.Interfaces) == 0,
		"system_disks": filter.SystemDisks, "admin_ifaces": filter.AdminIfaces,
		"roles_set": filter.RolesSet,
	})
}

// handleHostAgentCollectRoles 保存「系统分区 / 管理网口」标签。
// 只是平台侧的业务分类，不下发指令，改完立刻生效，不会重启 Agent。
func (s *Server) handleHostAgentCollectRoles(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	if h.Mode != "agent" {
		fail(w, http.StatusBadRequest, "只有 Agent 接入的主机才能配置采集项")
		return
	}
	var in struct {
		SystemDisks []string `json:"system_disks"`
		AdminIfaces []string `json:"admin_ifaces"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.SystemDisks == nil {
		in.SystemDisks = []string{}
	}
	if in.AdminIfaces == nil {
		in.AdminIfaces = []string{}
	}
	// 标签只能打在最近一次采集里真实存在的分区/网口上，避免改名后留下无效项。
	details, _, _ := s.Store.LatestDetails(r.Context(), id)
	knownDisks, knownIfaces := map[string]bool{}, map[string]bool{}
	if details != nil {
		for _, d := range details.Disks {
			knownDisks[d.Mount] = true
		}
		for _, x := range details.Interfaces {
			knownIfaces[x.Name] = true
		}
	}
	for _, m := range in.SystemDisks {
		if !knownDisks[m] {
			fail(w, http.StatusBadRequest, "未在最近采集中找到分区 "+m)
			return
		}
	}
	for _, n := range in.AdminIfaces {
		if n == "lo" {
			fail(w, http.StatusBadRequest, "lo 是回环口，不能设为管理网口")
			return
		}
		if !knownIfaces[n] {
			fail(w, http.StatusBadRequest, "未在最近采集中找到网口 "+n)
			return
		}
	}
	if err := s.Store.SaveAgentCollectRoles(r.Context(), id, in.SystemDisks, in.AdminIfaces); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "agent.collect_roles", clientIP(r),
		map[string]interface{}{"host_id": id, "system_disks": in.SystemDisks, "admin_ifaces": in.AdminIfaces})
	ok(w, map[string]interface{}{"message": "系统分区 / 管理网口已保存"})
}

// handleHostAgentCollectConfigPut 保存白名单并向该主机下发 config 指令。
// disk_mounts/interfaces 传空数组表示恢复采集全部。
func (s *Server) handleHostAgentCollectConfigPut(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	if h.Mode != "agent" {
		fail(w, http.StatusBadRequest, "只有 Agent 接入的主机才能配置采集项")
		return
	}
	var in struct {
		DiskMounts []string `json:"disk_mounts"`
		Interfaces []string `json:"interfaces"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.DiskMounts == nil {
		in.DiskMounts = []string{}
	}
	if in.Interfaces == nil {
		in.Interfaces = []string{}
	}
	// 白名单必须来自最近一次采集，避免拼错挂载点/网卡名导致指标恒为 0。
	if len(in.DiskMounts) > 0 || len(in.Interfaces) > 0 {
		details, _, _ := s.Store.LatestDetails(r.Context(), id)
		knownDisks, knownIfaces := map[string]bool{}, map[string]bool{}
		if details != nil {
			for _, d := range details.Disks {
				knownDisks[d.Mount] = true
			}
			for _, x := range details.Interfaces {
				knownIfaces[x.Name] = true
			}
		}
		for _, m := range in.DiskMounts {
			if !knownDisks[m] {
				fail(w, http.StatusBadRequest, "未在最近采集中找到分区 "+m)
				return
			}
		}
		for _, n := range in.Interfaces {
			if !knownIfaces[n] {
				fail(w, http.StatusBadRequest, "未在最近采集中找到网口 "+n)
				return
			}
		}
	}
	if err := s.Store.SaveAgentCollectFilter(r.Context(), id, in.DiskMounts, in.Interfaces); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 分区/网口只是配置里的一项：合并后下发完整配置，
	// 否则 Agent 收到只带白名单的 config 会按「其余字段没给」处理（历史坑）。
	merged, err := s.Store.MergeHostAgentConfig(r.Context(), id, s.agentConfigFor(r.Context(), id),
		map[string]any{"disk_mounts": in.DiskMounts, "interfaces": in.Interfaces})
	if err != nil {
		fail(w, http.StatusInternalServerError, "配置已保存，但合并失败: "+err.Error())
		return
	}
	if _, err := s.Store.EnqueueAgentTask(r.Context(), id, "config", merged.Payload(), currentUser(r).Username); err != nil {
		fail(w, http.StatusInternalServerError, "配置已保存，但下发失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "agent.collect_config", clientIP(r),
		map[string]interface{}{"host_id": id, "disks": in.DiskMounts, "ifaces": in.Interfaces})
	ok(w, map[string]interface{}{
		"message": "配置已下发，Agent 下次心跳拉取后重启生效",
		"offline": h.Status != "online",
	})
}
