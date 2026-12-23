package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"strings"

	"github.com/loglens/loglens/internal/auth"
)

// SecurityConfig 登录安全策略，存 settings.security_config。
// 全部有默认值；缺省时不锁账号、不强制双因子，升级后行为不变。
type SecurityConfig struct {
	MaxAttempts       int                  `json:"max_attempts"`
	LockMinutes       int                  `json:"lock_minutes"`
	SessionIdleMin    int                  `json:"session_idle_min"`
	Password          auth.PasswordPolicy  `json:"password"`
	RequireTOTP       bool                 `json:"require_totp"`
}

func DefaultSecurityConfig() SecurityConfig {
	return SecurityConfig{
		MaxAttempts: 5, LockMinutes: 15, SessionIdleMin: 480,
		Password: auth.DefaultPasswordPolicy(), RequireTOTP: false,
	}
}

func (s *Server) securityConfig(ctx context.Context) SecurityConfig {
	cfg := DefaultSecurityConfig()
	raw, err := s.Store.GetSetting(ctx, "security_config")
	if err != nil || len(raw) == 0 {
		return cfg
	}
	var in struct {
		MaxAttempts    *int                `json:"max_attempts"`
		LockMinutes    *int                `json:"lock_minutes"`
		SessionIdleMin *int                `json:"session_idle_min"`
		Password       *auth.PasswordPolicy `json:"password"`
		RequireTOTP    *bool               `json:"require_totp"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return cfg
	}
	if in.MaxAttempts != nil && *in.MaxAttempts > 0 {
		cfg.MaxAttempts = *in.MaxAttempts
	}
	if in.LockMinutes != nil && *in.LockMinutes > 0 {
		cfg.LockMinutes = *in.LockMinutes
	}
	if in.SessionIdleMin != nil && *in.SessionIdleMin > 0 {
		cfg.SessionIdleMin = *in.SessionIdleMin
	}
	if in.Password != nil {
		cfg.Password = *in.Password
	}
	if in.RequireTOTP != nil {
		cfg.RequireTOTP = *in.RequireTOTP
	}
	return cfg
}

// SMTPConfig 邮件发送配置，用于「忘记密码」自助重置。
type SMTPConfig struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Pass    string `json:"pass"`
	From    string `json:"from"`
	UseTLS  bool   `json:"use_tls"`
	Enabled bool   `json:"enabled"`
}

func (s *Server) smtpConfig(ctx context.Context) SMTPConfig {
	cfg := SMTPConfig{Port: 587, UseTLS: true}
	raw, err := s.Store.GetSetting(ctx, "smtp_config")
	if err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

// sendResetMail 发送密码重置邮件。未配置 SMTP 时返回明确错误，
// 让后端能给用户可读提示而不是静默丢弃。origin 由请求头还原，便于单端口部署。
func (s *Server) sendResetMail(ctx context.Context, to, token, origin string) error {
	cfg := s.smtpConfig(ctx)
	if !cfg.Enabled || cfg.Host == "" || cfg.From == "" {
		return fmt.Errorf("管理员尚未配置邮件服务，请联系管理员重置密码")
	}
	port := cfg.Port
	if port <= 0 {
		port = 587
	}
	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", port))
	link := fmt.Sprintf("%s/reset-password?token=%s", strings.TrimRight(origin, "/"), token)
	subject := "重置登录密码"
	body := "您收到这封邮件是因为有人请求重置登录密码。\n\n" +
		"请在 30 分钟内打开下面的链接设置新密码：\n" + link + "\n\n" +
		"如果不是您本人操作，请忽略这封邮件。\n"
	msg := "From: " + cfg.From + "\r\nTo: " + to + "\r\nSubject: " + subject +
		"\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body

	var conn net.Conn
	var err error
	if cfg.UseTLS {
		conn, err = tls.Dial("tcp", addr, &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = net.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接邮件服务器失败: %v", err)
	}
	defer conn.Close()
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if cfg.User != "" {
		authMech := smtp.PlainAuth("", cfg.User, cfg.Pass, cfg.Host)
		if err := client.Auth(authMech); err != nil {
			return fmt.Errorf("邮件服务器认证失败: %v", err)
		}
	}
	if err := client.Mail(cfg.From); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	return w.Close()
}

// requestOrigin 从请求还原站点地址，邮件里的重置链接据此生成。
func requestOrigin(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); v != "" {
		return v + "://" + r.Host
	}
	if r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}
