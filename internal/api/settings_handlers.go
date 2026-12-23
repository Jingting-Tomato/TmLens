package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/agent/settings"
	"github.com/loglens/loglens/internal/auth"
	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/store"
)

// brandCustomAllowed 读许可里的「自定义品牌外观」功能位。
func (s *Server) brandCustomAllowed() bool {
	return s.Lic != nil && s.Lic.AllowCustomBrand()
}

// brandCustomEnabled 读系统设置里的品牌编辑开关；默认关闭，避免未授权时直接改品牌。
func (s *Server) brandCustomEnabled(ctx context.Context) bool {
	raw, err := s.Store.GetSetting(ctx, "brand_custom_enabled")
	if err != nil {
		return false
	}
	var v struct {
		V bool `json:"v"`
	}
	if jsonUnmarshal(raw, &v) != nil {
		return false
	}
	return v.V
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	out := map[string]interface{}{}
	for _, k := range []string{"retention_days", "webhook_url", "offline_after", "enroll_token",
		"brand_name", "brand_subtitle", "brand_tagline", "brand_custom_enabled", "archive_enabled", "archive_after_days",
		"archive_keep_online", "llm_endpoint", "llm_key", "llm_model"} {
		raw, err := s.Store.GetSetting(r.Context(), k)
		if err != nil {
			continue
		}
		var v struct {
			V interface{} `json:"v"`
		}
		_ = jsonUnmarshal(raw, &v)
		out[k] = v.V
	}
	out["version"] = s.Version
	// 许可是否包含自定义品牌能力；前端据此决定开关是否可点。
	out["brand_custom_allowed"] = s.brandCustomAllowed()
	out["nmap"] = s.Scan.Available()
	out["nmap_version"] = s.Scan.Version(r.Context())
	// Agent 默认配置单独成块，前端「Agent 配置」页直接编辑整份配置
	out["agent_defaults"] = s.agentDefaults(r.Context())
	out["agent_hosts"] = s.agentHostStats(r.Context())
	ok(w, out)
}

// agentHostStats 给「下发到全部」按钮提供数量提示：多少台 Agent、多少台版本过低。
func (s *Server) agentHostStats(ctx context.Context) map[string]interface{} {
	hosts, err := s.Store.ListHosts(ctx)
	if err != nil {
		return map[string]interface{}{"total": 0, "online": 0, "legacy": 0, "breaker_open": 0}
	}
	total, online, legacy, breaking := 0, 0, 0, 0
	for _, h := range hosts {
		if h.Mode != "agent" {
			continue
		}
		total++
		if h.Status == "online" {
			online++
		}
		// 熔断参数需要 Agent 1.0.2 及以上；旧版只会应用采集间隔等基础项
		if agentVersionLT(h.AgentVersion, 1, 0, 2) {
			legacy++
		}
		if br, ok := h.AgentState["breaker"].(map[string]interface{}); ok {
			if open, _ := br["open"].(bool); open {
				breaking++
			}
		}
	}
	return map[string]interface{}{"total": total, "online": online, "legacy": legacy, "breaker_open": breaking}
}

// agentVersionLT 按数字逐段比较版本号，避免字符串比较把 1.0.10 判成小于 1.0.2。
func agentVersionLT(v string, major, minor, patch int) bool {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	num := func(i int) int {
		if i >= len(parts) {
			return 0
		}
		n, _ := strconv.Atoi(strings.TrimSpace(parts[i]))
		return n
	}
	got := [3]int{num(0), num(1), num(2)}
	want := [3]int{major, minor, patch}
	for i := 0; i < 3; i++ {
		if got[i] != want[i] {
			return got[i] < want[i]
		}
	}
	return false
}

