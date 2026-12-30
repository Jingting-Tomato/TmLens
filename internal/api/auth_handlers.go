package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/auth"
	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/store"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		Code      string `json:"code"` // 二阶段：TOTP 验证码
		Challenge string `json:"challenge"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	// 错误提示统一为「用户名或密码错误」，不泄露账号是否存在、是否锁定。
	badCred := func() { fail(w, http.StatusUnauthorized, "用户名或密码错误") }

	if in.Challenge != "" {
		// 二阶段：只接受短时效 challenge，不能再传密码直接绕过。
		claims, err := s.Auth.ParseChallenge(in.Challenge)
		if err != nil || claims.Purpose != "totp" {
			badCred()
			return
		}
		u, _, err := s.Store.UserByID(r.Context(), claims.UserID)
		if err != nil || u == nil || u.Disabled ||
			(u.LockedUntil != nil && u.LockedUntil.After(time.Now())) ||
			!u.TOTPEnabled || !auth.VerifyTOTP(u.TOTPSecret, in.Code) {
			badCred()
			return
		}
		s.issueLogin(w, r, u)
		return
	}

	cfg := s.securityConfig(r.Context())
	u, hash, err := s.Store.UserByUsername(r.Context(), in.Username)
	if err != nil || !auth.CheckPassword(hash, in.Password) {
		// 用户存在时记失败次数；不存在时不做任何副作用，避免被用来锁死他人账号。
		if err == nil {
			locked, _ := s.Store.RecordLoginFailure(r.Context(), u.ID, cfg.MaxAttempts, cfg.LockMinutes)
			if locked {
				s.Store.Audit(r.Context(), u.Username, "login.lock", clientIP(r), nil)
			}
		}
		badCred()
		return
	}
	if u.Disabled {
		fail(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if u.LockedUntil != nil && u.LockedUntil.After(time.Now()) {
		fail(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	// 出厂默认密码：先强制改密再放行。下发 pwd_change 用途的短时效 challenge，
	// 前端跳到改密界面；改密成功后由 handleLoginPasswordChange 接着走下面的 OTP 流程。
	if u.MustChangePassword {
		chal, err := s.Auth.IssueChallengeFor(u.ID, auth.PurposePwdChange)
		if err != nil {
			fail(w, http.StatusInternalServerError, "签发改密令牌失败")
			return
		}
		ok(w, map[string]interface{}{
			"need_change_password": true, "challenge": chal,
			"username": u.Username, "display_name": u.DisplayName,
		})
		return
	}
	s.afterPasswordVerified(w, r, u)
}

// afterPasswordVerified 密码已通过校验（且非出厂默认密码）后的统一放行逻辑：
// 需要双因子的账号进入二阶段，不下发正式令牌。登录与首次改密成功后都走这里，
// 保证「改完密码 → 仍需扫码绑定 OTP → 才登录」这条链路不会被跳过。
func (s *Server) afterPasswordVerified(w http.ResponseWriter, r *http.Request, u *store.User) {
	cfg := s.securityConfig(r.Context())
	// 密码正确后：需要双因子的账号进入二阶段，不下发正式令牌。
	// 这里必须区分「已绑定」和「未绑定」两种情况：
	//   · 已绑定 → 下发 totp 用途的 challenge，前端输动态口令；
	//   · 未绑定但策略要求 OTP → 下发 totp_bind 用途的 challenge，前端先扫码绑定再放行。
	// 以前对未绑定用户也直接下发 totp，前端只能显示输码框，而用户从没扫过二维码，
	// 结果第一次开启 OTP 的人就被锁在门外（历史事故）。绑定流程同时适用于 admin，
	// 但绑定失败可以关掉页面重新登录、重新生成密钥，不会再锁死账号。
	// 历史脏数据（totp_enabled 为真但密钥为空）按未绑定处理，顺带把开关纠正回去。
	if u.TOTPEnabled && u.TOTPSecret == "" {
		no := false
		_ = s.Store.UpdateUserFull(r.Context(), u.ID, store.UserUpdate{TOTPEnabled: &no})
		u.TOTPEnabled = false
	}
	hasBound := u.TOTPEnabled && u.TOTPSecret != ""
	if cfg.RequireTOTP && !hasBound {
		chal, err := s.Auth.IssueChallengeFor(u.ID, auth.PurposeTOTPBind)
		if err != nil {
			fail(w, http.StatusInternalServerError, "签发绑定令牌失败")
			return
		}
		ok(w, map[string]interface{}{
			"need_2fa_bind": true, "challenge": chal,
			"username": u.Username, "display_name": u.DisplayName,
		})
		return
	}
	if hasBound {
		chal, err := s.Auth.IssueChallenge(u.ID)
		if err != nil {
			fail(w, http.StatusInternalServerError, "签发验证令牌失败")
			return
		}
		ok(w, map[string]interface{}{"need_2fa": true, "challenge": chal})
		return
	}
	s.issueLogin(w, r, u)
}

// handleLoginBindSetup 登录期间绑定 OTP 的第一步：凭绑定用途的 challenge 取二维码。
// 这一步还没登录成功，所以不能走 handleTOTPSetup（那里依赖已登录的 currentUser）。
func (s *Server) handleLoginBindSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Challenge string `json:"challenge"`
	}
	if err := readJSON(r, &in); err != nil || in.Challenge == "" {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	claims, err := s.Auth.ParseChallengeFor(in.Challenge, auth.PurposeTOTPBind)
	if err != nil {
		fail(w, http.StatusUnauthorized, "绑定会话已过期，请重新登录")
		return
	}
	u, _, err := s.Store.UserByID(r.Context(), claims.UserID)
	if err != nil || u == nil || u.Disabled {
		fail(w, http.StatusUnauthorized, "账号不存在或已被禁用")
		return
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 先落库但保持未启用：用户输错验证码时开关仍是关的，可以重新登录再来一遍。
	if err := s.Store.UpdateUserFull(r.Context(), u.ID, store.UserUpdate{TOTPSecret: &secret}); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	issuer := s.brand(r.Context())["name"]
	if issuer == "" {
		issuer = "TmLens"
	}
	ok(w, map[string]interface{}{
		"secret":   secret,
		"uri":      auth.TOTPURI(secret, u.Username, issuer),
		"issuer":   issuer,
		"username": u.Username,
	})
}

// handleLoginBindVerify 登录期间绑定的第二步：验证 6 位码，绑定成功后直接放行登录。
func (s *Server) handleLoginBindVerify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil || in.Challenge == "" {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	claims, err := s.Auth.ParseChallengeFor(in.Challenge, auth.PurposeTOTPBind)
	if err != nil {
		fail(w, http.StatusUnauthorized, "绑定会话已过期，请重新登录")
		return
	}
	u, _, err := s.Store.UserByID(r.Context(), claims.UserID)
	if err != nil || u == nil || u.Disabled || u.TOTPSecret == "" {
		fail(w, http.StatusBadRequest, "请先获取绑定二维码")
		return
	}
	if !auth.VerifyTOTP(u.TOTPSecret, strings.TrimSpace(in.Code)) {
		fail(w, http.StatusBadRequest, "验证码不正确，请确认手机时间与验证器是否同步")
		return
	}
	yes := true
	if err := s.Store.UpdateUserFull(r.Context(), u.ID, store.UserUpdate{TOTPEnabled: &yes}); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), u.Username, "totp.bind", clientIP(r), nil)
	u.TOTPEnabled = true
	s.issueLogin(w, r, u)
}

// handleLoginPasswordChange 首次登录强制改密：凭登录阶段下发的 pwd_change challenge
// 设置新密码，成功后清掉 must_change_password 标志，再接回 OTP 判断 / 正式登录。
// 这里不验旧密码——challenge 本身就证明这一步的密码已通过校验。
func (s *Server) handleLoginPasswordChange(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Challenge   string `json:"challenge"`
		NewPassword string `json:"new_password"`
	}
	if err := readJSON(r, &in); err != nil || in.Challenge == "" || in.NewPassword == "" {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	claims, err := s.Auth.ParseChallengeFor(in.Challenge, auth.PurposePwdChange)
	if err != nil {
		fail(w, http.StatusUnauthorized, "改密会话已过期，请重新登录")
		return
	}
	u, _, err := s.Store.UserByID(r.Context(), claims.UserID)
	if err != nil || u == nil || u.Disabled {
		fail(w, http.StatusUnauthorized, "账号不存在或已被禁用")
		return
	}
	if !u.MustChangePassword {
		// 幂等：已经改过就别再改一次，直接放行后续流程。
		s.afterPasswordVerified(w, r, u)
		return
	}
	if msg := auth.CheckPasswordPolicy(in.NewPassword, u.Username, s.securityConfig(r.Context()).Password); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	hash, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		fail(w, http.StatusInternalServerError, "生成密码失败")
		return
	}
	no := false
	if err := s.Store.UpdateUserFull(r.Context(), u.ID, store.UserUpdate{Hash: hash, MustChangePassword: &no}); err != nil {
		fail(w, http.StatusInternalServerError, "修改密码失败")
		return
	}
	u.MustChangePassword = false
	s.Store.Audit(r.Context(), u.Username, "change_password", clientIP(r), nil)
	// 改完密码接着走 OTP：开了令牌验证就扫码/输码，否则直接签发登录令牌。
	s.afterPasswordVerified(w, r, u)
}

// normalizeRole 修正存量数据里 role 为空的历史账号（RBAC 上线前建的用户）。
// admin 是内置超级管理员，role 缺失必须回填为 admin，否则签出的令牌无权限点，
// 全站 API 返回 403。其他用户保持原值，由角色表决定权限。
func normalizeRole(u *store.User) {
	if u.Role == "" && u.Username == "admin" {
		u.Role = "admin"
	}
}

func (s *Server) issueLogin(w http.ResponseWriter, r *http.Request, u *store.User) {
	normalizeRole(u)
	tok, exp, err := s.Auth.Issue(u.ID, u.Username, u.Role)
	if err != nil {
		fail(w, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	_ = s.Store.TouchLogin(r.Context(), u.ID)
	s.Store.Audit(r.Context(), u.Username, "login", clientIP(r), nil)
	ok(w, map[string]interface{}{"token": tok, "expires_at": exp, "user": u})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	claims := currentUser(r)
	// 顶栏要显示姓名/头像、个人资料页要回显邮箱手机，JWT claims 里没有这些字段，
	// 每次 /auth/me 从库里读最新一条；读不到（用户刚被删）才退回 claims。
	me := &store.User{
		ID: claims.UserID, Username: claims.Username, Role: claims.Role, DisplayName: claims.Username,
	}
	if dbUser, _, err := s.Store.UserByID(r.Context(), claims.UserID); err == nil && dbUser != nil {
		me = dbUser
	}
	u := claims
	c := s.Lic.Current()
	// 授权额度按「当前启用的资产台账」实时统计：停用即释放名额，重新启用再占名额。
	used, _ := s.Store.CountEnabledSources(r.Context())
	perms := []string{}
	if u.Role == "admin" {
		perms = []string{"*"}
	} else if role, err := s.Store.RoleByCode(r.Context(), u.Role); err == nil && role != nil {
		perms = role.Permissions
	}
	cfg := s.securityConfig(r.Context())
	ok(w, map[string]interface{}{
		"user": me, "edition": c.Edition, "customer": c.Customer,
		"max_hosts": c.MaxHosts, "used_hosts": used, "features": c.Features,
		"expires_at": c.ExpiresAt,
		"version":    s.Version, "auth_mode": "local",
		"brand":              s.brand(r.Context()),
		"permissions":        perms,
		"permission_modules": permissionModules,
		"session_idle_min":   cfg.SessionIdleMin,
	})
}

// 默认品牌：与 TmRay 等 Tm 系列产品保持同一套视觉语言。
var defaultBrand = map[string]string{
	"name":     "TmLens",
	"subtitle": "日志审计与主机监控平台",
	"tagline":  "日志采集 · 主机指标 · 安全告警 · 资产发现",
}

func (s *Server) brand(ctx context.Context) map[string]string {
	out := map[string]string{}
	for k, v := range defaultBrand {
		out[k] = v
	}
	for key, field := range map[string]string{
		"brand_name": "name", "brand_subtitle": "subtitle", "brand_tagline": "tagline",
	} {
		raw, err := s.Store.GetSetting(ctx, key)
		if err != nil {
			continue
		}
		var v struct {
			V string `json:"v"`
		}
		if jsonUnmarshal(raw, &v) == nil && strings.TrimSpace(v.V) != "" {
			out[field] = v.V
		}
	}
	// 飞牛定制版在副标题末尾加标识，便于与通用版区分。
	if s.Fnos && !strings.Contains(out["subtitle"], "飞牛定制版") {
		out["subtitle"] = strings.TrimSpace(out["subtitle"]) + "（飞牛定制版）"
	}
	// 上传过 logo 就用它，否则前端继续用 TM 方块
	if name := s.currentLogo(); name != "" {
		if fi, err := os.Stat(filepath.Join(s.brandDir(), name)); err == nil {
			out["logo"] = "/api/brand/logo?v=" + strconv.FormatInt(fi.ModTime().Unix(), 10)
		}
	}
	// 全屏背景图：上传后登录页整屏（含窗口）都换成这张图
	if name := s.currentBackground(); name != "" {
		if fi, err := os.Stat(filepath.Join(s.brandDir(), name)); err == nil {
			out["background"] = "/api/brand/bg?v=" + strconv.FormatInt(fi.ModTime().Unix(), 10)
		}
	}
	// 登录页左侧图：只替换左半屏，右侧表单仍是白底
	if name := s.currentHero(); name != "" {
		if fi, err := os.Stat(filepath.Join(s.brandDir(), name)); err == nil {
			out["hero"] = "/api/brand/hero?v=" + strconv.FormatInt(fi.ModTime().Unix(), 10)
		}
	}
	return out
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var in struct {
		Old string `json:"old_password"`
		New string `json:"new_password"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if msg := auth.CheckPasswordPolicy(in.New, u.Username, s.securityConfig(r.Context()).Password); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	dbUser, hash, err := s.Store.UserByUsername(r.Context(), u.Username)
	if err != nil || dbUser == nil || !auth.CheckPassword(hash, in.Old) {
		fail(w, http.StatusBadRequest, "原密码不正确")
		return
	}
	newHash, err := auth.HashPassword(in.New)
	if err != nil {
		fail(w, http.StatusBadRequest, "密码不符合要求或过长")
		return
	}
	if err := s.Store.UpdateUser(r.Context(), dbUser.ID, dbUser.DisplayName, dbUser.Role, dbUser.Disabled, newHash); err != nil {
		fail(w, http.StatusInternalServerError, "修改失败")
		return
	}
	s.Store.Audit(r.Context(), u.Username, "change_password", clientIP(r), nil)
	ok(w, map[string]string{"message": "密码已更新"})
}

