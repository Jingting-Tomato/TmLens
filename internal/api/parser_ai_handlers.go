package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// 解析规则 AI 生成：给一段原始 syslog/日志，产出可直接填入编辑表单的
// 正则 + 事件/分类/等级 + 字段说明。
//
// 两条路：
//  1. 配了 LLM（系统管理里填 endpoint/key/model）→ 走 OpenAI 兼容 chat/completions，
//     让它按标准 JSON 输出；这是「一键生成」的主要路径。
//  2. 没配 LLM → 本地启发式：识别 RFC3164/5424 时间戳、主机名、程序名[PID]、
//     IP/用户/端口等常见 token，拼出带命名捕获组的正则。离线也能用，
//     生成结果同样能在试跑里确认后再保存。

type aiRuleResult struct {
	Pattern  string            `json:"pattern"`
	Event    string            `json:"event,omitempty"`
	Category string            `json:"category,omitempty"`
	Severity string            `json:"severity,omitempty"`
	Risk     int               `json:"risk"`
	Tags     []string          `json:"tags,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
	TimeFormat string            `json:"time_format,omitempty"`
	Explain    string            `json:"explain,omitempty"`
	Source     string            `json:"source"` // llm | local
}

func (s *Server) handleParserAIGenerate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		Message string `json:"message"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Message) == "" {
		fail(w, http.StatusBadRequest, "请提供要识别的原始日志")
		return
	}
	line := strings.TrimSpace(in.Message)

	endpoint, _ := s.Store.GetSetting(r.Context(), "llm_endpoint")
	key, _ := s.Store.GetSetting(r.Context(), "llm_key")
	model, _ := s.Store.GetSetting(r.Context(), "llm_model")
	ep := settingString(endpoint)
	k := settingString(key)
	mdl := settingString(model)

	var res *aiRuleResult
	if ep != "" && k != "" {
		var err error
		res, err = aiGenerateLLM(r.Context(), ep, k, mdl, line)
		if err != nil {
			// LLM 失败不阻断：降级到本地启发式，并在结果里说明。
			local := aiGenerateLocal(line)
			local.Explain = "AI 接口调用失败（" + err.Error() + "），已用本地规则生成；可试跑确认后保存。" + local.Explain
			res = local
		}
	} else {
		res = aiGenerateLocal(line)
		res.Explain = "未配置 AI 接口，已用本地规则从日志结构推导。可在「系统管理 → LLM 配置」填入 OpenAI 兼容接口后获得更准的字段识别。" + res.Explain
	}
	ok(w, res)
}

func settingString(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var v struct {
		V interface{} `json:"v"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	s, _ := v.V.(string)
	return strings.TrimSpace(s)
}

// ---------- LLM 路径 ----------

const aiPrompt = `你是日志解析专家。把下面这条原始 syslog/日志转换成一条解析规则。
要求：
1. pattern 是 Go 正则（RE2），用命名捕获组 (?P<字段名>...) 提取关键字段；字段名用英文小写和下划线，如 src_ip、user、pid、action、status。
2. 正则要能匹配这一整行；转义好特殊字符。
3. event 用点分的事件名（如 ssh.login_failed、service.started），category（日志类型）取 security(安全日志)/system(系统日志)/metric(性能监控)/app(应用日志)/database(数据库日志)/network(网络设备日志)/audit(审计日志) 之一，按日志来源选最贴切的。
4. risk 是 0-7 的业务等级：0流水 1调试 2审计 3异常 4低危 5中危 6高危 7灾难；判断不准给 2。
5. tags 从 audit（需留痕）和 security（安全关注）里选，可多选，可为空。
6. fields 说明每个捕获组的中文含义；time_format 给出时间字段的输出样式，取 RFC3339、2006-01-02 15:04:05 或空串。
只输出 JSON，不要多余文字，格式：
{"pattern":"...","event":"...","category":"...","severity":"info","risk":2,"tags":[],"fields":{"user":"用户"},"time_format":""}

原始日志：
`

func aiGenerateLLM(ctx context.Context, endpoint, key, model, line string) (*aiRuleResult, error) {
	if model == "" {
		model = "gpt-4o-mini"
	}
	body := map[string]interface{}{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": "你是日志解析规则生成器，只输出 JSON。"},
			{"role": "user", "content": aiPrompt + line},
		},
		"temperature": 0.2,
	}
	buf, _ := json.Marshal(body)
	url := strings.TrimRight(endpoint, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(data[:min(len(data), 120)]))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil || len(out.Choices) == 0 {
		return nil, fmt.Errorf("返回格式无法解析")
	}
	content := strings.TrimSpace(out.Choices[0].Message.Content)
	// 去掉可能的 ```json 代码围栏
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)
	var res aiRuleResult
	if err := json.Unmarshal([]byte(content), &res); err != nil {
		return nil, fmt.Errorf("AI 输出的不是合法 JSON: %v", err)
	}
	if res.Pattern == "" {
		return nil, fmt.Errorf("AI 没有给出正则")
	}
	if _, err := regexp.Compile(res.Pattern); err != nil {
		return nil, fmt.Errorf("AI 给出的正则无法编译: %v", err)
	}
	if res.Category == "" {
		res.Category = "app"
	}
	if res.Risk < 0 || res.Risk > 7 {
		res.Risk = 2
	}
	res.Source = "llm"
	return &res, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------- 本地启发式路径 ----------



func aiGenerateLocal(line string) *aiRuleResult {
	res := &aiRuleResult{Source: "local", Fields: map[string]string{}, Risk: 2, Category: "app", Severity: "info"}

	// 用 token 扫描：把时间 / IP / 端口 / 用户名 / key=value / 引号串逐个抽成命名组，
	// 其余原文转义成字面量。这样正则只认这一类日志，同时给出结构化字段。
	pattern, fields, timeFmt := aiGenerateTokens(line)
	res.Pattern = pattern
	res.Fields = fields
	res.TimeFormat = timeFmt

	// 事件/分类/等级按关键词推断；推断不出来就留空，不硬猜。
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "failed password") || strings.Contains(lower, "authentication failure") || strings.Contains(lower, "invalid user"):
		res.Event, res.Category, res.Risk = "ssh.login_failed", "security", 4
		res.Tags = []string{"security"}
	case strings.Contains(lower, "accepted password") || strings.Contains(lower, "session opened"):
		res.Event, res.Category, res.Risk = "ssh.login_success", "security", 2
		res.Tags = []string{"audit", "security"}
	case strings.Contains(lower, "sudo:") || strings.Contains(lower, "sudo "):
		res.Event, res.Category, res.Risk = "sudo.command", "security", 2
		res.Tags = []string{"audit"}
	case strings.Contains(lower, "denied") || strings.Contains(lower, "blocked") || strings.Contains(lower, "attack"):
		res.Category, res.Risk = "security", 5
		res.Tags = []string{"security"}
	case strings.Contains(lower, "error") || strings.Contains(lower, "failed"):
		res.Category, res.Risk = "system", 3
	}
	// 推断不出事件就留空，让用户在表单里自己填，不再用 app 名联想一个 custom.xxx。
	res.Event = strings.TrimSpace(res.Event)
	return res
}
