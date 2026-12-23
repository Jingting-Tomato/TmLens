// Package client 封装 Agent 与服务端之间的 HTTP 协议。
package client

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/agent/collector"
	"github.com/loglens/loglens/internal/agent/tailer"
)

type Client struct {
	BaseURL     string
	EnrollToken string
	AgentToken  string
	HostID      string
	http        *http.Client
}

func New(baseURL string) *Client {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasPrefix(b, "http://") && !strings.HasPrefix(b, "https://") {
		// 平台 Web 入口只提供 HTTPS，裸地址按 HTTPS 处理。
		b = "https://" + b
	}
	return &Client{
		BaseURL: b,
		http: &http.Client{
			Timeout: 30 * time.Second,
			// 不跟随重定向：POST 遇到 302 时 Go 会把方法改成 GET 再请求一次，
			// 平台若返回 SPA 页面就会拿到 200 + HTML，被误当成上报成功（解析报 invalid character '<'）。
			// 这里保留原始状态码，交给 post() 按错误处理。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			// 平台默认用自签证书（或管理员上传的内网证书），Agent 不可能预置对应 CA，
			// 因此不校验链；身份靠 enroll token / agent token 认证，不依赖 TLS 证书。
			Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		},
	}
}

type EnrollResp struct {
	HostID     string `json:"host_id"`
	Hostname   string `json:"hostname"`
	AgentToken string `json:"agent_token"`
}

func (c *Client) Enroll(hostname, osName, arch, kernel, version string) (*EnrollResp, error) {
	body := map[string]string{
		"hostname": hostname, "os": osName, "os_name": osName,
		"arch": arch, "kernel": kernel, "agent_version": version,
	}
	var out EnrollResp
	if err := c.post("/api/agent/enroll", body, false, &out, map[string]string{
		"X-Enroll-Token": c.EnrollToken,
	}); err != nil {
		return nil, err
	}
	c.HostID = out.HostID
	c.AgentToken = out.AgentToken
	return &out, nil
}

// Task 服务端下发的远程指令。
type Task struct {
	ID      int64          `json:"id"`
	Type    string         `json:"type"` // config | restart | upgrade | uninstall
	Payload map[string]any `json:"payload"`
}

// Heartbeat 上报心跳（携带熔断状态），并拉取待执行指令。
func (c *Client) Heartbeat(version string, breaker map[string]any) ([]Task, error) {
	var out struct {
		Tasks []Task `json:"tasks"`
	}
	body := map[string]any{"agent_version": version}
	if breaker != nil {
		body["breaker"] = breaker
	}
	err := c.post("/api/agent/heartbeat", body, false, &out, nil)
	if err != nil {
		return nil, err
	}
	return out.Tasks, nil
}

// AckTask 回报指令执行结果。
func (c *Client) AckTask(id int64, ok bool, result string) error {
	var out map[string]interface{}
	return c.post(fmt.Sprintf("/api/agent/tasks/%d/ack", id),
		map[string]interface{}{"ok": ok, "result": result}, false, &out, nil)
}

func (c *Client) PushMetrics(samples []*collector.Sample) error {
	var out map[string]int
	return c.post("/api/agent/metrics", map[string]interface{}{"samples": samples}, true, &out, nil)
}

func (c *Client) PushLogs(lines []tailer.Line) error {
	var out map[string]int
	return c.post("/api/agent/logs", map[string]interface{}{"lines": lines}, true, &out, nil)
}

func (c *Client) post(path string, payload interface{}, compress bool, out interface{}, headers map[string]string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	bodyBytesOut := raw
	if compress {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(raw); err != nil {
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		bodyBytesOut = buf.Bytes()
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		status, bodyBytes, err := c.send(c.BaseURL, path, bodyBytesOut, compress, headers)
		if err != nil {
			// 平台从 HTTP 换成 HTTPS 后，老配置里的 http:// 会直接连不上；
			// 同一端口换协议的情况这里自动试一次 https，通了就把地址记在内存里。
			if alt, ok := flipScheme(c.BaseURL); ok {
				if st2, b2, err2 := c.send(alt, path, bodyBytesOut, compress, headers); err2 == nil && st2 == http.StatusOK {
					c.BaseURL = alt
					if out != nil {
						return json.Unmarshal(b2, out)
					}
					return nil
				}
			}
			lastErr = err
			time.Sleep(time.Duration(attempt+1) * time.Second)
			continue
		}
		if status == http.StatusOK {
			if out != nil {
				return json.Unmarshal(bodyBytes, out)
			}
			return nil
		}
		// 明文 http 打到 HTTPS 端口时 nginx 会 302 到 https（平台换协议后老配置常见）。
		// 这里不跟随重定向，改成同端口的另一协议再试一次，通了就把地址记在内存里。
		if status >= 300 && status < 400 {
			if alt, ok := flipScheme(c.BaseURL); ok {
				if st2, b2, err2 := c.send(alt, path, bodyBytesOut, compress, headers); err2 == nil && st2 == http.StatusOK {
					c.BaseURL = alt
					if out != nil {
						return json.Unmarshal(b2, out)
					}
					return nil
				}
			}
		}
		msg := strings.TrimSpace(string(bodyBytes))
		if status == http.StatusUnsupportedMediaType || status >= 500 {
			lastErr = fmt.Errorf("服务端返回 %d: %s", status, msg)
			time.Sleep(time.Duration(attempt+1) * time.Second)
			continue
		}
		return fmt.Errorf("服务端拒绝（%d）: %s", status, msg)
	}
	return lastErr
}

// send 向指定基地址发一次请求，返回状态码与响应体。
func (c *Client) send(base, path string, body []byte, compress bool, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if compress {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if c.AgentToken != "" {
		req.Header.Set("X-Agent-Token", c.AgentToken)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, nil
}

// flipScheme 在 http/https 之间切换（端口不变），用于平台切换协议后的自愈。
func flipScheme(base string) (string, bool) {
	if strings.HasPrefix(base, "http://") {
		return "https://" + strings.TrimPrefix(base, "http://"), true
	}
	if strings.HasPrefix(base, "https://") {
		return "http://" + strings.TrimPrefix(base, "https://"), true
	}
	return "", false
}
