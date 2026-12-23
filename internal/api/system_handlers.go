package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/archive"
	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/store"
)

// ---------- 本机（服务端所在宿主机）资源 ----------

// handleSystem 供侧栏常驻展示：CPU / 内存 / 数据盘使用率，5 秒轮询一次。
func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	if s.Host == nil {
		fail(w, http.StatusServiceUnavailable, "本机指标采集未启用")
		return
	}
	st := s.Host.Snapshot()
	ok(w, map[string]interface{}{
		"host":     st,
		"data_dir": s.DataDir,
		"uptime":   fmtUptime(st.UptimeSec),
	})
}

// healthPinger 是服务状态页对存储后端的探测契约。
type healthPinger interface{ Ping(context.Context) error }

type healthComponent struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func probeHealth(ctx context.Context, v interface{}) (bool, string) {
	p, ok := v.(healthPinger)
	if !ok {
		return true, "已就绪"
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := p.Ping(c); err != nil {
		return false, err.Error()
	}
	return true, "连接正常"
}

// handleSystemHealth 服务状态页：宿主机资源占用 + 各组件服务健康度。
func (s *Server) handleSystemHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	resources := map[string]interface{}{}
	if s.Host != nil {
		st := s.Host.Snapshot()
		resources = map[string]interface{}{
			"hostname": st.Hostname, "cores": st.Cores, "uptime_s": st.UptimeSec,
			"cpu_pct": st.CPUPct, "mem_pct": st.MemPct,
			"net_pct": st.NetPct, "net_rx_bps": st.NetRxBps, "net_tx_bps": st.NetTxBps,
			"mem_total": st.MemTotal, "mem_used": st.MemUsed,
			"disk_pct": st.DiskPct, "disk_total": st.DiskTotal, "disk_used": st.DiskUsed,
			"disk_mount": st.DiskMount,
			"disk_read_bps": st.DiskReadBps, "disk_write_bps": st.DiskWriteBps,
			"disk_ref_bps": st.DiskRefBps, "disk_io_media": st.DiskIOMedia, "disk_io_pct": st.DiskIOPct,
		}
	}

	services := []healthComponent{}
	add := func(name string, healthy bool, detail string) {
		status := "正常"
		if !healthy {
			status = "异常"
		}
		services = append(services, healthComponent{Name: name, Status: status, Detail: detail})
	}

	// 能响应这个请求，说明 Web 服务本身正常。
	add("Web 服务", true, "管理控制台运行中")
	if s.Syslog != nil && s.Syslog.Stats().Enabled {
		add("接入服务", true, "日志接收通道已监听")
	} else {
		add("接入服务", false, "日志接收通道未启动")
	}
	if ps, err := s.Store.ParseRuleStats(ctx); err == nil && ps.Enabled > 0 {
		add("规则服务", true, fmt.Sprintf("%d 条规则已生效", ps.Enabled))
	} else {
		detail := "规则引擎未就绪"
		if err != nil {
			detail = err.Error()
		}
		add("规则服务", false, detail)
	}
	if s.Events != nil {
		add("事件服务", true, "订阅引擎运行中")
	} else {
		add("事件服务", false, "订阅引擎未启动")
	}
	if s.Engine != nil {
		add("告警服务", true, "告警引擎运行中")
	} else {
		add("告警服务", false, "告警引擎未启动")
	}
	add("中间件服务", s.Fwd != nil || s.Events != nil, "内部队列与调度正常")
	if healthy, detail := probeHealth(ctx, s.Store); healthy {
		add("管理数据库", true, detail)
	} else {
		add("管理数据库", false, detail)
	}
	if healthy, detail := probeHealth(ctx, s.Logs); healthy {
		add("日志数据库", true, detail)
	} else {
		add("日志数据库", false, detail)
	}
	if s.Arc != nil {
		add("归档服务", true, "归档任务调度正常")
	} else {
		add("归档服务", false, "归档目录未配置")
	}
	if s.Col != nil {
		add("采集服务", true, "外部数据源采集中")
	} else {
		add("采集服务", true, "未启用外部数据源采集")
	}

	ok(w, map[string]interface{}{
		"resources": resources, "services": services,
		"version": s.Version, "updated_at": time.Now(),
	})
}

