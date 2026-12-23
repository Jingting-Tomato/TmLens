package api

import (
	"crypto/tls"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 平台管理 → 系统设置 →「访问与安全」。
// 三件事都在宿主机侧：SSH 管理开关与端口、HTTPS 监听端口、Web 证书。
// 所有落盘/reload 都由 /usr/local/bin/tmlens-sysops 执行，本文件只做参数校验与状态解析。

type accessStatus struct {
	HTTPSPort      int    `json:"https_port"`
	CertSource     string `json:"cert_source"` // self / custom
	CertSubject    string `json:"cert_subject"`
	CertIssuer     string `json:"cert_issuer"`
	CertNotBefore  string `json:"cert_not_before"`
	CertNotAfter   string `json:"cert_not_after"`
	CertSelfSigned bool   `json:"cert_self_signed"`
	SSHEnabled     bool   `json:"ssh_enabled"`
	SSHPort        int    `json:"ssh_port"`
	SSHActivation  string `json:"ssh_activation"` // socket / service
}

// readAccessStatus 跑 access-show 并解析 key=value。
func readAccessStatus() (*accessStatus, string, error) {
	out, err := sysops("access-show")
	if err != nil {
		return nil, out, err
	}
	st := &accessStatus{HTTPSPort: 443, SSHPort: 22}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "https_port":
			st.HTTPSPort, _ = strconv.Atoi(v)
		case "cert_source":
			st.CertSource = v
		case "cert_subject":
			st.CertSubject = v
		case "cert_issuer":
			st.CertIssuer = v
		case "cert_not_before":
			st.CertNotBefore = v
		case "cert_not_after":
			st.CertNotAfter = v
		case "cert_self_signed":
			st.CertSelfSigned = v == "1"
		case "ssh_enabled":
			st.SSHEnabled = v == "1"
		case "ssh_port":
			st.SSHPort, _ = strconv.Atoi(v)
		case "ssh_activation":
			st.SSHActivation = v
		}
	}
	return st, out, nil
}

// fnosAccessStatus 飞牛版不调用宿主机 tmlens-sysops（容器内不存在该脚本，调用会直接报错）。
// 端口与入口由飞牛应用包固定，返回只读状态避免设置页报错或显示默认 443。
func (s *Server) fnosAccessStatus() *accessStatus {
	port := 20443
	if v := strings.TrimSpace(os.Getenv("LOGLENS_HTTPS_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			port = n
		}
	}
	return &accessStatus{HTTPSPort: port, CertSource: "self", CertSelfSigned: true, SSHPort: 22}
}

func (s *Server) handleAccessGet(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Fnos {
		ok(w, s.fnosAccessStatus())
		return
	}
	st, raw, err := readAccessStatus()
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取访问配置失败: "+raw)
		return
	}
	ok(w, st)
}

func (s *Server) handleAccessPost(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if s.Fnos {
		fail(w, http.StatusForbidden, "飞牛版由飞牛系统统一管理端口、证书与 SSH，应用内不可修改")
		return
	}
	var in struct {
		Action  string `json:"action"` // ssh | https-port | cert | cert-reset
		Enabled bool   `json:"enabled"`
		Port    int    `json:"port"`
		Cert    string `json:"cert"`
		Key     string `json:"key"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}

	var out string
	var err error
	switch in.Action {
	case "ssh":
		if in.Port < 1 || in.Port > 65535 {
			fail(w, http.StatusBadRequest, "SSH 端口需为 1-65535")
			return
		}
		mode := "off"
		if in.Enabled {
			mode = "on"
		}
		out, err = sysops("access-ssh", mode, strconv.Itoa(in.Port))
	case "https-port":
		if in.Port < 1 || in.Port > 65535 {
			fail(w, http.StatusBadRequest, "端口需为 1-65535")
			return
		}
		out, err = sysops("access-https-port", strconv.Itoa(in.Port))
	case "cert":
		if strings.TrimSpace(in.Cert) == "" || strings.TrimSpace(in.Key) == "" {
			fail(w, http.StatusBadRequest, "请同时提供证书与私钥内容")
			return
		}
		// 先在内存里校验一遍：格式不对、或钥匙不是一对，直接给明确提示，不必动系统文件。
		if _, e := tls.X509KeyPair([]byte(in.Cert), []byte(in.Key)); e != nil {
			fail(w, http.StatusBadRequest, "证书或私钥不可用："+e.Error())
			return
		}
		if e := s.applyCert(in.Cert, in.Key); e != nil {
			fail(w, http.StatusBadRequest, e.Error())
			return
		}
		out = "证书已更新"
	case "cert-reset":
		out, err = sysops("access-https-reset")
	default:
		fail(w, http.StatusBadRequest, "未知操作")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, strings.TrimSpace(out))
		return
	}
	st, raw, e2 := readAccessStatus()
	if e2 != nil {
		// 变更已经生效，只是回读失败：把脚本原文回给前端，避免误报失败。
		ok(w, map[string]interface{}{"message": out, "detail": raw})
		return
	}
	if strings.TrimSpace(out) == "" {
		out = "已保存"
	}
	ok(w, map[string]interface{}{"message": out, "status": st, "https_port": st.HTTPSPort})
}

// applyCert 把证书写到临时文件（0600）再交给受控脚本安装，结束后立即删除。
// 走文件而不是命令行参数：证书是多行 PEM，塞进 argv 既受长度限制也容易被转义搅坏。
func (s *Server) applyCert(certPEM, keyPEM string) error {
	dir, err := os.MkdirTemp("", "tmlens-cert-")
	if err != nil {
		return errString("创建临时目录失败: " + err.Error())
	}
	defer os.RemoveAll(dir)
	crt := filepath.Join(dir, "server.crt")
	key := filepath.Join(dir, "server.key")
	if err := os.WriteFile(crt, []byte(certPEM), 0o600); err != nil {
		return errString("写入证书失败: " + err.Error())
	}
	if err := os.WriteFile(key, []byte(keyPEM), 0o600); err != nil {
		return errString("写入私钥失败: " + err.Error())
	}
	if out, err := sysops("access-https-cert", crt, key); err != nil {
		return errString(strings.TrimSpace(out))
	}
	return nil
}

// errString 让校验失败沿用「返回给用户看的提示」通道，不必额外定义错误类型。
type errString string

func (e errString) Error() string { return string(e) }
