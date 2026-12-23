package notify

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 四类常见外送渠道 + 通用 Webhook。配置来自 notify_channels.config。
// 这里只负责「把一条消息送出去」，挑哪些消息送由 notify_policies 决定。

type Channel struct {
	Type   string
	Config map[string]interface{}
	Client *http.Client
}

func NewChannel(typ string, cfg map[string]interface{}) *Channel {
	return &Channel{Type: typ, Config: cfg, Client: &http.Client{Timeout: 10 * time.Second}}
}

func cfgStr(cfg map[string]interface{}, key string) string {
	v, _ := cfg[key].(string)
	return strings.TrimSpace(v)
}

func cfgList(cfg map[string]interface{}, key string) []string {
	raw, ok := cfg[key]
	if !ok {
		return nil
	}
	switch x := raw.(type) {
	case []string:
		return x
	case []interface{}:
		out := []string{}
		for _, i := range x {
			if s, ok := i.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		parts := strings.Split(x, ",;")
		out := []string{}
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// Render 用模板把消息渲染成正文。
// 占位符：{title} {level} {severity} {host} {content} {source} {time} {url}。
// level 用 0-7 级别文本（L0…L7），没有级别时退回 severity 文本，避免所有消息都显示成 L0。
func Render(tpl string, m Message) string {
	if strings.TrimSpace(tpl) == "" {
		tpl, _ = DefaultTemplate("webhook")
	}
	level := strings.ToUpper(m.Severity)
	if m.Level >= 0 && m.Level <= 7 {
		level = fmt.Sprintf("L%d", m.Level)
	}
	repl := strings.NewReplacer(
		"{title}", m.Title, "{level}", level, "{severity}", strings.ToUpper(m.Severity),
		"{host}", m.Host, "{content}", m.Content, "{source}", m.Source,
		"{url}", m.URL,
		"{time}", time.Now().Format("2006-01-02 15:04:05"),
	)
	return repl.Replace(tpl)
}

// Send 按渠道协议发送；subject 只用于邮件主题，同样走 Render。
func (c *Channel) Send(m Message, tpl, subject string) error {
	text := Render(tpl, m)
	switch c.Type {
	case "email":
		return c.sendEmail(text, Render(subject, m))
	case "sms":
		return c.sendSMS(text)
	case "wecom":
		return c.sendRobot(text, "wecom")
	case "dingtalk":
		return c.sendRobot(text, "dingtalk")
	case "webhook", "":
		return c.sendWebhook(m, text)
	default:
		return fmt.Errorf("未知通知渠道类型 %s", c.Type)
	}
}

func (c *Channel) postJSON(target string, body interface{}) error {
	b, _ := json.Marshal(body)
	resp, err := c.Client.Post(target, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	// 企微/钉钉把错误放在 200 的 JSON body 里，不检查会「发送成功」假象。
	var ack struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &ack) == nil && ack.ErrCode != 0 {
		return fmt.Errorf("errcode=%d %s", ack.ErrCode, ack.ErrMsg)
	}
	return nil
}

func (c *Channel) sendRobot(text, kind string) error {
	target := cfgStr(c.Config, "webhook_url")
	if target == "" {
		return fmt.Errorf("未配置机器人 Webhook 地址")
	}
	if secret := cfgStr(c.Config, "secret"); secret != "" {
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		sign := ""
		if kind == "dingtalk" {
			// 钉钉：HMAC-SHA256(secret, timestamp+newline+secret)，base64 后 URL 编码
			h := hmac.New(sha256.New, []byte(secret))
			_, _ = h.Write([]byte(ts + "\n" + secret))
			sign = url.QueryEscape(base64.StdEncoding.EncodeToString(h.Sum(nil)))
			target += "&timestamp=" + ts + "&sign=" + sign
		} else {
			// 企业微信：HMAC-SHA256(key=timestamp+secret, timestamp+newline+secret)
			h := hmac.New(sha256.New, []byte(ts+"+"+secret))
			_, _ = h.Write([]byte(ts + "\n" + secret))
			sign = base64.StdEncoding.EncodeToString(h.Sum(nil))
			target += "&timestamp=" + ts + "&sign=" + url.QueryEscape(sign)
		}
	}
	return c.postJSON(target, map[string]interface{}{
		"msgtype": "text", "text": map[string]string{"content": text},
	})
}

func (c *Channel) sendWebhook(m Message, text string) error {
	target := cfgStr(c.Config, "webhook_url")
	if target == "" {
		return fmt.Errorf("未配置 Webhook 地址")
	}
	return c.postJSON(target, map[string]interface{}{
		"source": "TmLens", "severity": m.Severity, "title": m.Title,
		"host": m.Host, "content": text, "url": m.URL,
		"ts": time.Now().Format(time.RFC3339),
	})
}

func (c *Channel) sendEmail(text, subject string) error {
	host := cfgStr(c.Config, "smtp_host")
	port := cfgStr(c.Config, "smtp_port")
	if port == "" {
		port = "25"
	}
	user := cfgStr(c.Config, "smtp_user")
	pass := cfgStr(c.Config, "smtp_pass")
	from := cfgStr(c.Config, "from")
	if from == "" {
		from = user
	}
	to := cfgList(c.Config, "to")
	if host == "" || from == "" || len(to) == 0 {
		return fmt.Errorf("邮件渠道缺少 smtp_host / from / to")
	}
	if strings.TrimSpace(subject) == "" {
		subject = cfgStr(c.Config, "subject")
	}
	if subject == "" {
		subject = "TmLens 告警通知"
	}
	msg := "From: " + from + "\r\nTo: " + strings.Join(to, ",") + "\r\n" +
		"Subject: =?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?=\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n\r\n" + text
	var auth smtp.Auth
	if user != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}
	return smtp.SendMail(host+":"+port, auth, from, to, []byte(msg))
}

func (c *Channel) sendSMS(text string) error {
	target := cfgStr(c.Config, "endpoint")
	if target == "" {
		return fmt.Errorf("短信渠道缺少网关地址 endpoint")
	}
	phones := cfgList(c.Config, "phones")
	if len(phones) == 0 {
		return fmt.Errorf("短信渠道缺少接收号码 phones")
	}
	// 通用短信网关：POST JSON {phones, content, sign, template_code, ...}。
	// 阿里云/腾讯云的 SDK 签名各自不同，这里留可扩展的 access_key/secret 字段，
	// 由网关侧（或后续适配器）完成签名，平台不内置任何厂商密钥。
	body := map[string]interface{}{
		"phones": phones, "content": text,
		"sign": cfgStr(c.Config, "sign"), "template_code": cfgStr(c.Config, "template_code"),
		"access_key": cfgStr(c.Config, "access_key"), "secret": cfgStr(c.Config, "secret"),
	}
	return c.postJSON(target, body)
}
