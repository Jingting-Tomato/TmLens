// Package scan 通过 nmap 做无 Agent 的资产发现：存活主机、开放端口、服务指纹、MAC/厂商。
// 说明：nmap 只能拿到网络层画像；CPU/内存/磁盘等指标必须由 Agent（或 SNMP/SSH 采集）提供。
package scan

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

type Scanner struct {
	nmapPath string
}

func New() *Scanner {
	p, err := exec.LookPath("nmap")
	if err != nil {
		p = ""
	}
	return &Scanner{nmapPath: p}
}

func (s *Scanner) Available() bool { return s.nmapPath != "" }

func (s *Scanner) Version(ctx context.Context) string {
	if s.nmapPath == "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, s.nmapPath, "--version").Output()
	if err != nil {
		return ""
	}
	line := strings.SplitN(string(out), "\n", 2)[0]
	return strings.TrimSpace(line)
}

type Result struct {
	Hosts []HostResult
	Ports int
}

type HostResult struct {
	IP       string
	Hostname string
	MAC      string
	Vendor   string
	OSGuess  string
	Ports    []store.PortInfo
}

// Scan 执行一次扫描。args 是用户追加的 nmap 参数（如 -sV -O），会做白名单校验。
func (s *Scanner) Scan(ctx context.Context, target, ports, extraArgs string) (*Result, error) {
	if s.nmapPath == "" {
		return nil, errors.New("服务器未安装 nmap，请使用完整离线安装包重装或更新")
	}
	if err := validateTarget(target); err != nil {
		return nil, err
	}
	if ports == "" {
		ports = "22,80,443,445,3306,3389,5432,6379,8080,8443"
	}
	args := []string{"-sT", "-Pn", "-T4", "--open", "-oX", "-", "-p", sanitizePorts(ports)}
	for _, a := range strings.Fields(extraArgs) {
		if allowedArg(a) {
			args = append(args, a)
		}
	}
	args = append(args, target)

	runCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, s.nmapPath, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("nmap 执行失败: %v %s", err, strings.TrimSpace(errBuf.String()))
	}
	return parseXML(out.Bytes())
}

func validateTarget(t string) error {
	if t == "" || len(t) > 128 {
		return errors.New("扫描目标不合法")
	}
	for _, r := range t {
		switch {
		case r >= '0' && r <= '9', r == '.', r == '/', r == ',', r == '-', r == ':', r == 'a', r == 'f', r == 'A', r == 'F':
		default:
			return fmt.Errorf("扫描目标含非法字符: %c", r)
		}
	}
	return nil
}

func sanitizePorts(p string) string {
	ok := true
	for _, r := range p {
		if !(r >= '0' && r <= '9') && r != ',' && r != '-' {
			ok = false
			break
		}
	}
	if !ok || len(p) > 512 {
		return "22,80,443"
	}
	return p
}

// 只允许无害的性能/指纹参数，禁止脚本引擎与提权相关操作。
func allowedArg(a string) bool {
	switch a {
	case "-sV", "--version-light", "-O", "--osscan-guess", "-A", "-T2", "-T3", "-T4", "-F", "-n", "-v":
		return true
	}
	return false
}

// ---------- nmap XML 结构 ----------

type nmapRun struct {
	Hosts []xmlHost `xml:"host"`
}

type xmlHost struct {
	Status    xmlStatus   `xml:"status"`
	Addresses []xmlAddr   `xml:"address"`
	Hostnames []xmlHName  `xml:"hostnames>hostname"`
	Ports     []xmlPort   `xml:"ports>port"`
	OS        []xmlOS     `xml:"os>osmatch"`
}

type xmlStatus struct {
	State string `xml:"state,attr"`
}

type xmlAddr struct {
	Addr     string `xml:"addr,attr"`
	AddrType string `xml:"addrtype,attr"`
	Vendor   string `xml:"vendor,attr"`
}

type xmlHName struct {
	Name string `xml:"name,attr"`
}

type xmlPort struct {
	Protocol string    `xml:"protocol,attr"`
	PortID   int       `xml:"portid,attr"`
	State    xmlState  `xml:"state"`
	Service  xmlSvc    `xml:"service"`
}

type xmlState struct {
	State string `xml:"state,attr"`
}

type xmlSvc struct {
	Name    string `xml:"name,attr"`
	Product string `xml:"product,attr"`
	Version string `xml:"version,attr"`
}

type xmlOS struct {
	Name    string `xml:"name,attr"`
	Accuracy string `xml:"accuracy,attr"`
}

func parseXML(data []byte) (*Result, error) {
	var run nmapRun
	if err := xml.Unmarshal(data, &run); err != nil {
		return nil, fmt.Errorf("解析 nmap 结果失败: %w", err)
	}
	res := &Result{}
	for _, h := range run.Hosts {
		if h.Status.State != "up" {
			continue
		}
		hr := HostResult{}
		for _, a := range h.Addresses {
			switch a.AddrType {
			case "ipv4", "ipv6":
				hr.IP = a.Addr
			case "mac":
				hr.MAC = a.Addr
				hr.Vendor = a.Vendor
			}
		}
		if len(h.Hostnames) > 0 {
			hr.Hostname = h.Hostnames[0].Name
		}
		for _, p := range h.Ports {
			if p.State.State != "open" {
				continue
			}
			hr.Ports = append(hr.Ports, store.PortInfo{
				Port: p.PortID, Proto: p.Protocol, State: p.State.State,
				Service: p.Service.Name, Product: p.Service.Product, Version: p.Service.Version,
			})
		}
		if len(h.OS) > 0 {
			hr.OSGuess = h.OS[0].Name
		}
		res.Ports += len(hr.Ports)
		res.Hosts = append(res.Hosts, hr)
	}
	return res, nil
}
