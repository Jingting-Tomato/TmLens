package api

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// 字段字典：让现场自己定义 fields 里每个 key 的中文显示名。
// 前端内置一份默认字典，这里只存覆盖项与新增项。

func (s *Server) handleFieldDict(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListFieldDict(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": items})
}

var fieldKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)

func (s *Server) handleFieldDictSave(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.FieldDict
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.Key = strings.TrimSpace(in.Key)
	in.Label = strings.TrimSpace(in.Label)
	if !fieldKeyRE.MatchString(in.Key) {
		fail(w, http.StatusBadRequest, "字段名只能用字母、数字、下划线、点与短横线，且以字母或下划线开头")
		return
	}
	if in.Label == "" {
		fail(w, http.StatusBadRequest, "显示名称不能为空")
		return
	}
	in.TargetKey = strings.TrimSpace(in.TargetKey)
	if in.TargetKey != "" && !fieldKeyRE.MatchString(in.TargetKey) {
		fail(w, http.StatusBadRequest, "映射到的标准字段名不合法")
		return
	}
	it, err := s.Store.SaveFieldDict(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.ReloadFieldAliases(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "parser.field.save", clientIP(r),
		map[string]interface{}{"key": it.Key, "label": it.Label, "target_key": it.TargetKey})
	ok(w, it)
}

func (s *Server) handleFieldDictDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	key := r.PathValue("key")
	if err := s.Store.DeleteFieldDict(r.Context(), key); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.ReloadFieldAliases(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "parser.field.delete", clientIP(r),
		map[string]interface{}{"key": key})
	ok(w, map[string]interface{}{"deleted": key})
}

// handleFieldDictImport 批量贴入字段字典，格式：key,显示名,说明,映射到的标准字段（可空）
func (s *Server) handleFieldDictImport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	items := []store.FieldDict{}
	for _, line := range strings.Split(strings.ReplaceAll(in.Content, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.SplitN(line, ",", 4)
		key := strings.TrimSpace(cols[0])
		if !fieldKeyRE.MatchString(key) || key == "key" {
			continue
		}
		it := store.FieldDict{Key: key, Label: key}
		if len(cols) > 1 {
			it.Label = strings.TrimSpace(cols[1])
		}
		if len(cols) > 2 {
			it.Note = strings.TrimSpace(cols[2])
		}
		if len(cols) > 3 {
			it.TargetKey = strings.TrimSpace(cols[3])
			if it.TargetKey != "" && !fieldKeyRE.MatchString(it.TargetKey) {
				it.TargetKey = ""
			}
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		fail(w, http.StatusBadRequest, "没有解析到有效字段，格式：字段名,显示名,说明")
		return
	}
	n, err := s.Store.ImportFieldDict(r.Context(), items)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.ReloadFieldAliases(r.Context())
	ok(w, map[string]interface{}{"imported": n})
}
