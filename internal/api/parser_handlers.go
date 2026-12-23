package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

// 规则库管理。
//
// 规则存 DB、编译进内存快照，保存后立即热更新，不需要重启服务 ——
// 现场调正则的时候重启一次就是一次业务中断。

// ReloadFieldAliases 把字段字典里的 target_key 装进解析引擎的全局别名快照。
// 只配了显示名、没填映射目标的条目不参与归一。
func (s *Server) ReloadFieldAliases(ctx context.Context) {
	items, err := s.Store.ListFieldDict(ctx)
	if err != nil {
		log.Printf("[parser] 读取字段别名字典失败: %v", err)
		return
	}
	m := map[string]string{}
	for _, it := range items {
		if k, v := strings.TrimSpace(it.Key), strings.TrimSpace(it.TargetKey); k != "" && v != "" {
			m[k] = v
		}
	}
	logparse.SetFieldAliases(m)
}

// validateFieldMap 规则级映射的键和值都必须是合法字段名，避免写进 fields 后出现怪 key。
func validateFieldMap(m map[string]string) error {
	for k, v := range m {
		if !fieldKeyRE.MatchString(strings.TrimSpace(k)) || !fieldKeyRE.MatchString(strings.TrimSpace(v)) {
			return fmt.Errorf("字段映射 %q → %q 含非法字段名", k, v)
		}
	}
	return nil
}

// ReloadParsers 重新装载内存规则库，返回生效条数。
func (s *Server) ReloadParsers(ctx context.Context) int {
	s.ReloadFieldAliases(ctx)
	if sources, err := s.Store.ListSyslogSources(ctx); err == nil {
		logparse.SetSources(sources)
	}
	// 取全量：停用的 code_driven 条目也要装进来，否则「没这条」和「被停用」分不开。
	rules, err := s.Store.ListParseRules(ctx)
	if err != nil {
		log.Printf("[parser] 读取解析规则失败: %v", err)
		return 0
	}
	n, bad := logparse.Load(rules)
	for _, b := range bad {
		log.Printf("[parser] 规则编译失败，已跳过 %s", b)
	}
	return n
}

func (s *Server) handleParseRules(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListParseRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	stats, _ := s.Store.ParseRuleStats(r.Context())
	ok(w, map[string]interface{}{
		"items": list, "stats": stats, "loaded": logparse.LibrarySize(),
	})
}

func (s *Server) handleParseRuleCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.ParseRule
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if strings.TrimSpace(in.Pattern) == "" {
		fail(w, http.StatusBadRequest, "正则表达式不能为空")
		return
	}
	if _, err := regexp.Compile(in.Pattern); err != nil {
		fail(w, http.StatusBadRequest, "正则无法编译："+err.Error())
		return
	}
	if in.Category == "" {
		in.Category = "app"
	}
	if in.Severity == "" {
		in.Severity = "info"
	}
	if in.Priority == 0 {
		in.Priority = 200
	}
	if in.Risk < -1 || in.Risk > 7 {
		fail(w, http.StatusBadRequest, "日志等级必须在 -1（自动）到 7 之间")
		return
	}
	// 安全等级不再由规则单独指定，统一按日志等级推导；旧客户端带上来的值直接归零。
	in.SecLevel = -1
	if in.LogLevel < -1 || in.LogLevel > 7 {
		fail(w, http.StatusBadRequest, "日志等级须在 -1（自动）到 7 之间")
		return
	}
	if err := validateFieldMap(in.FieldMap); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.Store.CreateParseRule(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	n := s.ReloadParsers(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "parser.create", clientIP(r),
		map[string]interface{}{"key": created.Key, "name": created.Name})
	ok(w, map[string]interface{}{"item": created, "loaded": n})
}

