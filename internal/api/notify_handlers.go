package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/notify"
	"github.com/loglens/loglens/internal/store"
)

// 通知外送管理：渠道（邮件/短信/企微/钉钉/Webhook）+ 策略（级别与字段条件）+ 外送记录。
// 密码 / 密钥类字段在返回给前端时掩码，保存时收到掩码值一律保留库里的原值。

func (s *Server) reloadDispatcher(r *http.Request) {
	if s.Dispatcher != nil {
		s.Dispatcher.Reload(r.Context())
	}
	if s.Engine != nil {
		s.Engine.SetDispatcher(s.Dispatcher)
	}
	if s.Events != nil {
		s.Events.SetDispatcher(s.Dispatcher)
	}
}

var notifySecretKeys = map[string]bool{
	"smtp_pass": true, "secret": true, "access_key": true, "token": true,
}

func fmtAny(v interface{}) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func maskNotifyConfig(cfg map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range cfg {
		if notifySecretKeys[k] && fmtAny(v) != "" {
			out[k] = "••••••••"
		} else {
			out[k] = v
		}
	}
	return out
}

func (s *Server) handleNotifyChannels(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListNotifyChannels(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, c := range items {
		c.Config = maskNotifyConfig(c.Config)
	}
	ok(w, map[string]interface{}{"items": items})
}

func (s *Server) handleNotifyChannelCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.NotifyChannel
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		fail(w, http.StatusBadRequest, "渠道名称必填")
		return
	}
	switch in.Type {
	case "email", "sms", "wecom", "dingtalk", "webhook":
	default:
		fail(w, http.StatusBadRequest, "不支持的渠道类型")
		return
	}
	c, err := s.Store.CreateNotifyChannel(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.Config = maskNotifyConfig(c.Config)
	s.Store.Audit(r.Context(), currentUser(r).Username, "notify.channel.create", clientIP(r), map[string]interface{}{"id": c.ID, "type": c.Type})
	s.reloadDispatcher(r)
	ok(w, map[string]interface{}{"item": c})
}

func (s *Server) handleNotifyChannelUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetNotifyChannel(r.Context(), id)
	if err != nil || cur == nil {
		fail(w, http.StatusNotFound, "渠道不存在")
		return
	}
	var in store.NotifyChannel
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	// 掩码值（用户没改密码）保留库里的原值
	for k := range notifySecretKeys {
		if v, ok := in.Config[k]; ok && fmtAny(v) == "••••••••" {
			in.Config[k] = cur.Config[k]
		}
	}
	c, err := s.Store.UpdateNotifyChannel(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.Config = maskNotifyConfig(c.Config)
	s.reloadDispatcher(r)
	ok(w, map[string]interface{}{"item": c})
}

func (s *Server) handleNotifyChannelDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteNotifyChannel(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadDispatcher(r)
	ok(w, map[string]string{"message": "已删除"})
}

// 协议默认模板：五种协议都返回一行，没保存过的给内置默认文案，前端直接可编辑。
func (s *Server) handleNotifyTemplates(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListNotifyTemplates(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	saved := map[string]*store.NotifyTemplate{}
	for _, t := range items {
		saved[t.Protocol] = t
	}
	out := []map[string]interface{}{}
	for _, p := range notify.Protocols {
		defBody, defSubject := notify.DefaultTemplate(p)
		row := map[string]interface{}{
			"protocol": p, "template": defBody, "subject": defSubject,
			"default_template": defBody, "default_subject": defSubject,
			"saved": false, "updated_at": "",
		}
		if t := saved[p]; t != nil {
			row["template"] = t.Template
			row["subject"] = t.Subject
			row["saved"] = true
			row["updated_at"] = t.UpdatedAt
		}
		out = append(out, row)
	}
	ok(w, map[string]interface{}{"items": out})
}

func (s *Server) handleNotifyTemplateSave(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Protocol string `json:"protocol"`
		Template string `json:"template"`
		Subject  string `json:"subject"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if !notify.IsProtocol(in.Protocol) {
		fail(w, http.StatusBadRequest, "不支持的外发协议")
		return
	}
	t := &store.NotifyTemplate{Protocol: in.Protocol, Template: in.Template, Subject: in.Subject}
	if err := s.Store.SaveNotifyTemplate(r.Context(), t); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "notify.template.save", clientIP(r), map[string]interface{}{"protocol": t.Protocol})
	s.reloadDispatcher(r)
	ok(w, map[string]interface{}{"item": t})
}

// 策略里只保留合法协议、非空模板；空值等于「用协议默认模板」。
func cleanPolicyTemplates(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if notify.IsProtocol(k) && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	return out
}

func (s *Server) handleNotifyPolicies(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListNotifyPolicies(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": items})
}

func (s *Server) handleNotifyPolicyCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.NotifyPolicy
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		fail(w, http.StatusBadRequest, "策略名称必填")
		return
	}
	if len(in.ChannelIDs) == 0 {
		fail(w, http.StatusBadRequest, "至少选择一个通知渠道")
		return
	}
	in.Templates = cleanPolicyTemplates(in.Templates)
	p, err := s.Store.CreateNotifyPolicy(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "notify.policy.create", clientIP(r), map[string]interface{}{"id": p.ID})
	s.reloadDispatcher(r)
	ok(w, map[string]interface{}{"item": p})
}

func (s *Server) handleNotifyPolicyUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in store.NotifyPolicy
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	in.Templates = cleanPolicyTemplates(in.Templates)
	p, err := s.Store.UpdateNotifyPolicy(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadDispatcher(r)
	ok(w, map[string]interface{}{"item": p})
}

func (s *Server) handleNotifyPolicyDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteNotifyPolicy(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadDispatcher(r)
	ok(w, map[string]string{"message": "已删除"})
}

func (s *Server) handleNotifyDeliveries(w http.ResponseWriter, r *http.Request) {
	source := r.URL.Query().Get("source")
	id, _ := strconv.ParseInt(r.URL.Query().Get("source_id"), 10, 64)
	items, err := s.Store.ListNotifyDeliveries(r.Context(), source, id)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": items})
}
