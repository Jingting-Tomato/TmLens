package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/agent/settings"
)

// 一键安装脚本与 Agent 二进制分发。社区版/商业版都用同一套分发机制。
// 安装脚本里的 agent.json 由「Agent 配置」页的默认值生成：采集间隔、日志路径、
// 熔断阈值都跟着平台配置走，装完即生效，不必再手工改配置文件。
func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	base := publicBase(r)
	script := fmt.Sprintf(linuxInstallScript, base, s.agentConfigJSON(r, false))
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", "inline; filename=install-agent.sh")
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleInstallScriptPS1(w http.ResponseWriter, r *http.Request) {
	base := publicBase(r)
	script := fmt.Sprintf(windowsInstallScript, base, s.agentConfigJSON(r, true))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", "inline; filename=install-agent.ps1")
	_, _ = w.Write([]byte(script))
}

// agentConfigJSON 生成安装时写入的 agent.json，字段与 Agent 端 Config 一致。
func (s *Server) agentConfigJSON(r *http.Request, windows bool) string {
	cfg := s.agentDefaults(r.Context())
	base := publicBase(r)
	token := queryEnrollToken(r, s)

	paths := cfg.LogPaths
	if len(paths) == 0 && !windows {
		paths = []string{"/var/log/syslog", "/var/log/auth.log", "/var/log/kern.log", "/var/log/system.log"}
	}
	if paths == nil {
		paths = []string{}
	}
	events := cfg.WindowsEvents
	if len(events) == 0 && windows {
		events = []string{"Security", "System", "Application"}
	}
	if events == nil {
		events = []string{}
	}
	if cfg.Journal.Units == nil {
		cfg.Journal.Units = []string{}
	}

	// 用结构体而不是 map，保证写出来的 agent.json 字段顺序稳定、便于人工核对
	body := struct {
		Server        string           `json:"server"`
		EnrollToken   string           `json:"enroll_token"`
		IntervalSec   int              `json:"interval_sec"`
		HeartbeatSec  int              `json:"heartbeat_sec"`
		LogPaths      []string         `json:"log_paths"`
		Journal       settings.Journal `json:"journal"`
		WindowsEvents []string         `json:"windows_events"`
		Breaker       settings.Breaker `json:"breaker"`
	}{
		Server: base, EnrollToken: token,
		IntervalSec: cfg.IntervalSec, HeartbeatSec: cfg.HeartbeatSec,
		LogPaths: paths, Journal: cfg.Journal, WindowsEvents: events, Breaker: cfg.Breaker,
	}
	raw, _ := json.MarshalIndent(body, "", "  ")
	return string(raw)
}

// 二进制下载：只允许 loglens-agent-* 文件，防止目录穿越。
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("file"))
	if !strings.HasPrefix(name, "loglens-agent-") {
		http.NotFound(w, r)
		return
	}
	dir := os.Getenv("LOGLENS_RELEASE_DIR")
	if dir == "" {
		dir = "/opt/loglens/release"
	}
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); err != nil {
		http.Error(w, "该平台的 Agent 安装包尚未构建", http.StatusNotFound)
		return
	}
	// 按扩展名给正确的 Content-Type，浏览器才能正确落盘（尤其是 .zip）。
	ct := "application/octet-stream"
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip":
		ct = "application/zip"
	case ".exe":
		ct = "application/x-msdownload"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	http.ServeFile(w, r, p)
}

