package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/loglens/loglens/internal/store"
)

// GET /api/events —— 事件流
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q := store.EventQuery{
		Status:   r.URL.Query().Get("status"),
		Kind:     r.URL.Query().Get("kind"),
		HostID:   r.URL.Query().Get("host_id"),
		Hostname: r.URL.Query().Get("hostname"),
		Limit:    queryInt(r, "limit", 100),
	}
	if id := r.URL.Query().Get("sub_id"); id != "" {
		q.SubID, _ = strconv.ParseInt(id, 10, 64)
	}
	items, err := s.Store.ListEvents(r.Context(), q)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	counts, _ := s.Store.CountEventsByStatus(r.Context())
	ok(w, map[string]interface{}{"items": items, "counts": counts})
}

// GET /api/events/{id} —— 单条事件（含合并的 hits）
func (s *Server) handleEventDetail(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ev, err := s.Store.GetEvent(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "事件不存在")
		return
	}
	ok(w, ev)
}

// POST /api/events/read-all —— 全部标记已读
func (s *Server) handleEventsReadAll(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	n, err := s.Store.MarkAllEventsRead(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"affected": n})
}

// POST /api/events/{id}/read —— 标记单条已读
func (s *Server) handleEventRead(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.SetEventStatus(r.Context(), id, "read", ""); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已标为已读"})
}

// POST /api/events/{id}/ack —— 标记已处置（事件中心只做到 ack，不做 resolved 闭环）
func (s *Server) handleEventAck(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.SetEventStatus(r.Context(), id, "acked", currentUser(r).Username); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已处置"})
}

// DELETE /api/events/{id} —— 删除事件记录
func (s *Server) handleEventDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteEvent(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已删除"})
}

// POST /api/events/delete —— 批量删除事件（列表勾选删除；ids 为空则清空全部）
func (s *Server) handleEventsDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
		All bool    `json:"all"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	var n int64
	var err error
	if in.All || len(in.IDs) == 0 {
		n, err = s.Store.DeleteAllEvents(r.Context())
	} else {
		n, err = s.Store.DeleteEvents(r.Context(), in.IDs)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "event.delete", clientIP(r),
		map[string]interface{}{"count": n, "all": in.All})
	ok(w, map[string]interface{}{"affected": n})
}

// GET /api/event/subscriptions —— 订阅列表
func (s *Server) handleEventSubs(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListEventSubscriptions(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": items})
}

// POST /api/event/subscriptions —— 新增订阅
func (s *Server) handleEventSubCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	// 社区版：只允许自定义内置订阅，新增订阅属于授权版能力。
	if s.isCommunity() {
		fail(w, http.StatusForbidden, "社区版不支持新增事件订阅，可自定义内置订阅的条件与级别；如需新增订阅请导入试用或商业授权")
		return
	}
	var in store.EventSubscription
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.Name == "" || in.Kind == "" {
		fail(w, http.StatusBadRequest, "订阅名称与类型必填")
		return
	}
	if in.Conditions == nil {
		in.Conditions = map[string]interface{}{}
	}
	sub, err := s.Store.CreateEventSubscription(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadEventSubs(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "event_sub.create", clientIP(r),
		map[string]interface{}{"name": sub.Name, "kind": sub.Kind})
	ok(w, sub)
}

// PUT /api/event/subscriptions/{id} —— 更新订阅
func (s *Server) handleEventSubUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in store.EventSubscription
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	if in.Conditions == nil {
		in.Conditions = map[string]interface{}{}
	}
	if err := s.Store.UpdateEventSubscription(r.Context(), &in); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadEventSubs(r.Context())
	ok(w, map[string]string{"message": "已保存"})
}

// DELETE /api/event/subscriptions/{id}
func (s *Server) handleEventSubDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteEventSubscription(r.Context(), id); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.reloadEventSubs(r.Context())
	ok(w, map[string]string{"message": "已删除"})
}

// reloadEventSubs 从库里重载订阅到内存引擎。
func (s *Server) reloadEventSubs(ctx context.Context) {
	if s.Events == nil {
		return
	}
	subs, err := s.Store.ListEventSubscriptions(ctx)
	if err != nil {
		return
	}
	s.Events.SetSubscriptions(subs)
}
