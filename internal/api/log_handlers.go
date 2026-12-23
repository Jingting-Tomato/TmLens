package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	from, to := timeWindow(r, time.Hour)
	keyword := r.URL.Query().Get("q")
	content := r.URL.Query().Get("content")
	// 统一在这里解析搜索表达式：正则写错要回 400 并把原因说清楚，
	// 不能等到 ClickHouse 抛一句 match() 报错让人猜哪条正则不对。
	kwExpr, err := store.ParseSearchExpr(keyword, true)
	if err != nil {
		fail(w, http.StatusBadRequest, "关键词无效: "+err.Error())
		return
	}
	ctExpr, err := store.ParseSearchExpr(content, false)
	if err != nil {
		fail(w, http.StatusBadRequest, "内容过滤无效: "+err.Error())
		return
	}
	q := store.LogQuery{
		From: from, To: to,
		HostID:   r.URL.Query().Get("host_id"),
		Category: r.URL.Query().Get("category"),
		Severity: r.URL.Query().Get("severity"),
		Event:    strings.TrimSpace(r.URL.Query().Get("event")),
		Keyword:  keyword,
		KeywordExpr: kwExpr,
		Content:     content,
		ContentExpr: ctExpr,
		Source:   r.URL.Query().Get("source"),
		// 等级区间：risk_min / risk_max 都用 -1 表示该端不限（0 是合法值，表示「只要流水」）。
		// 两端传同一个数字就是「只看这一级」。
		RiskMin: queryInt(r, "risk_min", -1),
		RiskMax: queryInt(r, "risk_max", -1),
		View:    strings.TrimSpace(r.URL.Query().Get("view")),
		// 只看未解析日志：fields.parser=fallback，或没有 parser 且不是性能采样。
		// 性能采样本来就不走解析规则，不能算「解析失败」。
		Unparsed: queryBool(r, "unparsed"),
		// 忽略性能监控日志：勾选项，只在查询时排除 category=metric，不动入库数据。
		ExcludeMetric: queryBool(r, "exclude_metric"),
		// 原始日志（兜底解析）：parser=fallback 且无事件归类。
		Fallback: queryBool(r, "fallback"),
		// 安全等级筛选：0-4，-1 表示不限。
		SecLevel: queryInt(r, "sec_level", -1),
		Limit:    queryInt(r, "limit", 100),
		Offset:   queryInt(r, "offset", 0),
	}
	// host 参数用于「按一台机器看历史日志」：传 IP 或主机名都行，
	// 能查到台账记录时用 host_id 精确过滤（覆盖主机名对不上历史日志），
	// 同时保留主机名条件做 OR 兜底。
	if host := strings.TrimSpace(r.URL.Query().Get("host")); host != "" {
		q.Hostname = host
		if h, e := s.Store.HostByIP(r.Context(), host); e == nil && h != nil {
			q.HostID = h.ID
		} else if h, e := s.Store.HostByHostname(r.Context(), host); e == nil && h != nil {
			q.HostID = h.ID
		}
	}
	items, total, err := s.Logs.SearchLogs(r.Context(), q)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 资产名以资产管理台账为准：日志里固化的是 Agent 上报的机器名，
	// 改名后历史/新日志都要跟着台账走，和主机监控、资产管理保持同一口径。
	if names, e := s.Store.AssetDisplayNames(r.Context()); e == nil {
		for _, it := range items {
			if name := names[it.HostID]; name != "" {
				it.Hostname = name
			}
		}
	}
	// IP 同理：日志行里没有 IP 列，按 host_id 从台账补一条，详情/接口/导出
	// 都能直接看到「这台机器是哪个地址」，不用再点进资产管理查。
	if ips, e := s.Store.AssetIPs(r.Context()); e == nil {
		for _, it := range items {
			if ip := ips[it.HostID]; ip != "" {
				it.HostIP = ip
			}
		}
	}
	// 设备类型同理：详情信息条要能直接说明「这条日志来自服务器还是防火墙」，
	// 按 host_id 取台账的一级类型与子项，台账改了展示跟着变。
	if devs, e := s.Store.AssetDeviceInfo(r.Context()); e == nil {
		for _, it := range items {
			if d, ok := devs[it.HostID]; ok {
				it.DeviceType, it.DeviceNode = d.Type, d.Node
			}
		}
	}
	// 资产规则库调整，三者都在查询时生效、历史与后续一起变（不改写已落库字段）：
	//  1) 字段判定：原始字段的取值决定日志类型/归类/等级（要先跑，还能用原始字段名匹配）；
	//  2) 字段映射：按资产 IP + 事件/规则重新映射字段名；
	//  3) 等级覆盖：最后跑，让显式「调整等级」优先于字段判定的等级。
	// 注意过滤条件（risk_min/risk_max/category）已在存储层按库里的值执行，
	// 这里的调整只影响展示，要按调整后的值筛选请在规则里直接配好。
	if clsRules, e := s.Store.ResolveAssetClassifies(r.Context()); e == nil {
		store.ApplyAssetClassifies(items, clsRules)
	}
	if fmRules, e := s.Store.ResolveAssetFieldMaps(r.Context()); e == nil {
		store.ApplyAssetFieldMaps(items, fmRules)
	}
	if rules, e := s.Store.ResolveLevelOverrides(r.Context()); e == nil {
		store.ApplyLevelOverrides(items, rules)
	}
	ok(w, map[string]interface{}{"items": items, "total": total, "from": from, "to": to})
}

