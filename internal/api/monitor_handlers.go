package api

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// 主机监控的「测试连接」与「单独保存配置」接口。
// agent 探测走主机心跳表；snmp 发一个最小 v2c GetRequest；api 走一次 HTTP GET。

type monitorTestIn struct {
	Mode   string         `json:"mode"`
	Config map[string]any `json:"config"`
	Host   string         `json:"host"` // 关联资产的 host_id / 主机名，agent 用
}

func cfgStr(cfg map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := cfg[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func cfgInt(cfg map[string]any, key string, def int) int {
	s := cfgStr(cfg, key)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

func (s *Server) handleMonitorTest(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in monitorTestIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "agent" && mode != "snmp" && mode != "api" {
		fail(w, http.StatusBadRequest, "未知的监控方式")
		return
	}
	if in.Config == nil {
		in.Config = map[string]any{}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	switch mode {
	case "agent":
		s.testAgentMonitor(ctx, w, in)
	case "snmp":
		testSNMPMonitor(ctx, w, in.Config)
	case "api":
		testAPIMonitor(ctx, w, in.Config)
	}
}

// agent：按 host_id 或主机名/地址在主机表里找已注册 Agent，返回心跳在线状态。
func (s *Server) testAgentMonitor(ctx context.Context, w http.ResponseWriter, in monitorTestIn) {
	key := strings.TrimSpace(in.Host)
	if key == "" {
		key = cfgStr(in.Config, "host", "hostname", "ip")
	}
	if key == "" {
		fail(w, http.StatusBadRequest, "未找到关联主机：请先在资产里匹配到已安装 Agent 的主机")
		return
	}
	hosts, err := s.Store.ListHosts(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取主机失败: "+err.Error())
		return
	}
	var hit *store.Host
	for _, h := range hosts {
		if h.ID == key || strings.EqualFold(h.Hostname, key) || h.IP == key {
			hit = h
			break
		}
	}
	if hit == nil {
		fail(w, http.StatusNotFound, "没找到这台主机的 Agent：请确认已安装并上线")
		return
	}
	if strings.EqualFold(hit.Status, "online") {
		ok(w, map[string]any{
			"ok": true, "host": hit.Hostname, "ip": hit.IP,
			"version": hit.AgentVersion, "last_seen": hit.LastSeen,
			"detail": fmt.Sprintf("Agent 当前可用 · %s · 版本 %s", hit.Hostname, hit.AgentVersion),
		})
		return
	}
	fail(w, http.StatusBadGateway, "Agent 当前离线：最后心跳 "+fmtAgoTime(hit.LastSeen))
}

func fmtAgoTime(t *time.Time) string {
	if t == nil {
		return "未知"
	}
	d := time.Since(*t)
	if d < time.Minute {
		return "刚刚"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	}
	return fmt.Sprintf("%.1f 小时前", d.Hours())
}

// snmp：发最小 SNMP v2c GetRequest(sysDescr.0)，收到合法 GetResponse 即视为可达。
func testSNMPMonitor(ctx context.Context, w http.ResponseWriter, cfg map[string]any) {
	host := cfgStr(cfg, "host", "address", "ip")
	if host == "" {
		fail(w, http.StatusBadRequest, "请填写设备地址")
		return
	}
	port := cfgInt(cfg, "port", 161)
	community := cfgStr(cfg, "community")
	if community == "" {
		community = "public"
	}
	version := strings.ToLower(cfgStr(cfg, "version"))
	verByte := byte(1) // v2c
	if version == "v1" {
		verByte = 0
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		fail(w, http.StatusBadGateway, "连接 SNMP 失败: "+err.Error())
		return
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	packet := snmpGetPacket(verByte, community, uint32(time.Now().UnixNano()))
	if _, err := conn.Write(packet); err != nil {
		fail(w, http.StatusBadGateway, "发送 SNMP 请求失败: "+err.Error())
		return
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		fail(w, http.StatusBadGateway, "未收到 SNMP 响应（检查 community / 端口 / ACL）: "+err.Error())
		return
	}
	desc := parseSNMPDesc(buf[:n])
	if desc == "" {
		desc = fmt.Sprintf("收到 SNMP 响应（%d 字节）", n)
	}
	ok(w, map[string]any{"ok": true, "detail": desc, "host": host, "port": port})
}

// snmpGetPacket 构造一个最小的 SNMP GetRequest BER 报文，OID = 1.3.6.1.2.1.1.1.0。
func snmpGetPacket(version byte, community string, reqID uint32) []byte {
	oid := []byte{0x2b, 0x06, 0x01, 0x02, 0x01, 0x01, 0x01, 0x00} // 1.3.6.1.2.1.1.1.0
	// varbind: SEQUENCE { OID, NULL }
	vb := append([]byte{0x06, byte(len(oid))}, oid...)
	vb = append(vb, 0x05, 0x00)
	vb = append([]byte{0x30, byte(len(vb))}, vb...)
	// varbind list
	vbl := append([]byte{0x30, byte(len(vb))}, vb...)
	// GetRequest PDU = A0 { request-id, error=0, error-index=0, vbl }
	pdu := []byte{0x02, 0x04}
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, reqID)
	pdu = append(pdu, b...)
	pdu = append(pdu, 0x02, 0x01, 0x00, 0x02, 0x01, 0x00)
	pdu = append(pdu, vbl...)
	if len(pdu) < 128 {
		pdu = append([]byte{0xa0, byte(len(pdu))}, pdu...)
	} else {
		pdu = append([]byte{0xa0, 0x81, byte(len(pdu))}, pdu...)
	}
	// message: SEQUENCE { version, community, pdu }
	msg := []byte{0x02, 0x01, version}
	comm := []byte(community)
	msg = append(msg, 0x04, byte(len(comm)))
	msg = append(msg, comm...)
	msg = append(msg, pdu...)
	if len(msg) < 128 {
		msg = append([]byte{0x30, byte(len(msg))}, msg...)
	} else {
		msg = append([]byte{0x30, 0x81, byte(len(msg))}, msg...)
	}
	return msg
}

// parseSNMPDesc 从响应里尽量抠出第一个 OCTET STRING（sysDescr）。
func parseSNMPDesc(b []byte) string {
	for i := 0; i+1 < len(b); i++ {
		if b[i] == 0x04 { // OCTET STRING
			n := int(b[i+1])
			if n > 0 && n < 200 && i+2+n <= len(b) {
				s := strings.TrimSpace(string(b[i+2 : i+2+n]))
				if s != "" && isPrintable(s) {
					if len(s) > 120 {
						s = s[:120]
					}
					return s
				}
			}
		}
	}
	return ""
}

func isPrintable(s string) bool {
	for _, r := range s {
		if r < 0x20 && r != '\n' && r != '\t' {
			return false
		}
	}
	return true
}

// api：对指标地址做一次 GET，带可选 Bearer Token，2xx/3xx 视为可用。
func testAPIMonitor(ctx context.Context, w http.ResponseWriter, cfg map[string]any) {
	u := cfgStr(cfg, "url", "endpoint")
	if u == "" {
		fail(w, http.StatusBadRequest, "请填写指标 API 地址")
		return
	}
	if _, err := url.ParseRequestURI(u); err != nil {
		fail(w, http.StatusBadRequest, "地址格式不正确: "+err.Error())
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		fail(w, http.StatusBadRequest, "构造请求失败: "+err.Error())
		return
	}
	if tok := cfgStr(cfg, "token"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := &http.Client{Timeout: 7 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "请求指标接口失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode >= 400 {
		fail(w, http.StatusBadGateway, fmt.Sprintf("指标接口返回 %s：%s", resp.Status, strings.TrimSpace(string(body))))
		return
	}
	ok(w, map[string]any{
		"ok": true, "status": resp.StatusCode,
		"detail": fmt.Sprintf("HTTP %d · 返回 %d 字节", resp.StatusCode, len(body)),
		"sample": strings.TrimSpace(string(body)),
	})
}

// handleAssetMonitorSave 只更新资产的监控字段，不触碰台账其他信息，
// 让弹窗里每个监控方式都能「测试后立即保存」而不必回填整张表单。
func (s *Server) handleAssetMonitorSave(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Enabled bool   `json:"monitor_enabled"`
		Mode    string `json:"monitor_mode"`
		Config  string `json:"monitor_config"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	it, err := s.Store.UpdateAssetMonitor(r.Context(), id, in.Enabled, monitorMode(in.Mode), strings.TrimSpace(in.Config))
	if err != nil {
		fail(w, http.StatusBadRequest, "保存监控配置失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "asset.monitor.save", clientIP(r),
		map[string]interface{}{"id": id, "mode": in.Mode, "enabled": in.Enabled})
	ok(w, it)
}
