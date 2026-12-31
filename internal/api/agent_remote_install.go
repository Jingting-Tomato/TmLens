package api

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// handleAgentRemoteInstall 从平台侧 SSH 到目标 Linux 服务器执行一键安装。
// 目标是「点一下就远程装好」，不把脚本文件丢给用户；凭据仅用于本次连接，不落库、不写日志。
func (s *Server) handleAgentRemoteInstall(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		Host         string `json:"host"`
		Port         int    `json:"port"`
		Username     string `json:"username"`
		AuthType     string `json:"auth_type"`
		Password     string `json:"password"`
		PrivateKey   string `json:"private_key"`
		SudoPassword string `json:"sudo_password"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	host := strings.TrimSpace(in.Host)
	user := strings.TrimSpace(in.Username)
	port := in.Port
	if port == 0 {
		port = 22
	}
	if host == "" || strings.ContainsAny(host, " \t\r\n/'\"\\") || len(host) > 255 {
		fail(w, http.StatusBadRequest, "请填写有效的目标服务器 IP 或域名")
		return
	}
	if port < 1 || port > 65535 {
		fail(w, http.StatusBadRequest, "SSH 端口需为 1-65535")
		return
	}
	if user == "" || strings.ContainsAny(user, " \t\r\n") || len(user) > 128 {
		fail(w, http.StatusBadRequest, "请填写 SSH 用户名")
		return
	}

	var auth []ssh.AuthMethod
	switch in.AuthType {
	case "key":
		key := strings.TrimSpace(in.PrivateKey)
		if key == "" {
			fail(w, http.StatusBadRequest, "请填写 SSH 私钥内容")
			return
		}
		signer, err := ssh.ParsePrivateKey([]byte(key))
		if err != nil {
			if in.Password == "" {
				fail(w, http.StatusBadRequest, "SSH 私钥格式不正确；如私钥有口令请一并填写")
				return
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(in.Password))
			if err != nil {
				fail(w, http.StatusBadRequest, "SSH 私钥口令不正确或私钥格式错误")
				return
			}
		}
		auth = append(auth, ssh.PublicKeys(signer))
	default:
		if in.Password == "" {
			fail(w, http.StatusBadRequest, "请填写 SSH 密码或改用私钥认证")
			return
		}
		auth = append(auth, ssh.Password(in.Password))
	}

	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // 内网自管服务器，首次连接无 known_hosts
		Timeout:         12 * time.Second,
	})
	if err != nil {
		msg := "SSH 连接失败：" + friendlySSHErr(err, addr)
		fail(w, http.StatusBadGateway, msg)
		return
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		fail(w, http.StatusInternalServerError, "创建 SSH 会话失败："+err.Error())
		return
	}
	defer session.Close()

	// 安装脚本由本平台提供，地址固定来自 publicBase（直连 HTTPS 端口），不接受用户输入拼接。
	// 注意：sudo -S 要从 SSH 的 stdin 读密码，不能把脚本用管道喂给 sudo（否则 sudo 会把脚本首行当密码）。
	// 先以普通用户下载到临时文件，再交给 sudo 执行，最后清理。
	base := strings.ReplaceAll(publicBase(r), "'", "'\\''")
	sudo := ""
	switch {
	case user == "root":
		sudo = ""
	case strings.TrimSpace(in.SudoPassword) != "":
		sudo = "sudo -S -p '' "
	default:
		sudo = "sudo -n "
	}
	cmd := "f=$(mktemp /tmp/tmlens-install-XXXXXX.sh) && curl -fsSLk '" + base +
		"/install-agent.sh' -o \"$f\" && " + sudo + "bash \"$f\"; rc=$?; rm -f \"$f\"; exit $rc"

	stdin, err := session.StdinPipe()
	if err != nil {
		fail(w, http.StatusInternalServerError, "建立 SSH 输入通道失败")
		return
	}
	defer stdin.Close()
	var out bytes.Buffer
	session.Stdout = &limitedWriter{buf: &out, max: 32 << 10}
	session.Stderr = session.Stdout

	done := make(chan error, 1)
	if err := session.Start(cmd); err != nil {
		fail(w, http.StatusInternalServerError, "执行安装命令失败："+err.Error())
		return
	}
	go func() {
		if user != "root" && strings.TrimSpace(in.SudoPassword) != "" {
			_, _ = stdin.Write([]byte(strings.TrimSpace(in.SudoPassword) + "\n"))
		}
		done <- session.Wait()
	}()

	select {
	case err := <-done:
		if err != nil {
			text := strings.TrimSpace(out.String())
			if text == "" {
				text = err.Error()
			}
			if len(text) > 1500 {
				text = text[len(text)-1500:]
			}
			fail(w, http.StatusBadGateway, "远程安装失败："+friendlyInstallErr(text))
			return
		}
		text := strings.TrimSpace(out.String())
		if len(text) > 4000 {
			text = text[len(text)-4000:]
		}
		ok(w, map[string]interface{}{
			"host":   host,
			"status": "ok",
			"output": text,
			"hint":   "安装已完成，稍后可在「在线主机」看到该服务器，或在「资产管理」补全台账信息。",
		})
	case <-time.After(3 * time.Minute):
		_ = session.Close()
		fail(w, http.StatusGatewayTimeout, "远程安装超时（3 分钟）：请检查目标机是否能访问 "+base+" 以及 sudo 密码是否正确")
	case <-r.Context().Done():
		_ = session.Close()
	}
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	left := w.max - w.buf.Len()
	if left <= 0 {
		return len(p), nil
	}
	if len(p) > left {
		p = p[:left]
	}
	return w.buf.Write(p)
}

func friendlySSHErr(err error, addr string) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "authentication failed") || strings.Contains(msg, "unable to authenticate"):
		return "认证失败，请核对 SSH 用户名、密码或私钥"
	case strings.Contains(msg, "connection refused"):
		return "目标机 " + addr + " 拒绝连接，请检查 SSH 服务与端口"
	case strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "timeout"):
		return "连接目标机 " + addr + " 超时，请检查网络与防火墙"
	case strings.Contains(msg, "no such host"):
		return "无法解析目标主机 " + addr
	case strings.Contains(msg, "unsupported"):
		return "SSH 算法不兼容，请确认目标机为 OpenSSH 服务"
	default:
		if len(msg) > 160 {
			msg = msg[:160]
		}
		return msg
	}
}

func friendlyInstallErr(text string) string {
	switch {
	case strings.Contains(text, "sudo:"), strings.Contains(text, "password"):
		return "目标机需要 sudo 密码但未提供或不正确，请填写 sudo 密码后重试。原始输出：" + text
	case strings.Contains(text, "Could not resolve"), strings.Contains(text, "Failed to connect"),
		strings.Contains(text, "Connection refused"), strings.Contains(text, "SSL"):
		return "目标机无法访问本平台安装地址，请检查目标机到本服务器的网络连通性。原始输出：" + text
	case strings.Contains(text, "curl: (60)"), strings.Contains(text, "certificate"):
		return "目标机校验 HTTPS 证书失败，请检查安装命令中的证书参数。原始输出：" + text
	default:
		return text
	}
}