// publicBase 生成「客户端直连」的服务端地址，供安装脚本、二进制下载与 Agent 远程升级使用。
// 注意：飞牛统一网关的 /app/xxx 路径只接受浏览器会话（curl/Agent 请求会被平台拦截），
// 因此这里始终返回直连 HTTPS 端口（Docker / 飞牛版由 LOGLENS_HTTPS_PORT 指定，通常是 20443），
// 不再拼接统一网关子路径前缀。
func publicBase(r *http.Request) string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("LOGLENS_PUBLIC_URL")), "/"); v != "" {
		if !strings.Contains(v, "://") {
			v = "https://" + v
		}
		return v
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	} else if prefixedReq(r) {
		// 统一网关本身是 HTTPS，转发到容器 Unix Socket 时 r.TLS 为空，但对外仍是 https。
		scheme = "https"
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	if i := strings.Index(host, ","); i >= 0 {
		host = strings.TrimSpace(host[:i])
	}
	// 部分反代只传 X-Forwarded-Port 而 Host 头不含端口（如 nginx 的 $host），
	// 这里补上，否则 Agent 安装脚本里的上报地址会丢端口、连不上服务器。
	if fwdPort := strings.TrimSpace(r.Header.Get("X-Forwarded-Port")); fwdPort != "" {
		if _, _, err := net.SplitHostPort(host); err != nil && !strings.HasSuffix(host, ":"+fwdPort) {
			host = net.JoinHostPort(strings.Trim(host, "[]"), fwdPort)
		}
	}
	// Docker / 飞牛版把容器内 8443 映射为宿主机端口（飞牛版 20443）：
	// 经统一网关访问时 Host 头不带端口，这里补上对外端口；已是直连（Host 带端口）则原样保留。
	if p := strings.TrimSpace(os.Getenv("LOGLENS_HTTPS_PORT")); p != "" && p != "443" {
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(strings.Trim(host, "[]"), p)
		}
	}
	return scheme + "://" + host
}

