package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// agentReleaseVersion 读构建时写入的版本号文件（release/AGENT_VERSION）。
// 没有这个文件就说明平台还没构建过 Agent 包，升级功能按不可用处理。
func agentReleaseVersion() string {
	raw, err := os.ReadFile(filepath.Join(agentReleaseDir(), "AGENT_VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// agentPlatform 把主机上报的 os/os_name/arch 归一成包名里的 OS 与架构。
// Agent 端 arch 用的是 runtime.GOARCH（amd64/arm64），但早期版本可能上报 uname 的值。
func agentPlatform(osName, osStr, arch string) (string, string) {
	osText := strings.ToLower(strings.TrimSpace(osName + " " + osStr))
	goos := "linux"
	switch {
	case strings.Contains(osText, "windows"):
		goos = "windows"
	case strings.Contains(osText, "darwin"), strings.Contains(osText, "mac os"), strings.Contains(osText, "macos"):
		goos = "darwin"
	}
	goarch := "amd64"
	a := strings.ToLower(strings.TrimSpace(arch))
	if strings.Contains(a, "arm64") || strings.Contains(a, "aarch64") {
		goarch = "arm64"
	}
	return goos, goarch
}

// agentRelease 描述「平台这边已经备好的 Agent 包」，前端据此判断要不要显示「升级」。
type agentRelease struct {
	Version   string `json:"version"`   // 平台构建出的 Agent 版本，未知时为空
	Platform  string `json:"platform"`  // 例如 linux/amd64
	File      string `json:"file"`      // release 目录里的文件名
	Available bool   `json:"available"` // 该平台的包已构建
}

// resolveAgentRelease 计算某台主机对应的 Agent 包与版本。
func (s *Server) resolveAgentRelease(r *http.Request, osName, osStr, arch string) agentRelease {
	goos, goarch := agentPlatform(osName, osStr, arch)
	file := "loglens-agent-" + goos + "-" + goarch
	if goos == "windows" {
		file += ".exe"
	}
	rel := agentRelease{Platform: goos + "/" + goarch, File: file}
	rel.Version = agentReleaseVersion()
	if _, err := os.Stat(filepath.Join(agentReleaseDir(), file)); err == nil {
		rel.Available = true
	}
	return rel
}

// agentDownloadURL 是目标主机拉取该包的地址（与安装脚本同一套路径）。
func agentDownloadURL(r *http.Request, file string) string {
	return publicBase(r) + "/download/" + file
}