func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		RetentionDays *int            `json:"retention_days"`
		WebhookURL    *string         `json:"webhook_url"`
		OfflineAfter  *int            `json:"offline_after"`
		RotateEnroll  bool            `json:"rotate_enroll_token"`
		BrandName     *string         `json:"brand_name"`
		BrandSubtitle *string         `json:"brand_subtitle"`
		BrandTagline  *string         `json:"brand_tagline"`
		BrandCustom   *bool           `json:"brand_custom_enabled"`
		ArchiveOn     *bool           `json:"archive_enabled"`
		ArchiveAfter  *int            `json:"archive_after_days"`
		KeepOnline    *bool           `json:"archive_keep_online"`
		AgentDefaults *settings.Agent `json:"agent_defaults"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.AgentDefaults != nil {
		s.saveAgentDefaults(r.Context(), *in.AgentDefaults)
	}
	// 品牌外观开关：许可不含该能力时不允许打开；关闭后品牌字段也不可再改。
	if in.BrandCustom != nil {
		if *in.BrandCustom && !s.brandCustomAllowed() {
			fail(w, http.StatusForbidden, "当前许可不包含自定义品牌外观能力，请重新申请包含该选项的授权")
			return
		}
		_ = s.Store.SetSetting(r.Context(), "brand_custom_enabled", map[string]interface{}{"v": *in.BrandCustom})
	}
	if in.BrandName != nil || in.BrandSubtitle != nil || in.BrandTagline != nil {
		if !s.brandCustomAllowed() || !s.brandCustomEnabled(r.Context()) {
			fail(w, http.StatusForbidden, "品牌外观编辑未开启：请先在系统设置中打开「自定义品牌外观」，且当前许可需包含该能力")
			return
		}
	}
	if in.RetentionDays != nil {
		if *in.RetentionDays < 1 {
			*in.RetentionDays = 1
		}
		_ = s.Store.SetSetting(r.Context(), "retention_days", map[string]interface{}{"v": *in.RetentionDays})
		// 与存储管理里的在线数据按天规则保持同步。
		if raw, err := s.Store.GetSetting(r.Context(), "storage_online_mode"); err == nil {
			var v struct {
				V string `json:"v"`
			}
			if jsonUnmarshal(raw, &v) == nil && strings.EqualFold(v.V, "percent") {
				// 百分比模式下保留天数仅作为指标清理口径，不覆盖存储规则
			} else {
				_ = s.Store.SetSetting(r.Context(), "storage_online_days", map[string]interface{}{"v": *in.RetentionDays})
			}
		} else {
			_ = s.Store.SetSetting(r.Context(), "storage_online_days", map[string]interface{}{"v": *in.RetentionDays})
		}
	}
	if in.WebhookURL != nil {
		_ = s.Store.SetSetting(r.Context(), "webhook_url", map[string]interface{}{"v": *in.WebhookURL})
	}
	if in.OfflineAfter != nil && *in.OfflineAfter >= 30 {
		_ = s.Store.SetSetting(r.Context(), "offline_after", map[string]interface{}{"v": *in.OfflineAfter})
	}
	if in.ArchiveOn != nil {
		_ = s.Store.SetSetting(r.Context(), "archive_enabled", map[string]interface{}{"v": *in.ArchiveOn})
	}
	if in.ArchiveAfter != nil {
		if *in.ArchiveAfter < 1 {
			*in.ArchiveAfter = 1
		}
		_ = s.Store.SetSetting(r.Context(), "archive_after_days", map[string]interface{}{"v": *in.ArchiveAfter})
	}
	if in.KeepOnline != nil {
		_ = s.Store.SetSetting(r.Context(), "archive_keep_online", map[string]interface{}{"v": *in.KeepOnline})
	}
	if in.RotateEnroll {
		_ = s.Store.SetSetting(r.Context(), "enroll_token", map[string]interface{}{"v": store.NewToken(24)})
	}
	for key, val := range map[string]*string{
		"brand_name": in.BrandName, "brand_subtitle": in.BrandSubtitle, "brand_tagline": in.BrandTagline,
	} {
		if val == nil {
			continue
		}
		if v := strings.TrimSpace(*val); v == "" {
			// 空值表示恢复默认，直接删掉覆盖项
			_ = s.Store.DelSetting(r.Context(), key)
		} else if len([]rune(v)) > 60 {
			fail(w, http.StatusBadRequest, "品牌信息单行不超过 60 字")
			return
		} else {
			_ = s.Store.SetSetting(r.Context(), key, map[string]interface{}{"v": v})
		}
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "settings.update", clientIP(r), nil)
	ok(w, map[string]string{"message": "设置已保存"})
}

func (s *Server) handleLicenseGet(w http.ResponseWriter, r *http.Request) {
	s.syncExpiredLicense(r.Context())
	c := s.Lic.Current()
	// 已用资产按当前启用的台账实时统计（停用释放名额）。
	n, _ := s.Store.CountEnabledSources(r.Context())
	host, _ := os.Hostname()
	supportOK, supportMsg := s.Lic.SupportActive()
	onlineMax, offlineMax := s.Lic.RetentionLimits()
	ok(w, map[string]interface{}{
		"license": c, "reason": s.Lic.Reason, "used": n,
		"edition_name":  license.EditionName(c.Edition),
		"show_customer": license.ShowCustomer(c.Edition),
		"retention_limits": map[string]int{
			"online_days": onlineMax, "offline_days": offlineMax,
		},
		"quota_pct":        quotaPct(n, c.MaxHosts),
		"machine_code":     license.MachineCode(),
		"serial_number":    license.SerialNumber(),
		"hostname":         host,
		"platform_version": s.Version,
		"backend":          s.Backend,
		"system":           license.SystemInfo(),
		"support_active":   supportOK,
		"support_reason":   supportMsg,
	})
}

// handleLicenseRequest 导出「许可申请文件」（.relic，内容为 JSON）：客户端点了直接下载，
// 里面只有机器码和部署信息，没有任何密钥或业务数据，可以放心发给授权方。
func (s *Server) handleLicenseRequest(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	code := license.MachineCode()
	serial := license.SerialNumber()
	host, _ := os.Hostname()
	n, _ := s.Store.CountEnabledSources(r.Context())
	sys := license.SystemInfo()
	req := map[string]interface{}{
		"type":             "tmlens-license-request",
		"schema_version":   1,
		"machine_code":     code,
		"serial_number":    serial,
		"hostname":         host,
		"platform":         "TmLens",
		"platform_version": s.Version,
		"os":               sys.OSVersion,
		"kernel":           sys.Kernel,
		"arch":             sys.Arch,
		"asset_count":      n,
		"requested_at":     time.Now().Format(time.RFC3339),
		"note":             "把本文件发给授权方换取 .lic 许可文件（内含授权范围与技术支持）；收到后在「导入许可」里上传即可生效。",
	}
	b, _ := json.MarshalIndent(req, "", "  ")
	b = append(b, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="tmlens-license-request-%s.relic"`, code))
	_, _ = w.Write(b)
	s.Store.Audit(r.Context(), currentUser(r).Username, "license.request", clientIP(r),
		map[string]interface{}{"machine_code": code, "serial_number": serial})
}