func (s *Server) handleLogStats(w http.ResponseWriter, r *http.Request) {
	from, to := timeWindow(r, 24*time.Hour)
	stats, err := s.Logs.LogStats(r.Context(), from, to, pickStep(from, to))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	cats, err := s.Logs.CategoryTimeline(r.Context(), from, to, pickStep(from, to))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"stats": stats, "category_timeline": cats})
}

func (s *Server) handleLogCategories(w http.ResponseWriter, r *http.Request) {
	from, to := timeWindow(r, 24*time.Hour)
	stats, err := s.Logs.LogStats(r.Context(), from, to, time.Hour)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{
		"categories": stats.ByCategory,
		"severities": stats.BySeverity,
		"events":     stats.TopEvents,
	})
}

// handleLogEventOptions 给日志筛选框提供事件候选：按触发次数从多到少排，
// 前端既能选也能直接输入任意关键字；和总览 Top 8 分开，不互相影响。
func (s *Server) handleLogEventOptions(w http.ResponseWriter, r *http.Request) {
	from, to := timeWindow(r, 720*time.Hour)
	limit := queryInt(r, "limit", 50)
	if limit < 1 || limit > 200 { limit = 50 }
	items, err := s.Logs.EventOptions(r.Context(), from, to, limit)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": items})
}

// handleLogUpdateFields 修正一条日志的解析字段。审计员发现字段解析错时，
// 可在详情里手动改对并写回；改动记入审计日志，可追溯谁在何时改了什么。
func (s *Server) handleLogUpdateFields(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "日志 ID 无效")
		return
	}
	var in struct {
		Fields map[string]interface{} `json:"fields"`
	}
	if err := readJSON(r, &in); err != nil || in.Fields == nil {
		fail(w, http.StatusBadRequest, "请提供要保存的字段")
		return
	}
	if err := s.Logs.UpdateLogFields(r.Context(), id, in.Fields); err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "log.fields.update", clientIP(r),
		map[string]interface{}{"log_id": id})
	ok(w, map[string]interface{}{"updated": id})
}

