package api

import (
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// ---------- 自动确认规则 ----------

func (s *Server) handleAssetConfirmRules(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListAssetConfirmRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取规则失败: "+err.Error())
		return
	}
	ok(w, map[string]interface{}{"rules": items})
}

type assetConfirmRuleIn struct {
	Seq         int    `json:"seq"`
	MatchType   string `json:"match_type"`
	Pattern     string `json:"pattern"`
	Action      string `json:"action"`
	SetName     string `json:"set_name"`
	SetKind     string `json:"set_kind"`
	SetVendor   string `json:"set_vendor"`
	SetCategory string `json:"set_category"`
	Note        string `json:"note"`
	Enabled     *bool  `json:"enabled"`
}

func (in *assetConfirmRuleIn) toModel() (*store.AssetConfirmRule, string) {
	mt := strings.ToLower(strings.TrimSpace(in.MatchType))
	if mt != "ip" && mt != "hostname" {
		mt = "ip"
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "ignore" {
		action = "confirm"
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	seq := in.Seq
	if seq <= 0 {
		seq = 100
	}
	m := &store.AssetConfirmRule{
		Seq: seq, MatchType: mt, Pattern: strings.TrimSpace(in.Pattern), Action: action,
		SetName: strings.TrimSpace(in.SetName), SetKind: normalizeKind(in.SetKind),
		SetVendor: strings.TrimSpace(in.SetVendor), SetCategory: strings.TrimSpace(in.SetCategory),
		Note: strings.TrimSpace(in.Note), Enabled: enabled,
	}
	if m.SetKind == "other" && strings.TrimSpace(in.SetKind) == "" {
		m.SetKind = ""
	}
	if m.Pattern == "" {
		return m, "匹配内容不能为空"
	}
	return m, ""
}

func (s *Server) handleAssetConfirmRuleCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in assetConfirmRuleIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	m, msg := in.toModel()
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	it, err := s.Store.SaveAssetConfirmRule(r.Context(), m)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "asset_confirm_rule.create", clientIP(r),
		map[string]interface{}{"seq": it.Seq, "pattern": it.Pattern, "action": it.Action})
	ok(w, it)
}

func (s *Server) handleAssetConfirmRuleUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		fail(w, http.StatusBadRequest, "规则 ID 无效")
		return
	}
	var in assetConfirmRuleIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	m, msg := in.toModel()
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	m.ID = id
	it, err := s.Store.SaveAssetConfirmRule(r.Context(), m)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	ok(w, it)
}

func (s *Server) handleAssetConfirmRuleDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		fail(w, http.StatusBadRequest, "规则 ID 无效")
		return
	}
	if err := s.Store.DeleteAssetConfirmRule(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已删除"})
}

// ---------- 忽略资产 ----------

func (s *Server) handleIgnoredAssets(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListIgnoredAssets(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": items})
}

type ignoredAssetsIn struct {
	IPs  []string `json:"ips"`
	Note string   `json:"note"`
}

func (s *Server) handleIgnoredAssetAdd(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in ignoredAssetsIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	ips := []string{}
	for _, ip := range in.IPs {
		if v := strings.TrimSpace(ip); v != "" && net.ParseIP(v) != nil {
			ips = append(ips, v)
		}
	}
	if len(ips) == 0 {
		fail(w, http.StatusBadRequest, "没有有效的 IP")
		return
	}
	n, err := s.Store.AddIgnoredAssets(r.Context(), ips, strings.TrimSpace(in.Note))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "asset.ignore", clientIP(r),
		map[string]interface{}{"ips": ips})
	ok(w, map[string]int{"affected": n})
}

func (s *Server) handleIgnoredAssetDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	ip := strings.TrimSpace(r.PathValue("ip"))
	if ip == "" {
		fail(w, http.StatusBadRequest, "IP 无效")
		return
	}
	if err := s.Store.DeleteIgnoredAsset(r.Context(), ip); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]string{"message": "已取消忽略"})
}

// ---------- 应用规则 ----------