func quotaPct(used, max int) int {
	if max <= 0 {
		return 0
	}
	p := used * 100 / max
	if p > 100 {
		p = 100
	}
	return p
}

func (s *Server) handleLicenseApply(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(data) == 0 {
		fail(w, http.StatusBadRequest, "请上传授权文件内容")
		return
	}
	defer r.Body.Close()
	// 先验签拿到额度，再和当前资产数对齐；否则会出现"许可只允许 5 台、实际已接入 20 台"的错位。
	// 与注册共用 enrollMu，避免校验通过后又被并发注册抢占名额。
	c, err := s.Lic.Verify(data)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.enrollMu.Lock()
	used, err := s.Store.CountEnabledSources(r.Context())
	if err != nil {
		s.enrollMu.Unlock()
		fail(w, http.StatusInternalServerError, "统计当前资产数失败: "+err.Error())
		return
	}
	c, err = s.Lic.Apply(data)
	s.enrollMu.Unlock() // 落盘也放在锁内，避免校验通过后并发注册把名额占满
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// 额度收紧时按资产编号顺序停用超出部分：台账与历史数据都保留，只是不再计入授权。
	closed := s.enforceAssetQuota(r.Context(), c.MaxHosts)
	// 从社区版升到高授权不收紧；从高授权降到社区版时把超限的留存配置写回上限。
	s.persistClampedRetention(r.Context())
	msg := "授权已生效"
	if closed > 0 {
		msg = fmt.Sprintf("授权已生效。按资产编号顺序停用了 %d 台超出额度的资产（资产台账与历史数据均保留）", closed)
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "license.apply", clientIP(r),
		map[string]interface{}{"customer": c.Customer, "edition": c.Edition, "max_hosts": c.MaxHosts,
			"used_hosts": used, "closed_hosts": closed})
	ok(w, map[string]interface{}{"license": c, "message": msg})
}

