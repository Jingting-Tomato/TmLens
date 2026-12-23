package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Logo 存成 <data>/brand/logo.<ext> 这种固定前缀文件，数据库里只记文件名。
// 这样备份数据库时不必带上二进制，备份数据目录时又天然包含在内。
var logoExts = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
}

// 图片在浏览器端已自动压缩，后端限额只作为异常请求的兜底，留得很宽。
const maxLogoBytes = 12 << 20
const maxBackgroundBytes = 12 << 20
const maxHeroBytes = 12 << 20

func (s *Server) brandDir() string { return filepath.Join(s.DataDir, "brand") }

// brandEditable 是品牌图片上传/重置的统一闸门：
// 许可必须包含 custom_brand，且系统设置里的「自定义品牌外观」开关必须打开。
func (s *Server) brandEditable(w http.ResponseWriter, r *http.Request) bool {
	if !s.brandCustomAllowed() {
		fail(w, http.StatusForbidden, "当前许可不包含自定义品牌外观能力")
		return false
	}
	if !s.brandCustomEnabled(r.Context()) {
		fail(w, http.StatusForbidden, "自定义品牌外观未开启，请先在系统设置中打开开关")
		return false
	}
	return true
}

// currentHero 返回登录页左侧图 hero.<ext>，空表示用内置插画 + 渐变。
func (s *Server) currentHero() string { return s.currentPrefixedImage("hero.") }

// currentBackground 返回 bg.<ext> 文件名，空表示使用默认渐变背景。
func (s *Server) currentBackground() string {
	return s.currentPrefixedImage("bg.")
}

// currentPrefixedImage 按文件名前缀找第一类合法图片（bg. 等）。
func (s *Server) currentPrefixedImage(prefix string) string {
	ents, err := os.ReadDir(s.brandDir())
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		if _, ok := logoExts[strings.ToLower(filepath.Ext(e.Name()))]; ok {
			return e.Name()
		}
	}
	return ""
}

// currentLogo 返回当前 logo 文件名（为空表示用默认 TM 方块）。
func (s *Server) currentLogo() string {
	ents, err := os.ReadDir(s.brandDir())
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "logo.") {
			continue
		}
		if _, ok := logoExts[strings.ToLower(filepath.Ext(e.Name()))]; ok {
			return e.Name()
		}
	}
	return ""
}

func (s *Server) handleLogoUpload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if !s.brandEditable(w, r) {
		return
	}
	var in struct {
		Name string `json:"name"`
		Data string `json:"data"` // data:image/png;base64,xxx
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
		fail(w, http.StatusBadRequest, fmt.Sprintf("图片超过 %dMB，请换一张", maxLogoBytes>>20))
		return
	}
	ext := strings.ToLower(filepath.Ext(in.Name))
	if _, ok := logoExts[ext]; !ok {
		// 有些浏览器上传时文件名丢了扩展名，退回按 MIME 判断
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
	// SVG 可以内联脚本，这里做最小化拦截，并且下发时再叠一层 CSP
	if ext == ".svg" {
		low := strings.ToLower(string(raw))
		if strings.Contains(low, "<script") || strings.Contains(low, "javascript:") ||
			strings.Contains(low, "onload=") || strings.Contains(low, "onerror=") {
			fail(w, http.StatusBadRequest, "SVG 中含有可执行内容，请改用 PNG")
			return
		}
	}

	if err := os.MkdirAll(s.brandDir(), 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "无法写入品牌目录: "+err.Error())
		return
	}
	// 换格式时清掉旧文件，避免同时存在 logo.png 与 logo.svg
	s.removeLogo()
	name := "logo" + ext
	if err := os.WriteFile(filepath.Join(s.brandDir(), name), raw, 0o644); err != nil {
		fail(w, http.StatusInternalServerError, "保存失败: "+err.Error())
		return
	}
	_ = s.Store.SetSetting(r.Context(), "brand_logo", map[string]interface{}{"v": name})
	s.Store.Audit(r.Context(), currentUser(r).Username, "settings.logo", clientIP(r),
		map[string]interface{}{"file": name, "bytes": len(raw)})
	ok(w, map[string]interface{}{
		"message": "标志已更新",
		"logo":    "/api/brand/logo?v=" + strconv.FormatInt(time.Now().Unix(), 10),
	})
}

func (s *Server) handleLogoDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if !s.brandEditable(w, r) {
		return
	}
	s.removeLogo()
	_ = s.Store.DelSetting(r.Context(), "brand_logo")
	s.Store.Audit(r.Context(), currentUser(r).Username, "settings.logo.reset", clientIP(r), nil)
	ok(w, map[string]string{"message": "已恢复默认标志"})
}

func (s *Server) removeLogo() {
	ents, err := os.ReadDir(s.brandDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "logo.") {
			_ = os.Remove(filepath.Join(s.brandDir(), e.Name()))
		}
	}
}

