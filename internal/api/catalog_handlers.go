package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// 资产标识库：系统类型 / 厂商与型号 / 系统 / 数据库。
// logo 按条目单独落盘到 <数据目录>/catalog/<id>-<时间戳>.<ext>，
// 数据库只记文件名，URL 里带时间戳避免换图后浏览器吃缓存。

var catalogLogoFileRE = regexp.MustCompile(`^[0-9]+-[0-9]+\.(png|jpg|jpeg|webp|gif|svg)$`)

func (s *Server) catalogDir() string { return filepath.Join(s.DataDir, "catalog") }

func (s *Server) handleCatalogList(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListCatalog(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "" && kind != "all" {
		out := make([]store.CatalogItem, 0, len(items))
		for _, it := range items {
			if it.Kind == kind {
				out = append(out, it)
			}
		}
		items = out
	}
	// 统计按类型给前端做页签角标
	stats := map[string]int{}
	for _, it := range items {
		stats[it.Kind]++
	}
	ok(w, map[string]interface{}{
		"items": items,
		"stats": stats,
		"os_types": []map[string]string{
			{"value": "linux", "label": "Linux"},
			{"value": "windows", "label": "Windows Server"},
			{"value": "unix", "label": "Unix"},
			{"value": "other", "label": "其他"},
		},
	})
}

// normalizeCatalog 统一收口校验：类型合法、名称必填、系统类型只能是固定枚举。
func normalizeCatalog(in *store.CatalogItem) error {
	in.Kind = strings.TrimSpace(in.Kind)
	in.Name = strings.TrimSpace(in.Name)
	in.Alias = strings.TrimSpace(in.Alias)
	in.Vendor = strings.TrimSpace(in.Vendor)
	in.Version = strings.TrimSpace(in.Version)
	in.Note = strings.TrimSpace(in.Note)
	in.OSType = strings.TrimSpace(in.OSType)
	if !store.CatalogKinds[in.Kind] {
		return fmt.Errorf("类型不合法")
	}
	if in.Name == "" {
		return fmt.Errorf("名称不能为空")
	}
	if len([]rune(in.Name)) > 60 {
		return fmt.Errorf("名称最多 60 个字")
	}
	if in.Kind == "os" {
		valid := false
		for _, t := range store.CatalogOSTypes {
			if t == in.OSType {
				valid = true
			}
		}
		if !valid {
			return fmt.Errorf("系统类型只能是 Linux / Windows / Unix / 其他（类型固定，不可自定义）")
		}
	} else {
		in.OSType = ""
	}
	if in.Kind == "model" && (in.ParentID == nil || *in.ParentID <= 0) {
		return fmt.Errorf("型号必须挂在某个厂商下")
	}
	if in.Kind == "device_node" && (in.ParentID == nil || *in.ParentID <= 0) {
		return fmt.Errorf("设备子项必须挂在某个设备类型下")
	}
	if in.Kind != "model" && in.Kind != "device_node" {
		in.ParentID = nil
	}
	if in.Sort <= 0 {
		in.Sort = 100
	}
	return nil
}

func (s *Server) handleCatalogCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.CatalogItem
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := normalizeCatalog(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// 型号沿用所属厂商名，避免两块数据对不上
	if in.Kind == "model" {
		parent, err := s.Store.GetCatalog(r.Context(), *in.ParentID)
		if err != nil || parent.Kind != "vendor" {
			fail(w, http.StatusBadRequest, "所属厂商不存在")
			return
		}
		in.Vendor = parent.Name
	}
	// 设备子项只能挂在设备类型（或它的子项）下
	if in.Kind == "device_node" {
		parent, err := s.Store.GetCatalog(r.Context(), *in.ParentID)
		if err != nil || (parent.Kind != "device_type" && parent.Kind != "device_node") {
			fail(w, http.StatusBadRequest, "所属设备类型不存在")
			return
		}
	}
	it, err := s.Store.CreateCatalog(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "catalog.create", clientIP(r),
		map[string]interface{}{"kind": it.Kind, "name": it.Name})
	ok(w, it)
}

func (s *Server) handleCatalogUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetCatalog(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "条目不存在")
		return
	}
	var in store.CatalogItem
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	in.Kind = cur.Kind // 类型不允许改，避免把型号改成厂商
	if err := normalizeCatalog(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if cur.Kind == "model" {
		in.Vendor = cur.Vendor
	}
	if cur.Kind == "device_node" {
		parent, err := s.Store.GetCatalog(r.Context(), *in.ParentID)
		if err != nil || parent.ID == id || (parent.Kind != "device_type" && parent.Kind != "device_node") {
			fail(w, http.StatusBadRequest, "所属设备类型不存在")
			return
		}
	}
	it, err := s.Store.UpdateCatalog(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "catalog.update", clientIP(r),
		map[string]interface{}{"kind": it.Kind, "name": it.Name})
	ok(w, it)
}

