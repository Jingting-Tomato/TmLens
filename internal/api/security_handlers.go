package api

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/auth"
	"github.com/loglens/loglens/internal/store"
)

// randomToken 生成 URL 安全的一次性令牌。
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ---------- 登录安全策略 / 邮件配置 ----------

func (s *Server) handleSecurityConfigGet(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	ok(w, map[string]interface{}{
		"security": s.securityConfig(r.Context()),
		"smtp":     s.smtpConfig(r.Context()),
	})
}

func (s *Server) handleSecurityConfigSave(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Security *SecurityConfig `json:"security"`
		SMTP     *SMTPConfig     `json:"smtp"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if in.Security != nil {
		c := *in.Security
		if c.MaxAttempts < 1 || c.MaxAttempts > 100 {
			c.MaxAttempts = 5
		}
		if c.LockMinutes < 1 || c.LockMinutes > 1440 {
			c.LockMinutes = 15
		}
		if c.SessionIdleMin < 1 || c.SessionIdleMin > 10080 {
			c.SessionIdleMin = 480
		}
		if err := s.Store.SetSetting(r.Context(), "security_config", c); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if in.SMTP != nil {
		if err := s.Store.SetSetting(r.Context(), "smtp_config", in.SMTP); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "security.config", clientIP(r), nil)
	ok(w, map[string]string{"message": "安全策略已保存"})
}

// ---------- TOTP 双因子 ----------

func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	dbUser, _, err := s.Store.UserByID(r.Context(), u.UserID)
	if err != nil || dbUser == nil {
		fail(w, http.StatusUnauthorized, "账号不存在")
		return
	}
	// 已经绑定并开启时不允许重新生成密钥：新密钥会立刻覆盖旧密钥，
	// 用户若没扫码就关掉页面，旧验证器失效、新验证器没绑上，下次登录直接锁死。
	if dbUser.TOTPEnabled && dbUser.TOTPSecret != "" {
		fail(w, http.StatusBadRequest, "双因子认证已开启；如需更换验证器，请先关闭再重新绑定")
		return
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 先存未启用的密钥，等用户用验证码确认后才打开 totp_enabled，
	// 避免输错二维码导致自己被锁在外面。
	if err := s.Store.UpdateUserFull(r.Context(), u.UserID, storeUserUpdateTOTP(secret)); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	issuer := s.brand(r.Context())["name"]
	if issuer == "" {
		issuer = "TmLens"
	}
	ok(w, map[string]interface{}{
		"secret": secret,
		"uri":    auth.TOTPURI(secret, dbUser.Username, issuer),
		"issuer": issuer,
	})
}

func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var in struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	dbUser, _, err := s.Store.UserByID(r.Context(), u.UserID)
	if err != nil || dbUser == nil || dbUser.TOTPSecret == "" {
		fail(w, http.StatusBadRequest, "请先获取绑定二维码")
		return
	}
	if !auth.VerifyTOTP(dbUser.TOTPSecret, in.Code) {
		fail(w, http.StatusBadRequest, "验证码不正确")
		return
	}
	yes := true
	if err := s.Store.UpdateUserFull(r.Context(), u.UserID, storeUserUpdateTOTPEnabled(&yes)); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), u.Username, "totp.enable", clientIP(r), nil)
	ok(w, map[string]string{"message": "双因子认证已开启"})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var in struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	dbUser, _, err := s.Store.UserByID(r.Context(), u.UserID)
	if err != nil || dbUser == nil {
		fail(w, http.StatusUnauthorized, "账号不存在")
		return
	}
	cfg := s.securityConfig(r.Context())
	if cfg.RequireTOTP && u.Role != "admin" {
		fail(w, http.StatusForbidden, "管理员已强制开启双因子认证")
		return
	}
	if dbUser.TOTPEnabled && !auth.VerifyTOTP(dbUser.TOTPSecret, in.Code) {
		fail(w, http.StatusBadRequest, "验证码不正确")
		return
	}
	no := false
	if err := s.Store.UpdateUserFull(r.Context(), u.UserID, storeUserUpdateTOTPEnabled(&no)); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), u.Username, "totp.disable", clientIP(r), nil)
	ok(w, map[string]string{"message": "双因子认证已关闭"})
}

// storeUserUpdateTOTP 小工具：只改密钥，不动其他字段。
func storeUserUpdateTOTP(secret string) store.UserUpdate {
	return store.UserUpdate{TOTPSecret: &secret}
}

func storeUserUpdateTOTPEnabled(v *bool) store.UserUpdate {
	return store.UserUpdate{TOTPEnabled: v}
}

// ---------- 忘记密码 / 重置 ----------

func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Email) == "" {
		fail(w, http.StatusBadRequest, "请输入注册邮箱")
		return
	}
	u, err := s.Store.UserByEmail(r.Context(), strings.TrimSpace(in.Email))
	if err != nil {
		// 不暴露账号是否存在，统一返回成功
		ok(w, map[string]string{"message": "如果该邮箱已绑定账号，重置链接已发送"})
		return
	}
	tok, err := randomToken(32)
	if err != nil {
		fail(w, http.StatusInternalServerError, "生成重置令牌失败")
		return
	}
	if err := s.Store.CreatePasswordReset(r.Context(), u.ID, tok, 30*time.Minute); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.sendResetMail(r.Context(), u.Email, tok, requestOrigin(r)); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), u.Username, "password.forgot", clientIP(r), nil)
	ok(w, map[string]string{"message": "重置链接已发送到您的邮箱"})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil || in.Token == "" || in.Password == "" {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	// 先只读校验令牌、再校验密码策略，最后才消费令牌。
	// 原来的顺序是先 Consume 再校验，密码不合规时令牌已被烧掉，用户只能重新发邮件。
	userID, err := s.Store.LookupPasswordReset(r.Context(), in.Token)
	if err != nil || userID == 0 {
		fail(w, http.StatusBadRequest, "重置链接无效或已过期")
		return
	}
	u, _, err := s.Store.UserByID(r.Context(), userID)
	if err != nil || u == nil {
		fail(w, http.StatusBadRequest, "账号不存在")
		return
	}
	cfg := s.securityConfig(r.Context())
	if msg := auth.CheckPasswordPolicy(in.Password, u.Username, cfg.Password); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		fail(w, http.StatusBadRequest, "密码不符合要求或过长")
		return
	}
	if _, err := s.Store.ConsumePasswordReset(r.Context(), in.Token); err != nil {
		fail(w, http.StatusBadRequest, "重置链接无效或已过期")
		return
	}
	if err := s.Store.UpdateUserFull(r.Context(), userID, store.UserUpdate{Hash: hash}); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Store.UnlockUser(r.Context(), userID)
	s.Store.Audit(r.Context(), u.Username, "password.reset", clientIP(r), nil)
	ok(w, map[string]string{"message": "密码已重置，请使用新密码登录"})
}