func (s *Server) handleParseRuleUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetParseRule(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "规则不存在")
		return
	}
	// restore_pattern：显式的「恢复默认」开关。只靠空串分不清「没传」和「要清空」，
	// 没有它的时候任何不带 pattern_override 的老客户端保存一次都会把改写冲掉。
	var req struct {
		store.ParseRule
		RestorePattern bool `json:"restore_pattern"`
		RestoreSummary bool `json:"restore_summary"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in := req.ParseRule
	// 正则口径：
	//   - 自定义/内置整行规则：客户端给的 pattern 就是它，直接落到 pattern 列；
	//   - 随程序发布的解析器（code_driven）：pattern 列是随版本更新的「默认口径」，
	//     用户改写的存进 pattern_override，解析期优先命中（见 logparse.applyOverrides）。
	if cur.CodeDriven {
		switch {
		case req.RestorePattern:
			in.PatternOverride = ""
		case strings.TrimSpace(in.PatternOverride) != "":
			// 显式给了改写正则，用它
		case strings.TrimSpace(in.Pattern) != "" && strings.TrimSpace(in.Pattern) != cur.Pattern:
			// 兼容只传 pattern 的客户端：与默认口径不同就当作改写
			in.PatternOverride = strings.TrimSpace(in.Pattern)
		default:
			// 什么都没传：保留已有的改写，别让一次普通保存把正则冲掉
			in.PatternOverride = cur.PatternOverride
		}
		in.Pattern = cur.Pattern
	} else {
		in.PatternOverride = ""
		in.Pattern = strings.TrimSpace(in.Pattern)
	}
	if strings.TrimSpace(in.EffectivePattern()) == "" {
		fail(w, http.StatusBadRequest, "正则表达式不能为空")
		return
	}
	if _, err := regexp.Compile(in.EffectivePattern()); err != nil {
		fail(w, http.StatusBadRequest, "正则无法编译："+err.Error())
		return
	}
	in.ID = id
	if in.Priority == 0 {
		in.Priority = cur.Priority
	}
	if in.Risk < -1 || in.Risk > 7 {
		fail(w, http.StatusBadRequest, "日志等级必须在 -1（自动）到 7 之间")
		return
	}
	// 安全等级不再由规则单独指定，统一按日志等级推导；旧客户端带上来的值直接归零。
	in.SecLevel = -1
	if in.LogLevel < -1 || in.LogLevel > 7 {
		fail(w, http.StatusBadRequest, "日志等级须在 -1（自动）到 7 之间")
		return
	}
	// 老客户端/脚本可能不带 field_map / summary_override，此时保留原值，
	// 别让一次普通保存把用户写的东西清空（清空要有明确动作）。
	if in.FieldMap == nil {
		in.FieldMap = cur.FieldMap
	}
	// 老客户端不带 field_labels 时保留原有中文名；工作台清空时会显式传空对象。
	if in.FieldLabels == nil {
		in.FieldLabels = cur.FieldLabels
	}
	if req.RestoreSummary {
		in.SummaryOverride = ""
	} else if strings.TrimSpace(in.SummaryOverride) == "" {
		in.SummaryOverride = cur.SummaryOverride
	}
	if err := validateFieldMap(in.FieldMap); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Store.UpdateParseRule(r.Context(), &in); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	n := s.ReloadParsers(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "parser.update", clientIP(r),
		map[string]interface{}{"key": cur.Key})
	item, _ := s.Store.GetParseRule(r.Context(), id)
	ok(w, map[string]interface{}{"item": item, "loaded": n})
}

func (s *Server) handleParseRuleToggle(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := s.Store.SetParseRuleEnabled(r.Context(), id, in.Enabled); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	n := s.ReloadParsers(r.Context())
	ok(w, map[string]interface{}{"enabled": in.Enabled, "loaded": n})
}

func (s *Server) handleParseRuleDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetParseRule(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "规则不存在")
		return
	}
	if cur.Builtin {
		fail(w, http.StatusBadRequest, "内置规则不能删除，可以禁用或克隆后修改")
		return
	}
	if err := s.Store.DeleteParseRule(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.ReloadParsers(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "parser.delete", clientIP(r),
		map[string]interface{}{"key": cur.Key})
	ok(w, map[string]interface{}{"deleted": true})
}

// handleParseRuleTest 试跑：把一段报文丢进整张规则库，看会命中哪条、提到什么字段。
func (s *Server) handleParseRuleTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message  string `json:"message"`
		SourceID int64  `json:"source_id"`
		SrcIP    string `json:"src_ip"`
		Hostname string `json:"hostname"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Message) == "" {
		fail(w, http.StatusBadRequest, "请提供要试跑的日志内容")
		return
	}
	rules, err := s.Store.ListParseRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	hits, bad := logparse.Test(rules, strings.TrimSpace(in.Message), in.SourceID)
	// 顺便给出走完整解析链后的结果，方便对比「规则提了什么」与「最终入库是什么」
	entry := logparse.ParseLine(in.Message, in.Hostname, "test", in.SrcIP)
	out := map[string]interface{}{"hits": hits, "bad": bad}
	if entry != nil {
		out["parsed"] = map[string]interface{}{
			"ts": entry.TS, "hostname": entry.Hostname, "category": entry.Category,
			"severity": entry.Severity, "event": entry.Event, "app": entry.App,
			"risk": entry.Risk, "risk_name": logparse.RiskName(entry.Risk),
			"message": entry.Message, "fields": entry.Fields,
		}
	}
	ok(w, out)
}
