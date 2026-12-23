package api

import (
	"net/http"
	"regexp"
	"strconv"

	"github.com/loglens/loglens/internal/store"
)

var roleCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

func (s *Server) handleRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := s.Store.ListRoles(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": roles, "permissions": permissionModules})
}

func validPermissions(list []string) bool {
	for _, p := range list {
		ok := false
		for _, all := range allPermissions {
			if p == all {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (s *Server) handleRoleCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Code        string   `json:"code"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if !roleCodeRE.MatchString(in.Code) || in.Name == "" {
		fail(w, http.StatusBadRequest, "角色标识须为 2-32 位小写字母/数字/下划线，名称不能为空")
		return
	}
	if !validPermissions(in.Permissions) {
		fail(w, http.StatusBadRequest, "存在未知权限点")
		return
	}
	role := &store.Role{Code: in.Code, Name: in.Name, Description: in.Description, Permissions: in.Permissions}
	if err := s.Store.CreateRole(r.Context(), role); err != nil {
		fail(w, http.StatusBadRequest, "创建失败（标识可能已存在）")
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "role.create", clientIP(r), map[string]interface{}{"code": in.Code})
	ok(w, map[string]interface{}{"item": role})
}

func (s *Server) handleRoleUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	existing, err := s.Store.RoleByID(r.Context(), id)
	if err != nil || existing == nil {
		fail(w, http.StatusNotFound, "角色不存在")
		return
	}
	if existing.Builtin && existing.Code == "admin" {
		fail(w, http.StatusForbidden, "超级管理员角色不可修改")
		return
	}
	if !validPermissions(in.Permissions) {
		fail(w, http.StatusBadRequest, "存在未知权限点")
		return
	}
	existing.Name = in.Name
	existing.Description = in.Description
	existing.Permissions = in.Permissions
	if err := s.Store.UpdateRole(r.Context(), existing); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "role.update", clientIP(r), map[string]interface{}{"id": id})
	ok(w, map[string]string{"message": "已保存"})
}

func (s *Server) handleRoleDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	role, err := s.Store.RoleByID(r.Context(), id)
	if err != nil || role == nil {
		fail(w, http.StatusNotFound, "角色不存在")
		return
	}
	if role.Builtin {
		fail(w, http.StatusForbidden, "内置角色不可删除")
		return
	}
	n, _ := s.Store.CountUsersByRole(r.Context(), role.Code)
	if n > 0 {
		fail(w, http.StatusBadRequest, "仍有 "+strconv.Itoa(n)+" 个用户使用该角色，请先改派")
		return
	}
	if err := s.Store.DeleteRole(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "role.delete", clientIP(r), map[string]interface{}{"id": id})
	ok(w, map[string]string{"message": "已删除"})
}
