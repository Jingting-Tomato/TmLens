package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// Notifier 把告警推送到 Webhook，兼容企业微信 / 钉钉 / 飞书 / 通用 JSON。
type Notifier struct {
	URL    string
	Client *http.Client
}

type Message struct {
	Title    string
	Severity string
	Host     string
	Content  string
	URL      string // 平台内告警链接
	Source   string // 触发来源：event | alert，给模板 {source} 用
	// Level 是 0-7 的事件/告警级别（Event-Level / Alert-level），-1 表示用 severity 文本。
	Level int
}

func New(url string) *Notifier {
	return &Notifier{URL: url, Client: &http.Client{Timeout: 8 * time.Second}}
}

func (n *Notifier) Send(m Message) error {
	if n == nil || strings.TrimSpace(n.URL) == "" {
		return nil
	}
	text := fmt.Sprintf("[TmLens][%s] %s\n主机: %s\n%s", strings.ToUpper(m.Severity), m.Title, m.Host, m.Content)
	if m.URL != "" {
		text += "\n详情: " + m.URL
	}

	var body interface{}
	switch {
	case strings.Contains(n.URL, "qyapi.weixin.qq.com"):
		body = map[string]interface{}{"msgtype": "text", "text": map[string]string{"content": text}}
	case strings.Contains(n.URL, "oapi.dingtalk.com"):
		body = map[string]interface{}{"msgtype": "text", "text": map[string]string{"content": text}}
	case strings.Contains(n.URL, "open.feishu.cn"), strings.Contains(n.URL, "open.larksuite.com"):
		body = map[string]interface{}{"msg_type": "text", "content": map[string]string{"text": text}}
	default:
		body = map[string]interface{}{
			"source": "TmLens", "severity": m.Severity, "title": m.Title,
			"host": m.Host, "content": m.Content, "url": m.URL,
			"ts": time.Now().Format(time.RFC3339),
		}
	}
	b, _ := json.Marshal(body)
	resp, err := n.Client.Post(n.URL, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		log.Printf("[notify] webhook 返回 %d", resp.StatusCode)
		return fmt.Errorf("webhook 状态码 %d", resp.StatusCode)
	}
	return nil
}
