package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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

func publicBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	// 部分反代只传 X-Forwarded-Port 而 Host 头不含端口（如 nginx 的 $host），
	// 这里补上，否则 Agent 安装脚本里的上报地址会丢端口、连不上服务器。
	if fwdPort := r.Header.Get("X-Forwarded-Port"); fwdPort != "" {
		if _, _, err := net.SplitHostPort(host); err != nil && !strings.HasSuffix(host, ":"+fwdPort) {
			host = net.JoinHostPort(host, fwdPort)
		}
	}
	// 统一网关子路径部署：只有从网关前缀进来的请求才需要把前缀带进脚本与下载链接；
	// 直连 20443 的请求仍按根路径生成，避免链接落到不存在的路径。
	if p := strings.TrimRight(strings.TrimSpace(os.Getenv("LOGLENS_PATH_PREFIX")), "/"); p != "" && prefixedReq(r) {
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		return scheme + "://" + host + p
	}
	return scheme + "://" + host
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

echo "==> 下载 Agent ($OS/$ARCH)"
TMP=$(mktemp -d)
# 平台只提供 HTTPS，且默认是自签证书：这里必须跳过证书校验，否则安装第一步就会失败。
curl -fsSLk "$BASE/download/loglens-agent-$OS-$ARCH" -o "$TMP/loglens-agent"
chmod +x "$TMP/loglens-agent"

echo "==> 安装到 /opt/loglens"
sudo mkdir -p /opt/loglens/bin /etc/loglens
sudo install -m 0755 "$TMP/loglens-agent" /opt/loglens/bin/loglens-agent
# 命令行别名：装完即可 tmagent status / tmagent restart
sudo ln -sf /opt/loglens/bin/loglens-agent /usr/local/bin/tmagent 2>/dev/null || true

echo "==> 生成配置"
sudo tee /etc/loglens/agent.json >/dev/null <<'AGENTCFG'
%s
AGENTCFG

if command -v systemctl >/dev/null 2>&1; then
  echo "==> 注册 systemd 服务"
  sudo tee /etc/systemd/system/loglens-agent.service >/dev/null <<'EOF'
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
  sudo systemctl daemon-reload
  sudo systemctl enable --now loglens-agent
  sleep 2
  sudo systemctl --no-pager status loglens-agent | head -12
else
  echo "未检测到 systemd，请手动运行：sudo /opt/loglens/bin/loglens-agent -config /etc/loglens/agent.json"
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

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$dir = "C:\ProgramData\TmLens"
New-Item -ItemType Directory -Force -Path $dir | Out-Null

Write-Host "==> 下载 Agent (windows/$arch)"
$exe = Join-Path $dir "loglens-agent.exe"
Invoke-WebRequest -Uri "$Server/download/loglens-agent-windows-$arch.exe" -OutFile $exe -UseBasicParsing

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
