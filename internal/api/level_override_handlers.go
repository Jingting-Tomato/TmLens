package api

import (
	"net/http"
	"strconv"

	"github.com/loglens/loglens/internal/store"
)

// handleLevelOverrides 列出全部日志等级覆盖规则。
func (s *Server) handleLevelOverrides(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListLevelOverrides(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": list})
}

// handleLevelOverrideUpsert 新增或更新（同一 IP+作用域+匹配键去重）。
// 写后不需要 reload：覆盖在查询时读取，下一条日志查询立即生效。
func (s *Server) handleLevelOverrideUpsert(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in store.LevelOverride
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	item, err := s.Store.UpsertLevelOverride(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "log_level_override.set", clientIP(r),
		map[string]interface{}{"ip": item.HostIP, "scope": item.Scope, "key": item.MatchKey, "risk": item.Risk})
	ok(w, map[string]interface{}{"item": item})
}

func (s *Server) handleLevelOverrideUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in store.LevelOverride
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	if err := s.Store.UpdateLevelOverride(r.Context(), &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "log_level_override.update", clientIP(r),
		map[string]interface{}{"id": id, "risk": in.Risk})
	ok(w, map[string]interface{}{"updated": id})
}

func (s *Server) handleLevelOverrideDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteLevelOverride(r.Context(), id); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "log_level_override.delete", clientIP(r),
		map[string]interface{}{"id": id})
	ok(w, map[string]interface{}{"deleted": id})
}