// handleLogoGet 是公开接口（登录页也要显示 logo），带强缓存与 ETag。
func (s *Server) handleLogoGet(w http.ResponseWriter, r *http.Request) {
	name := s.currentLogo()
	if name == "" {
		http.Error(w, "no logo", http.StatusNotFound)
		return
	}
	full := filepath.Join(s.brandDir(), name)
	fi, err := os.Stat(full)
	if err != nil {
		http.Error(w, "no logo", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", logoExts[strings.ToLower(filepath.Ext(name))])
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 即使是 SVG 也不允许执行脚本
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	f, err := os.Open(full)
	if err != nil {
		http.Error(w, "no logo", http.StatusNotFound)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// saveBrandImage 通用图片落盘：prefix 为 logo 或 bg，返回公开访问 URL。
func (s *Server) saveBrandImage(w http.ResponseWriter, r *http.Request, prefix string, maxBytes int64) {
	if !requireRole(w, r, "admin") {
		return
	}
	if !s.brandEditable(w, r) {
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
	if int64(len(raw)) > maxBytes {
		fail(w, http.StatusBadRequest, fmt.Sprintf("图片不能超过 %dMB", maxBytes>>20))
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
	if err := os.MkdirAll(s.brandDir(), 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "无法写入品牌目录: "+err.Error())
		return
	}
	switch prefix {
	case "logo":
		s.removeLogo()
	case "bg":
		s.removeBackground()
	case "hero":
		s.removeHero()
	}
	name := prefix + ext
	if err := os.WriteFile(filepath.Join(s.brandDir(), name), raw, 0o644); err != nil {
		fail(w, http.StatusInternalServerError, "保存失败: "+err.Error())
		return
	}
	_ = s.Store.SetSetting(r.Context(), "brand_"+prefix, map[string]interface{}{"v": name})
	s.Store.Audit(r.Context(), currentUser(r).Username, "settings."+prefix, clientIP(r),
		map[string]interface{}{"file": name, "bytes": len(raw)})
	ok(w, map[string]interface{}{
		"message": "图片已更新",
		"url":     "/api/brand/" + prefix + "?v=" + strconv.FormatInt(time.Now().Unix(), 10),
	})
}

// removeBackground 删除所有 bg.* 文件。
func (s *Server) removeBackground() {
	ents, err := os.ReadDir(s.brandDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "bg.") {
			_ = os.Remove(filepath.Join(s.brandDir(), e.Name()))
		}
	}
}

// removeHero 删除所有 hero.* 文件。
func (s *Server) removeHero() {
	ents, err := os.ReadDir(s.brandDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "hero.") {
			_ = os.Remove(filepath.Join(s.brandDir(), e.Name()))
		}
	}
}

// handleHeroUpload 登录页左侧图：只替换左半屏，右侧登录窗口保持白底。
func (s *Server) handleHeroUpload(w http.ResponseWriter, r *http.Request) {
	s.saveBrandImage(w, r, "hero", maxHeroBytes)
}

func (s *Server) handleHeroDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if !s.brandEditable(w, r) {
		return
	}
	s.removeHero()
	_ = s.Store.DelSetting(r.Context(), "brand_hero")
	s.Store.Audit(r.Context(), currentUser(r).Username, "settings.hero.reset", clientIP(r), nil)
	ok(w, map[string]string{"message": "已恢复默认左侧视觉"})
}

func (s *Server) handleHeroGet(w http.ResponseWriter, r *http.Request) {
	s.serveBrandImage(w, r, s.currentHero(), "no hero image")
}

// serveBrandImage 下发品牌图片：登录页未登录也要能取到，带强缓存与防盗链式 CSP。
func (s *Server) serveBrandImage(w http.ResponseWriter, r *http.Request, name, missing string) {
	if name == "" {
		http.Error(w, missing, http.StatusNotFound)
		return
	}
	full := filepath.Join(s.brandDir(), name)
	fi, err := os.Stat(full)
	if err != nil {
		http.Error(w, missing, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", logoExts[strings.ToLower(filepath.Ext(name))])
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	f, err := os.Open(full)
	if err != nil {
		http.Error(w, missing, http.StatusNotFound)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

func (s *Server) handleBackgroundUpload(w http.ResponseWriter, r *http.Request) {
	s.saveBrandImage(w, r, "bg", maxBackgroundBytes)
}

func (s *Server) handleBackgroundDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if !s.brandEditable(w, r) {
		return
	}
	s.removeBackground()
	_ = s.Store.DelSetting(r.Context(), "brand_bg")
	s.Store.Audit(r.Context(), currentUser(r).Username, "settings.background.reset", clientIP(r), nil)
	ok(w, map[string]string{"message": "已恢复默认背景"})
}

// handleBackgroundGet 公开接口：登录页未登录时也要能取到。
func (s *Server) handleBackgroundGet(w http.ResponseWriter, r *http.Request) {
	name := s.currentBackground()
	if name == "" {
		http.Error(w, "no background image", http.StatusNotFound)
		return
	}
	full := filepath.Join(s.brandDir(), name)
	fi, err := os.Stat(full)
	if err != nil {
		http.Error(w, "no background image", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", logoExts[strings.ToLower(filepath.Ext(name))])
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	f, err := os.Open(full)
	if err != nil {
		http.Error(w, "no background image", http.StatusNotFound)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, name, fi.ModTime(), f)
}