// handleLicenseClear 清除本机已安装的许可，回到社区版。
// 用于换机、试用到期回退、或误导入他人许可等场景；授权等级降级是客户权利，不阻止。
func (s *Server) handleLicenseClear(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	prev := s.Lic.Current()
	prevID := prev.LicenseID
	prevCustomer := prev.Customer
	if err := s.Lic.Clear(); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 回退社区版后把在线/离线留存写回 30/60 上限，设置与执行口径一致。
	s.persistClampedRetention(r.Context())
	c := s.Lic.Current()
	used, _ := s.Store.CountEnabledSources(r.Context())
	// 超出社区版 50 台的资产按编号顺序停用，台账与数据保留。
	closed := s.enforceAssetQuota(r.Context(), c.MaxHosts)
	msg := "许可已清除，已恢复社区版"
	if closed > 0 {
		msg = fmt.Sprintf("许可已清除，已恢复社区版。按资产编号顺序停用了 %d 台超出 50 台上限的资产（资产台账与历史数据均保留）", closed)
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "license.clear", clientIP(r),
		map[string]interface{}{"prev_customer": prevCustomer, "prev_license_id": prevID, "used_hosts": used})
	ok(w, map[string]interface{}{"license": c, "message": msg})
}

// ---------- 用户管理 ----------

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Store.ListUsers(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": users})
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
	}
	if err := readJSON(r, &in); err != nil || in.Username == "" {
		fail(w, http.StatusBadRequest, "用户名必填")
		return
	}
	if in.Role == "" {
		in.Role = "viewer"
	}
	cfg := s.securityConfig(r.Context())
	if msg := auth.CheckPasswordPolicy(in.Password, in.Username, cfg.Password); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	if _, err := s.Store.RoleByCode(r.Context(), in.Role); err != nil {
		fail(w, http.StatusBadRequest, "角色不存在")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		fail(w, http.StatusBadRequest, "密码不符合要求或过长")
		return
	}
	u := &store.User{Username: in.Username, DisplayName: in.DisplayName, Role: in.Role, Email: strings.TrimSpace(in.Email), Phone: strings.TrimSpace(in.Phone)}
	if err := s.Store.CreateUser(r.Context(), u, hash); err != nil {
		fail(w, http.StatusBadRequest, "创建失败（用户名可能已存在）")
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "user.create", clientIP(r),
		map[string]interface{}{"username": in.Username, "role": in.Role})
	ok(w, u)
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	// 资料字段用指针区分「没传」和「传了空串」：没传就不动原值。
	// 旧写法是普通 string/bool，前端漏传一个字段就会把姓名/邮箱清空、把禁用状态改成 false。
	var in struct {
		DisplayName *string `json:"display_name"`
		Role        *string `json:"role"`
		Email       *string `json:"email"`
		Phone       *string `json:"phone"`
		Disabled    *bool   `json:"disabled"`
		Password    string  `json:"password"`
		TOTPEnabled *bool   `json:"totp_enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	target, _, err := s.Store.UserByID(r.Context(), id)
	if err != nil || target == nil {
		fail(w, http.StatusNotFound, "用户不存在")
		return
	}
	hash := ""
	if in.Password != "" {
		cfg := s.securityConfig(r.Context())
		if msg := auth.CheckPasswordPolicy(in.Password, target.Username, cfg.Password); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		hash, err = auth.HashPassword(in.Password)
		if err != nil {
			fail(w, http.StatusBadRequest, "密码不符合要求或过长")
			return
		}
	}
	upd := store.UserUpdate{Hash: hash, TOTPEnabled: in.TOTPEnabled}
	if in.DisplayName != nil {
		v := strings.TrimSpace(*in.DisplayName)
		if len([]rune(v)) > 80 {
			fail(w, http.StatusBadRequest, "姓名过长")
			return
		}
		upd.DisplayName = &v
	}
	if in.Email != nil {
		v := strings.TrimSpace(*in.Email)
		if v != "" && (!strings.Contains(v, "@") || len(v) > 160) {
			fail(w, http.StatusBadRequest, "邮箱格式不正确")
			return
		}
		upd.Email = &v
	}
	if in.Phone != nil {
		v := strings.TrimSpace(*in.Phone)
		if len(v) > 40 {
			fail(w, http.StatusBadRequest, "手机号过长")
			return
		}
		upd.Phone = &v
	}
	// 内置 admin 的角色与启用状态是最后的兜底入口：允许在这里降级或禁用，
	// 一旦操作失误就再没人能进管理端。角色字段直接忽略，禁用显式拒绝。
	if in.Role != nil && target.Username != "admin" && target.Role != "admin" {
		if *in.Role == "" {
			fail(w, http.StatusBadRequest, "角色不能为空")
			return
		}
		if _, err := s.Store.RoleByCode(r.Context(), *in.Role); err != nil {
			fail(w, http.StatusBadRequest, "角色不存在")
			return
		}
		upd.Role = in.Role
	}
	if in.Disabled != nil {
		if *in.Disabled && (target.Username == "admin" || target.ID == currentUser(r).UserID) {
			fail(w, http.StatusBadRequest, "不能禁用内置 admin 或当前登录账号")
			return
		}
		upd.Disabled = in.Disabled
	}
	// 不允许管理员在这里把「开启双因子认证」从无到有点亮：
	// 没有绑定过的账号一旦置真，用户下次登录就会被要求输入动态口令，
	// 而他从来没扫过二维码——这正是之前 admin 被锁死的根因。
	// 开启只能由用户本人登录后扫码绑定（登录期间的绑定流程），这里只允许关闭。
	if in.TOTPEnabled != nil && *in.TOTPEnabled && target.TOTPSecret == "" && !target.TOTPEnabled {
		fail(w, http.StatusBadRequest, "该账号还没有绑定验证器：请让用户登录后按提示扫码绑定，绑定成功即自动开启")
		return
	}
	// 管理员关闭某用户双因子时清掉密钥，避免下次开启复用旧密钥
	if in.TOTPEnabled != nil && !*in.TOTPEnabled {
		empty := ""
		upd.TOTPSecret = &empty
	}
	if err := s.Store.UpdateUserFull(r.Context(), id, upd); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Store.UnlockUser(r.Context(), id)
	s.Store.Audit(r.Context(), currentUser(r).Username, "user.update", clientIP(r), map[string]interface{}{"id": id})
	ok(w, map[string]string{"message": "已保存"})
}

// handleUserUnlock 管理员手动解锁被锁定的账号。
func (s *Server) handleUserUnlock(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.UnlockUser(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "user.unlock", clientIP(r), map[string]interface{}{"id": id})
	ok(w, map[string]string{"message": "已解锁"})
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteUser(r.Context(), id); err != nil {
		fail(w, http.StatusBadRequest, "删除失败（admin 账号不可删除）")
		return
	}
	ok(w, map[string]string{"message": "已删除"})
}
