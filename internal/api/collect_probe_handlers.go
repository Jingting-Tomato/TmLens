package api

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/loglens/loglens/internal/backup"
)

// 采集项连通性探测：不落盘、不改变采集配置，只验证「这条采集配得对不对、能不能取到日志」。
// 资产弹窗里填完 API / Kafka / 远程文件参数后点「测试」，走的就是这里。

type collectProbeIn struct {
	Mode   string                 `json:"mode"`
	Config map[string]interface{} `json:"config"`
}

func probeStr(c map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v, ok := c[k]; ok && v != nil {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				return s
			}
		}
	}
	return ""
}

func probeInt(c map[string]interface{}, keys ...string) int {
	for _, k := range keys {
		if v, ok := c[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case string:
				if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
					return i
				}
			}
		}
	}
	return 0
}

func probeHeaders(raw string) map[string]string {
	out := map[string]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	for _, line := range strings.Split(raw, "\n") {
		if i := strings.Index(line, ":"); i > 0 {
			out[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
		}
	}
	return out
}

func (s *Server) handleCollectProbe(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in collectProbeIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()

	switch in.Mode {
	case "api":
		s.probeAPI(ctx, w, r, in.Config)
	case "kafka":
		s.probeKafka(ctx, w, in.Config)
	case "remotefile":
		s.probeRemoteFile(ctx, w, in.Config)
	default:
		fail(w, http.StatusBadRequest, "syslog / Agent 采集无需主动探测；请保存后查看接收统计")
	}
}

// probeAPI：拉取模式真实 GET 一次目标地址；推送模式校验地址格式并给出用法。
func (s *Server) probeAPI(ctx context.Context, w http.ResponseWriter, r *http.Request, c map[string]interface{}) {
	mode := probeStr(c, "api_mode")
	if mode == "" {
		mode = "push"
	}
	if mode == "push" {
		ep := probeStr(c, "endpoint")
		if ep == "" {
			ok(w, map[string]interface{}{
				"ok": true,
				"detail": "推送模式无需探测远端。点「创建采集接口」后系统会生成专属推送地址，\n" +
					"外部系统向该地址 POST 日志即可入库。",
			})
			return
		}
		// 给了完整地址就真实 POST 一条测试报文到本平台入口。
		token := ep
		if i := strings.LastIndex(token, "/"); i >= 0 {
			token = token[i+1:]
		}
		client := &http.Client{Timeout: 15 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			requestOrigin(r)+"/api/collect/ingest/"+token,
			strings.NewReader(`{"message":"TmLens 采集接口连通性测试","test":true}`))
		if err != nil {
			fail(w, http.StatusBadGateway, "构造测试请求失败："+err.Error())
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			fail(w, http.StatusBadGateway, "推送失败："+err.Error())
			return
		}
		defer resp.Body.Close()
		buf := make([]byte, 200)
		n, _ := resp.Body.Read(buf)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			fail(w, http.StatusBadGateway, fmt.Sprintf("推送返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(buf[:n]))))
			return
		}
		ok(w, map[string]interface{}{"ok": true, "detail": fmt.Sprintf("推送成功 · HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(buf[:n])))})
		return
	}

	target := probeStr(c, "url")
	if target == "" {
		fail(w, http.StatusBadRequest, "请填写拉取地址")
		return
	}
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		fail(w, http.StatusBadRequest, "拉取地址无效："+err.Error())
		return
	}
	for k, v := range probeHeaders(probeStr(c, "headers")) {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "拉取失败："+err.Error())
		return
	}
	defer resp.Body.Close()
	buf := make([]byte, 300)
	n, _ := resp.Body.Read(buf)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(w, http.StatusBadGateway, fmt.Sprintf("HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(buf[:n]))))
		return
	}
	ok(w, map[string]interface{}{
		"ok": true,
		"detail": fmt.Sprintf("拉取成功 · HTTP %d · 响应样例：\n%s", resp.StatusCode, strings.TrimSpace(string(buf[:n]))),
	})
}

// probeKafka：连 brokers 并读 topic 分区元数据，确认 topic 存在且有数据通道。
func (s *Server) probeKafka(ctx context.Context, w http.ResponseWriter, c map[string]interface{}) {
	raw := probeStr(c, "brokers")
	if raw == "" {
		fail(w, http.StatusBadRequest, "请填写 Kafka 地址（brokers）")
		return
	}
	brokers := []string{}
	for _, b := range strings.Split(raw, ",") {
		if b = strings.TrimSpace(b); b != "" {
			brokers = append(brokers, b)
		}
	}
	if len(brokers) == 0 {
		fail(w, http.StatusBadRequest, "请填写 Kafka 地址（brokers）")
		return
	}
	dialer := &kafka.Dialer{Timeout: 10 * time.Second}
	// DialContext 只接单个地址；连上任一 broker 后客户端会自动发现其余节点。
	conn, err := dialer.DialContext(ctx, "tcp", brokers[0])
	if err != nil {
		fail(w, http.StatusBadGateway, "连接 Kafka 失败："+err.Error())
		return
	}
	defer conn.Close()
	topic := probeStr(c, "topic")
	if topic != "" {
		parts, err := conn.ReadPartitions(topic)
		if err != nil {
			fail(w, http.StatusBadGateway, "读取 topic「"+topic+"」失败："+err.Error())
			return
		}
		ok(w, map[string]interface{}{
			"ok": true,
			"detail": fmt.Sprintf("连接成功 · topic「%s」共 %d 个分区 · brokers：%s", topic, len(parts), strings.Join(brokers, ", ")),
		})
		return
	}
	ok(w, map[string]interface{}{"ok": true, "detail": "连接成功 · brokers：" + strings.Join(brokers, ", ")})
}

// probeRemoteFile：按协议连上远程目录，列出匹配通配符的文件，下载第一个并读前几行做预览。
func (s *Server) probeRemoteFile(ctx context.Context, w http.ResponseWriter, c map[string]interface{}) {
	protocol := probeStr(c, "protocol", "type")
	if protocol == "" {
		protocol = backup.TypeSFTP
	}
	host := probeStr(c, "host")
	if host == "" {
		fail(w, http.StatusBadRequest, "请填写服务器地址")
		return
	}
	fp := strings.ReplaceAll(probeStr(c, "path"), "\\", "/")
	dir, base := path.Split(fp)
	cfg := backup.Config{
		Type: protocol, Host: host,
		Port: probeInt(c, "port"), User: probeStr(c, "user"),
		Password: probeStr(c, "password", "pass"),
		Path: strings.TrimRight(dir, "/"), Timeout: 15,
	}
	rm, err := backup.New(ctx, cfg)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	defer rm.Close()
	files, err := rm.List(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, "列出目录失败："+err.Error())
		return
	}
	matched := []backup.File{}
	for _, f := range files {
		if base == "" {
			matched = append(matched, f)
			continue
		}
		if hit, _ := filepath.Match(base, f.Name); hit {
			matched = append(matched, f)
		}
	}
	if len(matched) == 0 {
		ok(w, map[string]interface{}{
			"ok": true,
			"detail": fmt.Sprintf("连接成功，但目录「%s」下没有匹配「%s」的文件。\n该目录共 %d 个文件。", cfg.Path, base, len(files)),
		})
		return
	}

	tmp, err := os.CreateTemp("", "tmlens-probe-*.log")
	if err != nil {
		fail(w, http.StatusInternalServerError, "创建临时文件失败："+err.Error())
		return
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	if err := rm.Download(ctx, matched[0].Name, tmpPath); err != nil {
		fail(w, http.StatusBadGateway, "读取文件「"+matched[0].Name+"」失败："+err.Error())
		return
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	lines := []string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() && len(lines) < 5 {
		lines = append(lines, sc.Text())
	}
	preview := strings.Join(lines, "\n")
	if len(preview) > 800 {
		preview = preview[:800] + "\n…"
	}
	ok(w, map[string]interface{}{
		"ok": true,
		"detail": fmt.Sprintf("读取成功 · 匹配 %d 个文件，预览「%s」（%d 字节）：\n%s",
			len(matched), matched[0].Name, matched[0].Size, preview),
	})
}