// handleLogAttrOverride 日志详情里「编辑属性」：只允许调整日志类型、事件归类、
// 日志等级、用途标签四项。日志本身不可编辑，这里保存为一条按资产 IP 生效的
// 查询时覆盖（asset_classify_overrides），历史与后续日志一起变，同一 IP 之外的
// 日志完全不受影响；保存后可在资产规则库调整里查看、停用或删除。
func (s *Server) handleLogAttrOverride(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		HostIP   string   `json:"host_ip"`
		Scope    string   `json:"scope"`
		MatchKey string   `json:"match_key"`
		Category string   `json:"category"`
		Event    string   `json:"event"`
		LogLevel *int     `json:"log_level"`
		Tags     []string `json:"tags"`
		Note     string   `json:"note"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.LogLevel == nil {
		fail(w, http.StatusBadRequest, "缺少日志等级")
		return
	}
	level := *in.LogLevel
	if level < 0 || level > 7 {
		fail(w, http.StatusBadRequest, "日志等级须在 0-7 之间")
		return
	}
	item, err := s.Store.UpsertLogAttrOverride(r.Context(), &store.LogAttrOverrideInput{
		HostIP:   in.HostIP,
		Scope:    in.Scope,
		MatchKey: in.MatchKey,
		Category: in.Category,
		Event:    in.Event,
		SetRisk:  logparse.LogToRisk(level),
		LogLevel: level,
		Tags:     in.Tags,
		Note:     in.Note,
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "log.attr_override.set", clientIP(r),
		map[string]interface{}{"ip": item.HostIP, "scope": item.Scope, "key": item.MatchKey,
			"category": item.SetCategory, "event": item.SetEvent, "risk": item.SetRisk,
			"tags": item.SetFields["tags"], "log_level": level})
	ok(w, map[string]interface{}{"item": item})
}

// handleLogImport 导入日志原文：逐行解析后入库，用于验证某台资产的
// 解析规则 / 编码 / 分类配置是否正确。内容可以是原始日志文本，也可以是
// 每行一条已解析的 JSON（与入库格式一致，会直接走 JSON 解析分支）。
func (s *Server) handleLogImport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		Content  string `json:"content"`
		Hostname string `json:"hostname"`
		Source   string `json:"source"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Content) == "" {
		fail(w, http.StatusBadRequest, "请提供要导入的日志内容")
		return
	}
	hostname := strings.TrimSpace(in.Hostname)
	if hostname == "" {
		hostname = "imported"
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = "import"
	}

	entries := make([]*store.LogEntry, 0, 256)
	var sample *store.LogEntry
	for _, line := range strings.Split(in.Content, "\n") {
		e := logparse.ParseLine(line, hostname, source)
		if e == nil {
			continue
		}
		if sample == nil {
			sample = e
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		fail(w, http.StatusBadRequest, "没有解析出任何日志（内容可能都是空行）")
		return
	}
	n, err := s.Logs.InsertLogs(r.Context(), entries)
	if err != nil {
		fail(w, http.StatusInternalServerError, "入库失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "log.import", clientIP(r),
		map[string]interface{}{"hostname": hostname, "imported": n, "total": len(entries)})

	out := map[string]interface{}{"imported": n, "total": len(entries)}
	if sample != nil {
		out["sample"] = map[string]interface{}{
			"ts": sample.TS, "hostname": sample.Hostname, "category": sample.Category,
			"severity": sample.Severity, "event": sample.Event, "app": sample.App,
			"message": sample.Message, "summary": sample.Summary, "fields": sample.Fields,
		}
	}
	ok(w, out)
}

// handleSyslogStatus 返回 syslog 接收器状态与各接入方式的主机数。
func (s *Server) handleSyslogStatus(w http.ResponseWriter, r *http.Request) {
	modes, _ := s.Store.CountHostsByMode(r.Context())
	lic := s.Lic.Current()
	out := map[string]interface{}{
		"syslog":     map[string]interface{}{"enabled": false},
		"modes":      modes,
		"host_limit": lic.MaxHosts,
		"edition":    lic.Edition,
	}
	if s.Syslog != nil {
		out["syslog"] = s.Syslog.Stats()
	}
	ok(w, out)
}