// handleStorage 归档页顶部的容量水位。
func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	info, err := s.Store.StorageInfo(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]interface{}{"storage": info}
	if s.Host != nil {
		out["host"] = s.Host.Snapshot()
	}
	if s.Arc != nil {
		out["archive_dir"] = s.Arc.Dir
	}
	arcOn, arcAfter, _ := s.archiveConfig(r)
	out["archive_enabled"] = arcOn
	out["archive_after_days"] = arcAfter
	ok(w, out)
}

func (s *Server) archiveConfig(r *http.Request) (bool, int, int) {
	return s.archiveConfigCtx(r.Context())
}

func (s *Server) archiveConfigCtx(ctx context.Context) (bool, int, int) {
	on, after, retention := false, 30, 7
	if raw, err := s.Store.GetSetting(ctx, "archive_enabled"); err == nil {
		var v struct {
			V bool `json:"v"`
		}
		if jsonUnmarshal(raw, &v) == nil {
			on = v.V
		}
	}
	if raw, err := s.Store.GetSetting(ctx, "archive_after_days"); err == nil {
		var v struct {
			V int `json:"v"`
		}
		if jsonUnmarshal(raw, &v) == nil && v.V >= 1 {
			after = v.V
		}
	}
	if raw, err := s.Store.GetSetting(ctx, "retention_days"); err == nil {
		var v struct {
			V int `json:"v"`
		}
		if jsonUnmarshal(raw, &v) == nil && v.V >= 1 {
			retention = v.V
		}
	}
	// 社区版在线留存上限 30 天：归档后删在线数据也不能越过这条线。
	retention, _ = license.ClampRetention(s.Lic.Current().Edition, retention, 0)
	return on, after, retention
}

// archiveKeepOnline 默认保留在线日志：归档是生成离线副本，不删在线数据。
// 只有用户明确关掉「在线/离线共存」时才走旧的「导出后删除」模式。
func (s *Server) archiveKeepOnline(ctx context.Context) bool {
	keep := true
	if raw, err := s.Store.GetSetting(ctx, "archive_keep_online"); err == nil {
		var v struct {
			V bool `json:"v"`
		}
		if jsonUnmarshal(raw, &v) == nil {
			keep = v.V
		}
	}
	return keep
}

// ---------- 日志归档 ----------

func (s *Server) handleArchives(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ArchiveList(r.Context(), queryInt(r, "limit", 120))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	files, bytes, rawBytes, rows, _ := s.Store.ArchiveSum(r.Context())
	ok(w, map[string]interface{}{
		"items": list, "files": files, "bytes": bytes, "raw_bytes": rawBytes, "rows": rows,
		"job": s.arcJobState(),
		"dir": s.arcDir(),
	})
}

// handleArchiveDays 把「在线每日数据」与「已归档记录」合并成一张表的数据源。
// 在线侧按天统计条数与原文字节；归档侧取 log_archives，同一天两边都有时合并展示。
func (s *Server) handleArchiveDays(w http.ResponseWriter, r *http.Request) {
	type dayItem struct {
		Day     string         `json:"day"`
		Rows    int64          `json:"rows"`    // 在线条数
		Bytes   int64          `json:"bytes"`   // 在线原文字节（估算）
		Archive *store.Archive `json:"archive,omitempty"`
		Status  string         `json:"status"`  // online | done | exporting | failed
		Online  bool           `json:"online"`  // 在线库有数据
		Offline bool           `json:"offline"` // 已有离线归档文件
	}
	items := []dayItem{}
	arcs, err := s.Store.ArchiveList(r.Context(), 400)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	amap := map[string]*store.Archive{}
	for _, a := range arcs {
		amap[a.Day] = a
	}

	addOnline := func(day string, rows, bytes int64) {
		it := dayItem{Day: day, Rows: rows, Bytes: bytes, Status: "online", Online: rows > 0}
		if a := amap[day]; a != nil {
			it.Archive = a
			it.Status = a.Status
			it.Offline = a.Status == "done"
			delete(amap, day)
		}
		items = append(items, it)
	}

	if s.Arc != nil && s.Arc.CH != nil {
		stats, err := s.Arc.CH.DailyStats(r.Context(), queryInt(r, "limit", 60))
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, d := range stats {
			addOnline(d.Day, d.Rows, d.Bytes)
		}
	} else {
		stats, err := s.Store.DailyStats(r.Context(), queryInt(r, "limit", 60))
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, d := range stats {
			addOnline(d.Day, d.Rows, d.Bytes)
		}
	}
	// 已归档且在线已清空的日期仍要出现在表里（否则看不到历史归档）
	for day, a := range amap {
		items = append(items, dayItem{Day: day, Archive: a, Status: a.Status, Offline: a.Status == "done"})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Day > items[j].Day })

	// 汇总：在线大小来自日志后端全表统计，离线大小来自归档记录，不受列表 limit 影响。
	var onlineRows, onlineBytes int64
	if s.Arc != nil && s.Arc.CH != nil {
		onlineRows, onlineBytes, err = s.Arc.CH.DailyTotals(r.Context())
	} else {
		onlineRows, onlineBytes, err = s.Store.DailyTotals(r.Context())
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, offlineBytes, offlineRaw, offlineRows, _ := s.Store.ArchiveSum(r.Context())
	ok(w, map[string]interface{}{
		"items": items, "job": s.arcJobState(),
		"online_rows": onlineRows, "online_bytes": onlineBytes,
		"offline_rows": offlineRows, "offline_bytes": offlineBytes, "offline_raw_bytes": offlineRaw,
		"keep_online": s.archiveKeepOnline(r.Context()),
	})
}