// handleUpdateProfile 本人修改个人资料：姓名 / 邮箱 / 手机号 / 头像。
// 头像前端压缩后以 data URL 传来，这里只做大小与格式的基本约束，防止把库撑爆。
func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var in struct {
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Avatar      string `json:"avatar"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Email = strings.TrimSpace(in.Email)
	in.Phone = strings.TrimSpace(in.Phone)
	if in.Email != "" && (!strings.Contains(in.Email, "@") || len(in.Email) > 160) {
		fail(w, http.StatusBadRequest, "邮箱格式不正确")
		return
	}
	if len(in.Phone) > 40 || len(in.DisplayName) > 80 {
		fail(w, http.StatusBadRequest, "姓名或手机号过长")
		return
	}
	// 头像允许清空；非空时只收图片 data URL，且限制 512KB（前端已压缩到更小）。
	if in.Avatar != "" {
		if !strings.HasPrefix(in.Avatar, "data:image/") || len(in.Avatar) > 512*1024 {
			fail(w, http.StatusBadRequest, "头像格式不正确或过大（上限 512KB）")
			return
		}
	}
	dbUser, _, err := s.Store.UserByID(r.Context(), u.UserID)
	if err != nil || dbUser == nil {
		fail(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err := s.Store.UpdateProfile(r.Context(), dbUser.ID, in.DisplayName, in.Email, in.Phone, in.Avatar); err != nil {
		fail(w, http.StatusInternalServerError, "保存失败")
		return
	}
	s.Store.Audit(r.Context(), u.Username, "update_profile", clientIP(r), nil)
	updated, _, _ := s.Store.UserByID(r.Context(), dbUser.ID)
	ok(w, map[string]interface{}{"user": updated, "message": "个人资料已更新"})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	c := s.Lic.Current()
	ok(w, map[string]interface{}{
		"product":      "TmLens",
		"version":      s.Version,
		"edition":      c.Edition,
		"customer":     c.Customer,
		"max_hosts":    c.MaxHosts,
		"nmap":         s.Scan.Available(),
		"nmap_version": s.Scan.Version(r.Context()),
		"brand":        s.brand(r.Context()),
		"fnos":         s.Fnos,
		// public_base 是客户端（Agent / curl / 浏览器下载）应使用的直连地址：
		// 容器与飞牛版会带上宿主机映射端口（如 https://10.0.0.200:20443），不走统一网关子路径。
		"public_base":  publicBase(r),
		"https_port":   httpsPortNum(),
		"syslog_port":  syslogHostPortNum(),
	})
}

// ---------- 总览 ----------

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hosts, err := s.Store.ListHosts(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 与主机监控页同口径：只统计资产台账里「主机监控」开关打开的主机，
	// 否则关掉开关后页面上 0 台，总览卡片却还显示健康/有台数。
	if hosts, err = s.Store.FilterMonitored(ctx, hosts); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	online := 0
	for _, h := range hosts {
		if h.Status == "online" {
			online++
		}
	}
	// 首页时间范围：整个看板共用一套窗口与分桶，切 24 小时 / 7 天 / 30 天时所有统计同步变化。
	// 也支持自定义 from/to（timeWindow），默认 24 小时。
	window := 24 * time.Hour
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("range"))) {
	case "7d", "7", "week":
		window = 7 * 24 * time.Hour
	case "30d", "30", "month":
		window = 30 * 24 * time.Hour
	}
	from, to := timeWindow(r, window)
	step := overviewStep(to.Sub(from))
	stats, err := s.Logs.LogStats(ctx, from, to, step)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 首页「安全中心」与安全中心页面同口径：只统计安全类告警，运维类在事件中心。
	alertCount, _ := s.Store.CountAlertsByStatus(ctx, "security")
	trend, _ := s.Store.AlertTrend(ctx, from, to, step, "security")
	trendAll, _ := s.Store.AlertTrend(ctx, from, to, step)
	eventTrend, _ := s.Store.EventTrend(ctx, from, to, step)
	alertLevels, _ := s.Store.AlertLevelCounts(ctx, from, to, "security")
	recent, _ := s.Store.ListAlerts(ctx, store.AlertQuery{Status: "open", Category: "security", Limit: 8})
	if recent == nil {
		recent = []*store.Alert{}
	}
	assets, _ := s.Store.CountAssets(ctx)
	eventCount, _ := s.Store.CountEventsByStatus(ctx)
	recentEvents, _ := s.Store.ListEvents(ctx, store.EventQuery{Status: "new", Limit: 6})
	if recentEvents == nil {
		recentEvents = []*store.Event{}
	}
	c := s.Lic.Current()
	// 与许可页、启用校验同口径：当前启用的资产台账数（实时口径）
	usedAssets, _ := s.Store.CountEnabledSources(ctx)

	// 首页主机健康：只带渲染所需的字段，避免把整行 Host（labels 等）都塞进响应
	hostList := make([]map[string]interface{}, 0, len(hosts))
	for _, h := range hosts {
		hostList = append(hostList, map[string]interface{}{
			"id": h.ID, "hostname": h.Hostname, "ip": h.IP, "status": h.Status,
			"os_name": h.OSName, "mode": h.Mode,
			"cpu_pct": h.CPU, "mem_pct": h.Mem, "disk_pct": h.Disk,
			"last_seen": h.LastSeen,
		})
	}

	// 大屏监控：数据接入链路（syslog 收发）、在线日志水位、Agent 在线数。
	// 这些查询都很轻，失败时给零值，不让整个总览接口挂掉。
	ingest := map[string]interface{}{"enabled": false}
	if s.Syslog != nil {
		ingest = map[string]interface{}{
			"enabled": true, "received": int64(0), "inserted": int64(0),
			"failed": int64(0), "dropped": int64(0), "queue_depth": 0,
		}
		st := s.Syslog.Stats()
		ingest["received"] = st.Received
		ingest["inserted"] = st.Inserted
		ingest["failed"] = st.Failed
		ingest["dropped"] = st.Dropped
		ingest["queue_depth"] = st.QueueDepth
		ingest["last_message_at"] = st.LastMessage
		ingest["last_source_ip"] = st.LastSourceIP
		ingest["uptime_sec"] = st.UptimeSec
	}
	storageInfo := &store.LogStorageInfo{}
	if s.Logs != nil {
		if info, err := s.Logs.LogStorageInfo(ctx); err == nil && info != nil {
			storageInfo = info
		}
	}
	files, archiveBytes, _, archiveRows, _ := s.Store.ArchiveSum(ctx)
	diskPct, diskTotal := s.diskUsage()
	agentOnline := 0
	for _, h := range hosts {
		if h.Status == "online" && h.Mode != "syslog" {
			agentOnline++
		}
	}
	// 大屏「留存」显示实际生效天数，而不是授权上限（旗舰版上限 0 = 不受限）。
	sp := s.loadStoragePolicies(ctx)

	// 大屏「当前设备状态」：平台所在宿主机（本机）的实时资源占用，与顶栏同一份采样。
	var hostStat interface{}
	if s.Host != nil {
		hostStat = s.Host.Snapshot()
	}

	ok(w, map[string]interface{}{
		"hosts":     map[string]int{"total": len(hosts), "online": online, "offline": len(hosts) - online},
		"host_list": hostList,
		"host":      hostStat,
		"logs":      stats,
		"monitor": map[string]interface{}{
			"ingest": ingest,
			"storage": map[string]interface{}{
				"online_rows": storageInfo.Rows, "online_bytes": storageInfo.Bytes,
				"oldest":        storageInfo.Oldest,
				"archive_files": files, "archive_bytes": archiveBytes, "archive_rows": archiveRows,
				"disk_pct": diskPct, "disk_total": diskTotal,
				"online_days": sp.Online.Days, "offline_days": sp.Offline.Days,
			},
			"agent_online": agentOnline,
			"nmap":         s.Scan.Available(),
		},
		"alerts":        alertCount,
		"assets":        assets,
		"trend":         trend,
		"trend_all":     trendAll,
		"event_trend":   eventTrend,
		"alert_levels":  alertLevels,
		"range":         map[string]interface{}{"from": from, "to": to, "step_sec": int(step.Seconds()), "window_sec": int(to.Sub(from).Seconds())},
		"recent":        recent,
		"events":        eventCount,
		"recent_events": recentEvents,
		"license": map[string]interface{}{
			"edition": c.Edition, "customer": c.Customer, "max_hosts": c.MaxHosts,
			"used": usedAssets, "expires_at": c.ExpiresAt, "reason": s.Lic.Reason,
		},
		"nmap": s.Scan.Available(),
	})
}

// ---------- Agent 上报 ----------

func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hostname     string `json:"hostname"`
		OS           string `json:"os"`
		OSName       string `json:"os_name"`
		Arch         string `json:"arch"`
		Kernel       string `json:"kernel"`
		AgentVersion string `json:"agent_version"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.Hostname == "" {
		fail(w, http.StatusBadRequest, "hostname 不能为空")
		return
	}

	raw, err := s.Store.GetSetting(r.Context(), "enroll_token")
	if err != nil {
		fail(w, http.StatusInternalServerError, "平台未初始化注册令牌")
		return
	}
	var et struct {
		V string `json:"v"`
	}
	_ = jsonUnmarshal(raw, &et)
	if r.Header.Get("X-Enroll-Token") != et.V {
		fail(w, http.StatusUnauthorized, "注册令牌不正确")
		return
	}

	// 授权额度校验与落库必须串行：并发注册会各自读到"还有余额"，一起冲破上限。
	s.enrollMu.Lock()
	defer s.enrollMu.Unlock()

	// 已注册过的主机（同名）允许重复注册，不占用新的授权名额
	exists := false
	if h, err := s.Store.HostByHostname(r.Context(), in.Hostname); err == nil && h != nil {
		exists = true
	}
	if !exists {
		// 授权口径统一为「当前启用的资产台账数」，和授权页、启用校验完全一致。
		n, err := s.Store.CountEnabledSources(r.Context())
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if okAdd, msg := s.Lic.CanAddHost(n); !okAdd {
			fail(w, http.StatusForbidden, "LICENSE_LIMIT: "+msg)
			return
		}
	}

	host, err := s.Store.EnrollHost(r.Context(), store.HostInput{
		Hostname: in.Hostname, IP: agentIP(r), OS: in.OS, OSName: in.OSName,
		Arch: in.Arch, Kernel: in.Kernel, AgentVersion: in.AgentVersion,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "注册失败: "+err.Error())
		return
	}
	token, err := s.Store.AgentToken(r.Context(), host.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取 Agent Token 失败")
		return
	}
	ok(w, map[string]interface{}{
		"host_id": host.ID, "hostname": host.Hostname,
		"agent_token": token, "server_time": time.Now(),
	})
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	h := currentHost(r)
	var in struct {
		AgentVersion string         `json:"agent_version"`
		Breaker      map[string]any `json:"breaker"`
	}
	_ = readJSON(r, &in)
	if err := s.Store.TouchHost(r.Context(), h.ID); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Store.UpdateAgentVersion(r.Context(), h.ID, in.AgentVersion)
	// 熔断状态随心跳上报：页面用它在主机列表 / Agent 管理里标出「熔断中」。
	// 旧版 Agent 不带该字段，保持上次状态不动。
	if in.Breaker != nil {
		if raw, err := json.Marshal(map[string]any{
			"breaker": in.Breaker, "at": time.Now().UTC().Format(time.RFC3339),
		}); err == nil {
			_ = s.Store.SetAgentState(r.Context(), h.ID, raw)
		}
	}
	// 心跳顺带拉取待执行指令：在线的主机才能收到指令，天然满足"只对在线主机下发"。
	tasks, _ := s.Store.PullAgentTasks(r.Context(), h.ID)
	// 简化 JSON：指令只给 Agent 需要的字段
	out := make([]map[string]interface{}, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, map[string]interface{}{
			"id": t.ID, "type": t.Type, "payload": t.Payload,
		})
	}
	ok(w, map[string]interface{}{"ok": true, "server_time": time.Now().Unix(), "tasks": out})
}