func ipHitPattern(ip, pattern string) bool {
	addr := net.ParseIP(strings.TrimSpace(ip))
	if addr == nil {
		return false
	}
	for _, item := range strings.FieldsFunc(pattern, func(c rune) bool { return c == ',' || c == '\n' || c == ' ' }) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item == ip {
			return true
		}
		if _, cidr, err := net.ParseCIDR(item); err == nil && cidr.Contains(addr) {
			return true
		}
	}
	return false
}

func hostHitPattern(hostname, pattern string) bool {
	h := strings.ToLower(strings.TrimSpace(hostname))
	if h == "" {
		return false
	}
	for _, item := range strings.FieldsFunc(pattern, func(c rune) bool { return c == ',' || c == '\n' || c == ' ' }) {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if ok, err := path.Match(item, h); err == nil && ok {
			return true
		}
	}
	return false
}

func assetRuleHit(r *store.AssetConfirmRule, a *store.Asset) bool {
	if r.MatchType == "hostname" {
		return hostHitPattern(a.Hostname, r.Pattern)
	}
	return ipHitPattern(a.IP, r.Pattern)
}

// sourceHitAsset 判断探测主机是否已在台账（精确 IP / CIDR / 主机名）。
func sourceHitAsset(src *store.SyslogSource, a *store.Asset) bool {
	if ipHitPattern(a.IP, src.MatchIP) {
		return true
	}
	if a.Hostname != "" && strings.EqualFold(strings.TrimSpace(src.MatchHost), a.Hostname) {
		return true
	}
	return false
}

// handleAutoConfirm 把启用的规则应用到当前探测结果：命中 confirm 的登记为资产，
// 命中 ignore 的写入忽略名单。已在台账或被忽略的主机不再处理。
func (s *Server) handleAutoConfirm(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	ctx := r.Context()
	rules, err := s.Store.ListAssetConfirmRules(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	enabled := []store.AssetConfirmRule{}
	for _, rule := range rules {
		if rule.Enabled {
			enabled = append(enabled, rule)
		}
	}
	assets, err := s.Store.ListAssets(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	sources, err := s.Store.ListSyslogSources(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ignored, err := s.Store.ListIgnoredAssets(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ignoredSet := map[string]bool{}
	for _, x := range ignored {
		ignoredSet[x.IP] = true
	}
	confirmedN, ignoredN := 0, 0
	newIgnores := []string{}
	for _, a := range assets {
		if ignoredSet[a.IP] {
			continue
		}
		done := false
		for _, src := range sources {
			if sourceHitAsset(&src, a) {
				done = true
				break
			}
		}
		if done {
			continue
		}
		for i := range enabled {
			if !assetRuleHit(&enabled[i], a) {
				continue
			}
			if enabled[i].Action == "ignore" {
				newIgnores = append(newIgnores, a.IP)
				ignoredN++
			} else {
				name := enabled[i].SetName
				if name == "" {
					name = a.Hostname
				}
				if name == "" {
					name = a.IP
				}
				kind := enabled[i].SetKind
				if kind == "" {
					kind = "server"
				}
				_, err := s.Store.SaveSyslogSource(ctx, &store.SyslogSource{
					Name: name, MatchIP: a.IP, MatchHost: a.Hostname, SourceType: "other",
					Kind: kind, Vendor: enabled[i].SetVendor, Category: enabled[i].SetCategory,
					Note: "由自动确认规则登记", LogEnabled: true,
				})
				if err != nil {
					fail(w, http.StatusInternalServerError, "自动确认失败: "+err.Error())
					return
				}
				confirmedN++
			}
			break // 首条命中生效
		}
	}
	if len(newIgnores) > 0 {
		if _, err := s.Store.AddIgnoredAssets(ctx, newIgnores, "由自动确认规则忽略"); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.Store.Audit(ctx, currentUser(r).Username, "asset.auto_confirm", clientIP(r),
		map[string]interface{}{"confirmed": confirmedN, "ignored": ignoredN})
	ok(w, map[string]int{"confirmed": confirmedN, "ignored": ignoredN})
}