// httpsPortNum 返回对外的 HTTPS 端口（Docker / 飞牛版通过 LOGLENS_HTTPS_PORT 指定），未设置返回 0。
func httpsPortNum() int {
	if v := strings.TrimSpace(os.Getenv("LOGLENS_HTTPS_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return 0
}

// syslogHostPortNum 返回宿主机对外暴露的 syslog 端口（Docker / 飞牛版映射到容器 514 的端口）。
func syslogHostPortNum() int {
	if v := strings.TrimSpace(os.Getenv("LOGLENS_SYSLOG_HOST_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return 0
}

func queryEnrollToken(r *http.Request, s *Server) string {
	if t := r.URL.Query().Get("token"); t != "" {
		return t
	}
	raw, err := s.Store.GetSetting(r.Context(), "enroll_token")
	if err != nil {
		return ""
	}
	var v struct {
		V string `json:"v"`
	}
	_ = jsonUnmarshal(raw, &v)
	return v.V
}

const linuxInstallScript = `#!/usr/bin/env bash
# TmLens Agent 一键安装（Linux / macOS）
# 采集项与熔断阈值来自平台「Agent 配置」页的默认值
set -euo pipefail
BASE="%s"

case "$(uname -s)" in
  Linux)  OS=linux ;;
  Darwin) OS=darwin ;;
  *) echo "不支持的系统: $(uname -s)"; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "不支持的架构: $(uname -m)"; exit 1 ;;
esac

# root 直接执行（容器 / 云主机常见）时无需 sudo；普通用户需有 sudo。
if [ "$(id -u)" -eq 0 ]; then
  SUDO=""
else
  if ! command -v sudo >/dev/null 2>&1; then
    echo "需要 root 权限：请用 root 执行，或安装 sudo 后重试"
    exit 1
  fi
  SUDO="sudo"
fi

download() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsSLk "$1" -o "$2"
  elif command -v wget >/dev/null 2>&1; then
    wget --no-check-certificate -qO "$2" "$1"
  else
    echo "缺少下载工具：请先安装 curl 或 wget"
    exit 1
  fi
}

echo "==> 下载 Agent ($OS/$ARCH)"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
# 平台只提供 HTTPS，且默认是自签证书：这里必须跳过证书校验，否则安装第一步就会失败。
download "$BASE/download/loglens-agent-$OS-$ARCH" "$TMP/loglens-agent"
chmod +x "$TMP/loglens-agent"

echo "==> 安装到 /opt/loglens"
$SUDO mkdir -p /opt/loglens/bin /etc/loglens
$SUDO install -m 0755 "$TMP/loglens-agent" /opt/loglens/bin/loglens-agent
# 命令行别名：装完即可 tmagent status / tmagent restart
$SUDO ln -sf /opt/loglens/bin/loglens-agent /usr/local/bin/tmagent 2>/dev/null || true

echo "==> 生成配置"
$SUDO tee /etc/loglens/agent.json >/dev/null <<'AGENTCFG'
%s
AGENTCFG

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  echo "==> 注册 systemd 服务"
  $SUDO tee /etc/systemd/system/loglens-agent.service >/dev/null <<'EOF'
[Unit]
Description=TmLens Agent
After=network-online.target

[Service]
Type=simple
ExecStart=/opt/loglens/bin/loglens-agent -config /etc/loglens/agent.json
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
  $SUDO systemctl daemon-reload
  $SUDO systemctl enable --now loglens-agent
  sleep 2
  $SUDO systemctl --no-pager status loglens-agent | head -12 || true
else
  echo "未检测到 systemd，可手动运行：/opt/loglens/bin/loglens-agent -config /etc/loglens/agent.json"
fi

echo ""
echo "完成。稍后可在 TmLens 控制台「主机监控」看到该主机。"
echo "常用命令：tmagent status 看状态 / tmagent restart 重启 / tmagent logs -f 看日志"
`

const windowsInstallScript = `# TmLens Agent 安装脚本（Windows，需管理员 PowerShell）
# 采集项与熔断阈值来自平台「Agent 配置」页的默认值
$ErrorActionPreference = "Stop"
$Server = "%s"
# 平台默认使用自签证书，Windows PowerShell 5.1 没有 -SkipCertificateCheck，
# 这里直接放行证书校验（仅影响本脚本的下载与上报，Agent 自身也不校验自签证书）。
[System.Net.ServicePointManager]::ServerCertificateValidationCallback = { $true }
[System.Net.ServicePointManager]::SecurityProtocol = [System.Net.SecurityProtocolType]::Tls12

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) {
  Write-Host "请以管理员身份运行 PowerShell（右键开始菜单 → 终端(管理员)）后重试。"
  exit 1
}

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$dir = "C:\ProgramData\TmLens"
New-Item -ItemType Directory -Force -Path $dir | Out-Null

Write-Host "==> 下载 Agent (windows/$arch)"
$exe = Join-Path $dir "loglens-agent.exe"
Invoke-WebRequest -Uri "$Server/download/loglens-agent-windows-$arch.exe" -OutFile $exe -UseBasicParsing
# 去掉浏览器/网络下载留下的「来自 Internet」标记，避免 SmartScreen / 杀软按下载文件拦截
try { Unblock-File -Path $exe -ErrorAction SilentlyContinue } catch { }

Write-Host "==> 写入配置"
$json = @'
%s
'@
Set-Content -Path (Join-Path $dir "agent.json") -Value $json -Encoding UTF8

Write-Host "==> 注册计划任务（开机自启）"
$argLine = '-config "' + (Join-Path $dir "agent.json") + '"'
$action = New-ScheduledTaskAction -Execute $exe -Argument $argLine
$trigger = New-ScheduledTaskTrigger -AtStartup
$principal = New-ScheduledTaskPrincipal -UserId "SYSTEM" -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskName LogLensAgent -Action $action -Trigger $trigger -Principal $principal -Force | Out-Null
Start-ScheduledTask -TaskName LogLensAgent

Write-Host "==> 生成命令行入口 tmagent"
# 与 Linux 的 /usr/local/bin/tmagent 对齐：批处理转发所有参数
$cmdPath = Join-Path $dir "tmagent.cmd"
# 注意：模板由 fmt.Sprintf 渲染，批处理的参数占位符要写成「百分号 + 星号」并转义一次
$cmdText = '@echo off' + [Environment]::NewLine + '"' + $exe + '" %%*'
Set-Content -Path $cmdPath -Value $cmdText -Encoding ASCII

Write-Host ""
Write-Host "完成。请回到 TmLens 控制台确认主机已上线。"
Write-Host "常用命令：$cmdPath status（把 $dir 加入 PATH 后可直接用 tmagent status）"
`

var _ = runtime.GOOS
