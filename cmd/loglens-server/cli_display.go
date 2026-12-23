package main

// 服务端状态页的展示口径：管理地址给现场人员直接复制访问，
// 监听地址如实反映实际绑定，数据库只报状态不报产品名。

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// defaultIPv4 取第一块启用中的非回环网卡地址，作为默认管理地址。
func defaultIPv4() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, in := range ifs {
		if in.Flags&net.FlagLoopback != 0 || in.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := in.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok {
				if v4 := ipnet.IP.To4(); v4 != nil {
					return v4.String()
				}
			}
		}
	}
	return ""
}

// publicListenPort 是对外端口：nginx 在前面代理时读它的 listen，
// 否则退回到服务端自身监听端口。Web 入口只走 HTTPS，读不到时按 443 兜底。
func publicListenPort(env serverEnv, listen string) string {
	const conf = "/etc/nginx/sites-enabled/loglens.conf"
	if b, err := os.ReadFile(conf); err == nil {
		// 兼容 `listen 20443 ssl;` / `listen 443 ssl http2;` 这类带参数的写法
		if m := regexp.MustCompile(`(?m)^\s*listen\s+(\d+)`).FindSubmatch(b); len(m) == 2 {
			return string(m[1])
		}
	}
	return "443"
}

func manageAddress(env serverEnv, listen string) string {
	ip := defaultIPv4()
	if ip == "" {
		ip = "127.0.0.1"
	}
	port := publicListenPort(env, listen)
	if port == "443" {
		return "https://" + ip
	}
	return "https://" + net.JoinHostPort(ip, port)
}

// listenDisplay 未限制 IP（0.0.0.0 / ::）时统一写 0.0.0.0。
func listenDisplay(listen string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, port)
}

func logDBURL(env serverEnv) string {
	u := strings.TrimSpace(env.get("LOGLENS_CLICKHOUSE_URL", "http://127.0.0.1:8123"))
	if u == "" {
		u = "http://127.0.0.1:8123"
	}
	return strings.TrimRight(u, "/")
}

// 日志库地址可能带 HTTP Basic 认证，展示时必须把密码遮掉，日志/状态页都不能泄漏。
func logDBDisplayURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return raw
	}
	u.User = url.UserPassword(u.User.Username(), "******")
	return u.String()
}

func logDBLabel(env serverEnv) string {
	return logDBDisplayURL(logDBURL(env)) + " · 库 " + env.get("LOGLENS_CLICKHOUSE_DB", "loglens")
}

func logDBState(env serverEnv) (bool, error) {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := c.Get(logDBURL(env) + "/ping")
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(b)), "ok") {
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return true, nil
}
