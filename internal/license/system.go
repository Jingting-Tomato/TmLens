// 部署主机的系统信息：授权页要展示「系统版本 + 架构」，
// 许可申请文件也带上，方便授权方判断该许可适配哪种安装包。
package license

import (
	"os"
	"runtime"
	"strings"
)

// SysInfo 是 /api/license 返回的 system 字段。
type SysInfo struct {
	OSName    string `json:"os_name"`    // 发行版名，如 Ubuntu
	OSVersion string `json:"os_version"` // 发行版完整版本，如 Ubuntu 24.04.1 LTS
	Kernel    string `json:"kernel"`     // 内核版本，如 6.8.0-45-generic
	Arch      string `json:"arch"`       // 习惯叫法，如 x86_64 / aarch64
	ArchGo    string `json:"arch_go"`    // Go 的 GOARCH，如 amd64 / arm64
	CPUs      int    `json:"cpus"`       // 逻辑核数
}

// SystemInfo 读取部署主机信息。都走文件读取，不调用外部命令，
// 拿不到就留空，绝不影响授权接口本身。
func SystemInfo() SysInfo {
	info := SysInfo{
		Arch:   archName(runtime.GOARCH),
		ArchGo: runtime.GOARCH,
		CPUs:   runtime.NumCPU(),
	}

	name, version := osRelease()
	info.OSName = name
	info.OSVersion = version
	if info.OSVersion == "" {
		info.OSVersion = osName(runtime.GOOS)
	}
	if info.OSName == "" {
		info.OSName = osName(runtime.GOOS)
	}

	// Linux 内核版本；其他系统没有这个文件，留空即可。
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		info.Kernel = strings.TrimSpace(string(b))
	}
	return info
}

// osRelease 解析 /etc/os-release，取 NAME 与 PRETTY_NAME。
func osRelease() (name, version string) {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "", ""
	}
	kv := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		kv[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	name = kv["NAME"]
	version = kv["PRETTY_NAME"]
	if version == "" {
		version = strings.TrimSpace(kv["NAME"] + " " + kv["VERSION"])
	}
	return strings.TrimSpace(name), version
}

// archName 把 GOARCH 换成 uname -m 的习惯叫法，避免界面上出现 amd64/arm64 这类开发术语。
func archName(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "386":
		return "x86"
	case "arm64":
		return "aarch64"
	case "arm":
		return "armv7"
	default:
		return goarch
	}
}

func osName(goos string) string {
	switch goos {
	case "linux":
		return "Linux"
	case "windows":
		return "Windows"
	case "darwin":
		return "macOS"
	default:
		return goos
	}
}
