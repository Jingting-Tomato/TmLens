package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/loglens/loglens/internal/store"
)

func (s *Server) handleHosts(w http.ResponseWriter, r *http.Request) {
	// scope=all 用全量资产（含只发 syslog 的设备），供日志分析页的资产筛选；
	// 其余调用（主机监控页等）仍只给 Agent / SNMP 主机。
	allScopes := r.URL.Query().Get("scope") == "all"
	var hosts []*store.Host
	var err error
	if allScopes {
		hosts, err = s.Store.ListHostsAllModes(r.Context())
	} else {
		hosts, err = s.Store.ListHosts(r.Context())
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 只有资产台账里「主机监控」开关打开的主机才出现在主机监控页；
	// 关掉开关后这台机器立刻从列表消失，指标也不再被查看。
	// 日志分析页要的是「按哪台资产看日志」，不受这个开关约束。
	if !allScopes {
		hosts, err = s.Store.FilterMonitored(r.Context(), hosts)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	// 主机监控看到的名称必须与资产管理里的登记名一致。
	if err := s.Store.ApplyAssetDisplayNames(r.Context(), hosts); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 设备类型同样以资产台账为准：日志页资产筛选需要显示并支持按设备类型搜索。
	if devs, e := s.Store.AssetDeviceInfo(r.Context()); e == nil {
		for _, h := range hosts {
			if d, ok := devs[h.ID]; ok {
				h.DeviceType, h.DeviceNode = d.Type, d.Node
			}
		}
	}
	c := s.Lic.Current()
	// 额度口径必须与许可页、启用校验一致：used 取当前启用的资产台账数（实时口径）。
	used, err := s.Store.CountEnabledSources(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{
		"items": hosts, "total": len(hosts), "monitored": len(hosts),
		"license": map[string]interface{}{
			"edition": c.Edition, "max_hosts": c.MaxHosts,
			"used": used, "monitored": len(hosts),
		},
	})
}

func (s *Server) handleHostDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "主机不存在")
		return
	}
	if !store.IsMonitorMode(h.Mode) {
		fail(w, http.StatusNotFound, "该资产未安装 Agent，也未启用 SNMP，仅支持日志审计")
		return
	}
	if err := s.Store.ApplyAssetDisplayNames(r.Context(), []*store.Host{h}); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	details, ts, _ := s.Store.LatestDetails(r.Context(), id)
	alerts, _ := s.Store.ListAlerts(r.Context(), store.AlertQuery{HostID: id, Limit: 10})
	if alerts == nil {
		alerts = []*store.Alert{}
	}
	ok(w, map[string]interface{}{
		"host": h, "details": details, "sample_ts": ts, "alerts": alerts,
	})
}

func (s *Server) handleHostUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		Labels map[string]string `json:"labels"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := s.Store.SetHostLabels(r.Context(), r.PathValue("id"), in.Labels); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "host.update_labels", clientIP(r),
		map[string]interface{}{"host_id": r.PathValue("id")})
	ok(w, map[string]string{"message": "已更新"})
}

func (s *Server) handleHostDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id := r.PathValue("id")
	if err := s.Store.DeleteHost(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "host.delete", clientIP(r),
		map[string]interface{}{"host_id": id})
	ok(w, map[string]string{"message": "已删除，该主机占用的授权名额已释放"})
}

func (s *Server) handleHostMetrics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil || !store.IsMonitorMode(h.Mode) {
		fail(w, http.StatusNotFound, "该资产不支持主机监控")
		return
	}
	from, to := timeWindow(r, time.Hour)
	step := pickStep(from, to)
	// 实时视图要 10 秒粒度：允许前端显式指定 step（5s–6h），否则按窗口自动挑。
	if v := r.URL.Query().Get("step"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 5*time.Second && d <= 6*time.Hour {
			step = d
		}
	}
	series, err := s.Store.MetricSeries(r.Context(), id, from, to, step,
		h.MonitorDefaults.DiskMount, h.MonitorDefaults.IfaceName)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	details, ts, _ := s.Store.LatestDetails(r.Context(), id)
	ok(w, map[string]interface{}{
		"series": series, "step_s": int(step.Seconds()), "details": details, "sample_ts": ts,
		"monitor_defaults": h.MonitorDefaults, "from": from, "to": to,
	})
}

// handleHostMonitorDefaults 分别设置默认监控磁盘分区 / 网口。
// 空 value 表示恢复自识别；设置后列表、概况与历史曲线都按该默认项展示。
func (s *Server) handleHostMonitorDefaults(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id := r.PathValue("id")
	h, err := s.Store.GetHost(r.Context(), id)
	if err != nil || !store.IsMonitorMode(h.Mode) {
		fail(w, http.StatusNotFound, "该资产不支持主机监控")
		return
	}
	var in struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.Kind != "disk" && in.Kind != "iface" {
		fail(w, http.StatusBadRequest, "默认项类型只能是 disk 或 iface")
		return
	}
	// 手动值必须来自最新一次采集，避免拼错挂载点 / 网卡名导致指标恒为 0。
	if in.Value != "" {
		details, _, _ := s.Store.LatestDetails(r.Context(), id)
		if details == nil {
			details = &store.Details{}
		}
		found := false
		if in.Kind == "disk" {
			for _, x := range details.Disks {
				if x.Mount == in.Value {
					found = true
					break
				}
			}
		} else {
			for _, x := range details.Interfaces {
				if x.Name == in.Value {
					found = true
					break
				}
			}
		}
		if !found {
			fail(w, http.StatusBadRequest, "未在最新采集中找到该"+
				map[string]string{"disk": "磁盘挂载点", "iface": "网口"}[in.Kind])
			return
		}
	}
	if err := s.Store.SetHostMonitorDefault(r.Context(), id, in.Kind, in.Value); err != nil {
		if errors.Is(err, store.ErrInvalidMonitorKind) {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "host.monitor_defaults", clientIP(r),
		map[string]interface{}{"host_id": id, "kind": in.Kind, "value": in.Value})
	ok(w, map[string]string{"message": "默认监控项已更新"})
}