func (s *Server) handleCatalogDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetCatalog(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "条目不存在")
		return
	}
	if err := s.Store.DeleteCatalog(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cur.Logo != "" {
		_ = os.Remove(filepath.Join(s.catalogDir(), cur.Logo))
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "catalog.delete", clientIP(r),
		map[string]interface{}{"kind": cur.Kind, "name": cur.Name})
	ok(w, map[string]string{"message": "已删除"})
}

// handleCatalogLogoUpload 接收 dataURL，落盘后把文件名写回条目。
func (s *Server) handleCatalogLogoUpload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetCatalog(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "条目不存在")
		return
	}
	var in struct {
		Name string `json:"name"`
		Data string `json:"data"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	i := strings.Index(in.Data, ",")
	if !strings.HasPrefix(in.Data, "data:") || i < 0 {
		fail(w, http.StatusBadRequest, "图片格式不正确，请重新选择文件")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(in.Data[i+1:])
	if err != nil || len(raw) == 0 {
		fail(w, http.StatusBadRequest, "图片解码失败")
		return
	}
	if len(raw) > maxLogoBytes {
		fail(w, http.StatusBadRequest, "图片不能超过 512KB，建议压缩到 100KB 以内")
		return
	}
	ext := strings.ToLower(filepath.Ext(in.Name))
	if _, ok := logoExts[ext]; !ok {
		mime := in.Data[5:i]
		switch {
		case strings.Contains(mime, "png"):
			ext = ".png"
		case strings.Contains(mime, "jpeg"):
			ext = ".jpg"
		case strings.Contains(mime, "webp"):
			ext = ".webp"
		case strings.Contains(mime, "svg"):
			ext = ".svg"
		case strings.Contains(mime, "gif"):
			ext = ".gif"
		default:
			fail(w, http.StatusBadRequest, "仅支持 PNG / JPG / WebP / SVG / GIF")
			return
		}
	}
	if ext == ".svg" {
		low := strings.ToLower(string(raw))
		if strings.Contains(low, "<script") || strings.Contains(low, "javascript:") ||
			strings.Contains(low, "onload=") || strings.Contains(low, "onerror=") {
			fail(w, http.StatusBadRequest, "SVG 中含有可执行内容，请改用 PNG")
			return
		}
	}
	if err := os.MkdirAll(s.catalogDir(), 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "无法写入数据目录: "+err.Error())
		return
	}
	ver := time.Now().Unix()
	name := fmt.Sprintf("%d-%d%s", id, ver, ext)
	if err := os.WriteFile(filepath.Join(s.catalogDir(), name), raw, 0o644); err != nil {
		fail(w, http.StatusInternalServerError, "保存失败: "+err.Error())
		return
	}
	if err := s.Store.SetCatalogLogo(r.Context(), id, name, ver); err != nil {
		_ = os.Remove(filepath.Join(s.catalogDir(), name))
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cur.Logo != "" && cur.Logo != name {
		_ = os.Remove(filepath.Join(s.catalogDir(), cur.Logo))
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "catalog.logo", clientIP(r),
		map[string]interface{}{"name": cur.Name, "bytes": len(raw)})
	ok(w, map[string]interface{}{
		"message":  "图标已更新",
		"logo_url": "/api/catalog/logo/" + name,
	})
}

func (s *Server) handleCatalogLogoDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cur, err := s.Store.GetCatalog(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "条目不存在")
		return
	}
	if err := s.Store.SetCatalogLogo(r.Context(), id, "", 0); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cur.Logo != "" {
		_ = os.Remove(filepath.Join(s.catalogDir(), cur.Logo))
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "catalog.logo.reset", clientIP(r),
		map[string]interface{}{"name": cur.Name})
	ok(w, map[string]string{"message": "已恢复默认色块"})
}

// handleCatalogLogoGet 公开但文件名不可枚举（id + 秒级时间戳），
// 前端 <img> 带不了 Authorization 头，所以这一步不做登录校验。
func (s *Server) handleCatalogLogoGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if !catalogLogoFileRE.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.catalogDir(), name)
	fi, err := os.Stat(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", logoExts[strings.ToLower(filepath.Ext(name))])
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, name, fi.ModTime(), f)
}
