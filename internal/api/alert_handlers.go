package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/loglens/loglens/internal/store"
)

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category") // security=安全中心；空=全部
	items, err := s.Store.ListAlerts(r.Context(), store.AlertQuery{
		Status: r.URL.Query().Get("status"),
		HostID: r.URL.Query().Get("host_id"),
		Category: category,
		Limit:  queryInt(r, "limit", 100),
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	counts, _ := s.Store.CountAlertsByStatus(r.Context(), category)
	ok(w, map[string]interface{}{"items": items, "counts": counts})
}

func (s *Server) handleAlertDetail(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a, err := s.Store.GetAlert(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "告警不存在")
		return
	}
	ok(w, a)
}

func (s *Server) handleAlertAck(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.SetAlertStatus(r.Context(), id, "acked", currentUser(r).Username); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已认领"})
}

func (s *Server) handleAlertResolve(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.SetAlertStatus(r.Context(), id, "resolved", currentUser(r).Username); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已处置"})
}

// DELETE /api/alerts/{id} —— 删除单条告警
func (s *Server) handleAlertDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	tag, err := s.Store.DeleteAlerts(r.Context(), []int64{id})
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tag == 0 {
		fail(w, http.StatusNotFound, "告警不存在")
		return
	}
	ok(w, map[string]string{"message": "已删除"})
}

// POST /api/alerts/delete —— 批量删除告警（列表勾选删除；ids 为空则清空，可带 category 限定分类）
func (s *Server) handleAlertsDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		IDs      []int64 `json:"ids"`
		All      bool    `json:"all"`
		Category string  `json:"category"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	var n int64
	var err error
	if in.All || len(in.IDs) == 0 {
		n, err = s.Store.DeleteAllAlerts(r.Context(), in.Category)
	} else {
		n, err = s.Store.DeleteAlerts(r.Context(), in.IDs)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "alert.delete", clientIP(r),
		map[string]interface{}{"count": n, "all": in.All, "category": in.Category})
	ok(w, map[string]interface{}{"affected": n})
}

func (s *Server) handleRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.Store.ListRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": rules})
}

func (s *Server) reloadRules(ctx context.Context) {
	if rules, err := s.Store.ListRules(ctx); err == nil {
		s.Engine.SetRules(rules)
	}
}

func (s *Server) handleRuleCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	// 社区版：规则集固定，只允许调整内置规则的阈值/冷却，不允许新增。
	if s.isCommunity() {
		fail(w, http.StatusForbidden, "社区版不支持新增告警订阅，可自定义内置规则的阈值与冷却；如需新增请导入试用或商业授权")
		return
	}
	var in store.AlertRule
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.Name == "" || in.Kind == "" {
		fail(w, http.StatusBadRequest, "规则名称与类型必填")
		return
	}
	if in.Severity == "" {
		in.Severity = "warning"
	}
	if in.Target == nil {
		in.Target = map[string]interface{}{}
	}
	rule, err := s.Store.CreateRule(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadRules(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "rule.create", clientIP(r),
		map[string]interface{}{"name": rule.Name})
	ok(w, rule)
}

func (s *Server) handleRuleUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in store.AlertRule
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	if in.Target == nil {
		in.Target = map[string]interface{}{}
	}
	if err := s.Store.UpdateRule(r.Context(), &in); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadRules(r.Context())
	ok(w, map[string]string{"message": "已保存"})
}

func (s *Server) handleRuleDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteRule(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, "内置规则不可删除")
		return
	}
	s.reloadRules(r.Context())
	ok(w, map[string]string{"message": "已删除"})
}