// handleAgentTaskAck Agent 回报某条指令的执行结果。
func (s *Server) handleAgentTaskAck(w http.ResponseWriter, r *http.Request) {
	h := currentHost(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusBadRequest, "无效的指令 ID")
		return
	}
	var in struct {
		OK     bool   `json:"ok"`
		Result string `json:"result"`
	}
	_ = readJSON(r, &in)
	if err := s.Store.AckAgentTask(r.Context(), h.ID, id, in.OK, in.Result); err != nil {
		fail(w, http.StatusNotFound, "指令不存在或不属于该主机")
		return
	}
	ok(w, map[string]interface{}{"ok": true})
}

func (s *Server) handleAgentMetrics(w http.ResponseWriter, r *http.Request) {
	h := currentHost(r)
	// Agent 采集开关关掉后整批丢弃：只保心跳，指标曲线、阈值事件都不再更新。
	if !h.AgentEnabled {
		_ = s.Store.TouchHost(r.Context(), h.ID)
		noteAgentDrop(h.ID, "指标", "这台主机的 Agent 采集开关是关闭的")
		ok(w, map[string]int{"accepted": 0, "disabled": 1})
		return
	}
	// 主机监控开关关掉后不再采样：直接回空结果，指标曲线与阈值事件都不再更新。
	if on, err := s.Store.HostMonitored(r.Context(), h); err != nil || !on {
		if err != nil {
			log.Printf("[agent] 判定主机监控开关失败，指标已丢弃：主机 %s: %v", h.ID, err)
		} else {
			noteAgentDrop(h.ID, "指标", "资产台账里这台主机的「主机监控」是关闭的")
		}
		ok(w, map[string]int{"accepted": 0, "disabled": 1})
		return
	}
	var in struct {
		Samples []struct {
			TS       float64        `json:"ts"`
			CPUPct   float64        `json:"cpu_pct"`
			MemPct   float64        `json:"mem_pct"`
			SwapPct  float64        `json:"swap_pct"`
			Load1    float64        `json:"load1"`
			Load5    float64        `json:"load5"`
			Load15   float64        `json:"load15"`
			DiskPct  float64        `json:"disk_pct"`
			NetRxBps float64        `json:"net_rx_bps"`
			NetTxBps float64        `json:"net_tx_bps"`
			ProcNum  int            `json:"proc_count"`
			Details  *store.Details `json:"details"`
		} `json:"samples"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	metrics := make([]*store.Metric, 0, len(in.Samples))
	for _, sp := range in.Samples {
		ts := time.Now()
		if sp.TS > 0 {
			ts = time.UnixMilli(int64(sp.TS * 1000))
		}
		metrics = append(metrics, &store.Metric{
			HostID: h.ID, TS: ts, CPUPct: sp.CPUPct, MemPct: sp.MemPct, SwapPct: sp.SwapPct,
			Load1: sp.Load1, Load5: sp.Load5, Load15: sp.Load15, DiskPct: sp.DiskPct,
			NetRxBps: sp.NetRxBps, NetTxBps: sp.NetTxBps, ProcNum: sp.ProcNum, Details: sp.Details,
		})
	}
	if err := s.Store.InsertMetrics(r.Context(), metrics); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Store.TouchHost(r.Context(), h.ID)
	for _, m := range metrics {
		s.Engine.EvaluateMetric(r.Context(), h, m)
	}
	// 采样汇总成日志：走的是和采集入库同一条 Loop（InsertLogs → 旁路钩子），
	// 所以事件订阅、转发不用为指标单独开一套通道。
	// 汇总失败只记日志，绝不能影响采样入库——监控数据比一条采样日志重要。
	if s.MetricLog != nil {
		var snaps []*store.LogEntry
		for _, m := range metrics {
			if e := s.MetricLog.Add(h, m); e != nil {
				snaps = append(snaps, e)
			}
		}
		if len(snaps) > 0 {
			if _, err := s.Logs.InsertLogs(r.Context(), snaps); err != nil {
				log.Printf("[metriclog] 采样日志写入失败: %v", err)
			}
		}
	}
	ok(w, map[string]int{"accepted": len(metrics)})
}

func (s *Server) handleAgentLogs(w http.ResponseWriter, r *http.Request) {
	h := currentHost(r)
	var in struct {
		Lines []struct {
			Source string  `json:"source"`
			Line   string  `json:"line"`
			TS     float64 `json:"ts"`
		} `json:"lines"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if len(in.Lines) > 5000 {
		in.Lines = in.Lines[:5000]
	}
	// Agent 采集开关关掉：整批丢弃，仍返回成功，避免 Agent 重试堆积。
	if !h.AgentEnabled {
		_ = s.Store.TouchHost(r.Context(), h.ID)
		noteAgentDrop(h.ID, "日志", "这台主机的 Agent 采集开关是关闭的")
		ok(w, map[string]int{"accepted": 0, "dropped": len(in.Lines)})
		return
	}
	// 资产台账关掉了这台主机的「日志审计」：整批丢弃，但仍然返回成功，
	// 让 Agent 不必重试。主机监控走的是另一个接口，不受这个开关影响。
	if s.Syslog != nil && s.Syslog.LogAuditOff(h.IP, h.Hostname) {
		_ = s.Store.TouchHost(r.Context(), h.ID)
		noteAgentDrop(h.ID, "日志", "资产台账里这台主机的「日志审计」是关闭的")
		ok(w, map[string]int{"accepted": 0, "dropped": len(in.Lines)})
		return
	}
	entries := make([]*store.LogEntry, 0, len(in.Lines))
	hostname := h.Hostname
	for _, l := range in.Lines {
		e := parseLine(l.Line, hostname, l.Source)
		if e == nil {
			continue
		}
		e.HostID = h.ID
		if l.TS > 0 && (e.TS.IsZero() || time.Since(e.TS) > 24*time.Hour) {
			e.TS = time.UnixMilli(int64(l.TS * 1000))
		}
		entries = append(entries, e)
	}
	n, err := s.Logs.InsertLogs(r.Context(), entries)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Store.TouchHost(r.Context(), h.ID)
	s.Engine.EvaluateLogs(r.Context(), h, entries)
	ok(w, map[string]int{"accepted": n})
}

var _ = fmt.Sprintf
var _ = license.Community