func (s *Server) arcDir() string {
	if s.Arc == nil {
		return ""
	}
	return s.Arc.Dir
}

// handleArchiveRun 手动触发一次归档；真正的导出在后台跑，避免 HTTP 超时。
func (s *Server) handleArchiveRun(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Arc == nil {
		fail(w, http.StatusBadRequest, "归档目录未配置")
		return
	}
	var in struct {
		Days        int    `json:"days"`         // 归档 N 天前的数据，缺省取设置
		MaxChunks   int    `json:"max_days"`     // 本次最多处理多少天
		ForceCutoff *int   `json:"cutoff_days"`  // 直接指定截止天数（忽略设置）
		Day         string `json:"day"`          // 直接归档指定某天（页面每日数据里的「归档」按钮）
	}
	_ = readJSON(r, &in)
	if in.Day != "" {
		if _, err := time.ParseInLocation("2006-01-02", in.Day, time.Local); err != nil {
			fail(w, http.StatusBadRequest, "日期格式不正确，应为 YYYY-MM-DD")
			return
		}
		if !s.arcStart() {
			fail(w, http.StatusConflict, "已有归档任务在运行，请稍后再试")
			return
		}
		user := currentUser(r).Username
		ip := clientIP(r)
		keepOnline := s.archiveKeepOnline(r.Context())
		go func() {
			defer s.arcDone()
			bg, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
			defer cancel()
			res, err := s.Arc.RunDay(bg, in.Day, keepOnline)
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			results := []archive.Result{}
			if err == nil {
				results = append(results, res)
			}
			s.arcFinish(results, msg)
			s.Store.Audit(bg, user, "archive.run", ip, map[string]interface{}{
				"day": in.Day, "rows": res.Rows, "error": msg, "keep_online": keepOnline,
			})
		}()
		ok(w, map[string]interface{}{"message": "已开始归档", "day": in.Day, "keep_online": keepOnline})
		return
	}
	_, after, retention := s.archiveConfig(r)
	if in.ForceCutoff != nil && *in.ForceCutoff > 0 {
		after = *in.ForceCutoff
	}
	if in.Days > 0 {
		after = in.Days
	}
	if after < 1 {
		fail(w, http.StatusBadRequest, "归档天数必须大于 0")
		return
	}
	maxDays := in.MaxChunks
	if maxDays <= 0 || maxDays > 90 {
		maxDays = 10
	}
	if !s.arcStart() {
		fail(w, http.StatusConflict, "已有归档任务在运行，请稍后再试")
		return
	}
	cutoff := time.Now().AddDate(0, 0, -after)
	user := currentUser(r).Username
	ip := clientIP(r)
	keepOnline := s.archiveKeepOnline(r.Context())
	// 用独立 context：HTTP 请求结束（或客户端断开）不应该中断导出
	go func() {
		defer s.arcDone()
		bg, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
		defer cancel()
		res, err := s.Arc.Run(bg, cutoff, maxDays, keepOnline)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		s.arcFinish(res, msg)
		if len(res) > 0 || err != nil {
			s.Store.Audit(bg, user, "archive.run", ip, map[string]interface{}{
				"days": len(res), "error": msg, "retention": retention, "keep_online": keepOnline,
			})
		}
	}()
	ok(w, map[string]interface{}{"message": "已开始归档", "cutoff_days": after, "keep_online": keepOnline})
}

func (s *Server) handleArchiveDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a, err := s.Store.ArchiveByID(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "归档记录不存在")
		return
	}
	if s.Arc != nil && a.Path != "" {
		if err := s.Arc.Remove(a.Path); err != nil {
			fail(w, http.StatusInternalServerError, "删除文件失败: "+err.Error())
			return
		}
	}
	_ = s.Store.ArchiveDelete(r.Context(), id)
	s.Store.Audit(r.Context(), currentUser(r).Username, "archive.delete", clientIP(r),
		map[string]interface{}{"day": a.Day, "rows": a.Rows})
	ok(w, map[string]string{"message": "归档文件已删除"})
}

func (s *Server) handleArchiveDownload(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a, err := s.Store.ArchiveByID(r.Context(), id)
	if err != nil || a.Path == "" {
		fail(w, http.StatusNotFound, "归档记录不存在")
		return
	}
	full, err := s.Arc.Open(a.Path)
	if err != nil {
		fail(w, http.StatusNotFound, "归档文件已被移走或删除")
		return
	}
	defer full.Close()
	name := strings.ReplaceAll(a.Path, "/", "_")
	if strings.HasSuffix(a.Path, ".zst") {
		w.Header().Set("Content-Type", "application/zstd")
	} else {
		w.Header().Set("Content-Type", "application/gzip")
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(w, r, name, a.CreatedAt, full)
}

// handleArchiveRestore 把归档文件恢复回在线日志库。
// 先清掉该天现有日志再导入，重复执行是幂等的，不会产生重复日志。
func (s *Server) handleArchiveRestore(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Arc == nil {
		fail(w, http.StatusBadRequest, "归档目录未配置")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a, err := s.Store.ArchiveByID(r.Context(), id)
	if err != nil || a.Status != "done" || a.Path == "" {
		fail(w, http.StatusNotFound, "归档记录不存在或尚未完成")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	rows, err := s.Arc.Restore(ctx, a)
	if err != nil {
		fail(w, http.StatusInternalServerError, "恢复失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "archive.restore", clientIP(r),
		map[string]interface{}{"day": a.Day, "rows": rows})
	ok(w, map[string]interface{}{"message": "归档已恢复", "day": a.Day, "rows": rows})
}

// ---------- 任务状态 ----------

func (s *Server) arcJobState() map[string]interface{} {
	s.arcMu.Lock()
	defer s.arcMu.Unlock()
	out := map[string]interface{}{
		"running": s.arcRunning,
		"last":    s.arcLast,
		"error":   s.arcErr,
	}
	if !s.arcLastAt.IsZero() {
		out["last_at"] = s.arcLastAt
	}
	if s.arcRunning {
		out["elapsed"] = int(time.Since(s.arcSince).Seconds())
	}
	return out
}

func (s *Server) arcStart() bool {
	s.arcMu.Lock()
	defer s.arcMu.Unlock()
	if s.arcRunning {
		return false
	}
	s.arcRunning = true
	s.arcSince = time.Now()
	s.arcErr = ""
	return true
}

func (s *Server) arcDone() {
	s.arcMu.Lock()
	s.arcRunning = false
	s.arcMu.Unlock()
}

func (s *Server) arcFinish(res []archive.Result, errMsg string) {
	s.arcMu.Lock()
	defer s.arcMu.Unlock()
	s.arcLastAt = time.Now()
	s.arcLast = res
	if errMsg != "" {
		s.arcErr = errMsg
	}
}

func fmtUptime(sec uint64) string {
	d := time.Duration(sec) * time.Second
	if d < time.Minute {
		return "刚刚启动"
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d 小时 %d 分", hours, mins)
	}
	return fmt.Sprintf("%d 分钟", mins)
}
