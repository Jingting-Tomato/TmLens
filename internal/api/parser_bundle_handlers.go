package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// 解析规则包（parse rule bundle）——给 AI 生成、给人审阅、给平台直接导入的标准格式。
//
// 设计目标：把一份厂商 syslog 文档丢给 AI，AI 产出一份 JSON 文件，点「导入」就能生效。
// 所以格式只保留「一条规则真正需要说清楚的东西」：它叫什么（厂商/系统/组件）、
// 用什么正则认、抓成哪些字段、认出来是什么事件/等级、摘要怎么写、拿什么原文验证。
// 数据库 id / 命中数 / 创建时间这些运行态字段一律不进包——换台机器导入不该带上别人的统计。
//
// 导入语义是按 key upsert：
//   - key 已存在且是自定义规则：整条更新（正则、字段映射、归类都能改）；
//   - key 已存在且随程序发布：只改可改写的字段，正则进 pattern_override，默认口径不动；
//   - key 不存在：新建，key 由包里指定（不要自动生成——AI 生成的 key 是有意义的身份证）。
//
// dry_run=true 时只校验和报告，不写库，方便 AI 生成完先自查。

const ruleBundleFormat = "tmllens-parse-rules"
const ruleBundleVersion = 1

type ruleBundleItem struct {
	Key             string            `json:"key"`
	Name            string            `json:"name"`
	Vendor          string            `json:"vendor,omitempty"`
	Device          string            `json:"device,omitempty"`
	OSName          string            `json:"os_name,omitempty"`
	OSVersion       string            `json:"os_version,omitempty"`
	Model           string            `json:"model,omitempty"`
	Tags            []string          `json:"tags,omitempty"`
	Category        string            `json:"category"`
	Event           string            `json:"event,omitempty"`
	LogLevel        int               `json:"log_level"`
	Risk            int               `json:"risk"`
	SecEnabled      bool              `json:"sec_enabled"`
	Pattern         string            `json:"pattern"`
	SummaryTemplate string            `json:"summary_template,omitempty"`
	FieldMap        map[string]string `json:"field_map,omitempty"`
	FieldLabels     map[string]string `json:"field_labels,omitempty"`
	Sample          string            `json:"sample,omitempty"`
	Note            string            `json:"note,omitempty"`
	Priority        int               `json:"priority,omitempty"`
	Enabled         bool              `json:"enabled"`
}

type ruleBundle struct {
	Format    string           `json:"format"`
	Version   int              `json:"version"`
	Generated string           `json:"generated_at,omitempty"`
	Help      string           `json:"_help,omitempty"`
	Rules     []ruleBundleItem `json:"rules"`
}

func bundleHelp() string {
	return "TmLens 解析规则包。字段口径：" +
		"key=规则唯一标识（建议 厂商.系统.事件，如 h3c.comware.session_start）；" +
		"name=「厂商 系统/平台 · 组件/型号 · 事件（原文关键字）」；" +
		"vendor/device/model=厂商 / 系统平台 / 组件型号；" +
		"category=security|system|audit|app|network|database|metric；" +
		"log_level=0-7（-1 自动）；risk=-1..7；sec_enabled=是否展示安全等级；" +
		"pattern=单行 Go 正则，命名捕获组 (?P<字段>...) 写入 fields；" +
		"field_map=捕获组名→标准字段名；field_labels=捕获组名→中文含义（工作台前置标签用）；" +
		"summary_template={字段} 占位，缺值整段丢弃；" +
		"sample=厂商原文样例（用来验证正则）；priority 越小越先匹配。"
}

// handleParseRuleBundleExport 导出全量规则为标准包。code_driven 条目导出的是「生效口径」
// （用户改写过的正则优先），这样导出的包在另一套系统上导入后表现一致。
func (s *Server) handleParseRuleBundleExport(w http.ResponseWriter, r *http.Request) {
	rules, err := s.Store.ListParseRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Priority != rules[j].Priority {
			return rules[i].Priority < rules[j].Priority
		}
		return rules[i].Key < rules[j].Key
	})
	b := ruleBundle{
		Format: ruleBundleFormat, Version: ruleBundleVersion,
		Generated: time.Now().Format(time.RFC3339), Help: bundleHelp(),
		Rules: make([]ruleBundleItem, 0, len(rules)),
	}
	for _, r := range rules {
		b.Rules = append(b.Rules, ruleFromStore(r))
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=tmllens-rules-%s.json", time.Now().Format("20060102")))
	_, _ = w.Write(raw)
}

// handleParseRuleBundleTemplate 下载一份「标准格式 + 一条示范规则」。
// 给用户拿去喂 AI：把厂商 syslog 文档和这份模板一起丢给模型，让它照着 rules[0] 的字段
// 生成多条规则，产出的 JSON 可以原样导入。
func (s *Server) handleParseRuleBundleTemplate(w http.ResponseWriter, r *http.Request) {
	b := ruleBundle{
		Format: ruleBundleFormat, Version: ruleBundleVersion,
		Help: bundleHelp() + " 把厂商 syslog 文档和这份模板一起交给 AI，让它按 rules[0] 的字段结构生成多条规则；产出的 JSON 可直接导入。",
		Rules: []ruleBundleItem{{
			Key: "example.vendor.module.event",
			Name: "示例厂商 示例系统 · 组件/型号 · 事件（原文关键字）",
			Vendor: "示例厂商", Device: "示例系统 V1", Model: "组件/型号",
			Tags: []string{"audit"}, Category: "network", Event: "example.event",
			LogLevel: 1, Risk: -1, SecEnabled: false,
			Pattern: `session (?P<action>opened|closed) for user (?P<user>\S+)`,
			FieldMap: map[string]string{"user": "user"},
			FieldLabels: map[string]string{"action": "动作", "user": "用户"},
			SummaryTemplate: "会话 {action}，用户 {user}",
			Sample: "示例原文：session opened for user alice",
			Note: "照着这条写：pattern 用 (?P<字段>...) 抓变量部分，sample 必须是厂商文档里的真实原文",
			Priority: 200, Enabled: true,
		}},
	}
	raw, _ := json.MarshalIndent(b, "", "  ")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=tmllens-rule-template.json")
	_, _ = w.Write(raw)
}

func ruleFromStore(r *store.ParseRule) ruleBundleItem {
	pat := r.EffectivePattern()
	summary := r.SummaryOverride
	return ruleBundleItem{
		Key: r.Key, Name: r.Name, Vendor: r.Vendor, Device: r.Device, Model: r.Model,
		OSName: r.OSName, OSVersion: r.OSVersion,
		Tags: append([]string{}, r.Tags...), Category: r.Category, Event: r.Event,
		LogLevel: r.LogLevel, Risk: r.Risk, SecEnabled: r.SecEnabled,
		Pattern: pat, SummaryTemplate: summary, FieldMap: r.FieldMap, FieldLabels: r.FieldLabels,
		Sample: r.Sample, Note: r.Note, Priority: r.Priority, Enabled: r.Enabled,
	}
}

type bundleImportReport struct {
	Total    int                      `json:"total"`
	Created  int                      `json:"created"`
	Updated  int                      `json:"updated"`
	Skipped  int                      `json:"skipped"`
	Errors   []string                 `json:"errors"`
	Items    []bundleImportItemResult `json:"items"`
	DryRun   bool                     `json:"dry_run"`
	Loaded   int                      `json:"loaded,omitempty"`
	Message  string                   `json:"message"`
}

type bundleImportItemResult struct {
	Key    string `json:"key"`
	Action string `json:"action"` // created / updated / skipped / error
	Detail string `json:"detail,omitempty"`
}

var bundleCategoryOK = map[string]bool{
	"security": true, "system": true, "audit": true, "app": true,
	"network": true, "database": true, "metric": true,
}

// handleParseRuleBundleImport 导入规则包。格式不认识、版本不对、正则编译不过的条目
// 逐条报错而不是整包失败——AI 生成的包里有一条写错，不该让它拖累另外 99 条。
func (s *Server) handleParseRuleBundleImport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var raw json.RawMessage
	if err := readJSON(r, &raw); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	// 兼容两种载荷：直接贴包体，或 {bundle: {...}, dry_run: bool}
	var env struct {
		Bundle json.RawMessage `json:"bundle"`
		DryRun bool            `json:"dry_run"`
	}
	if json.Unmarshal(raw, &env) == nil && len(env.Bundle) > 0 {
		raw = env.Bundle
	}
	var b ruleBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		fail(w, http.StatusBadRequest, "规则包不是合法 JSON："+err.Error())
		return
	}
	if b.Format != "" && b.Format != ruleBundleFormat {
		fail(w, http.StatusBadRequest, "不是 TmLens 规则包（format="+b.Format+"）")
		return
	}
	if b.Version > ruleBundleVersion {
		fail(w, http.StatusBadRequest, "规则包版本 "+strconv.Itoa(b.Version)+" 高于当前支持的 "+strconv.Itoa(ruleBundleVersion))
		return
	}
	if len(b.Rules) == 0 {
		fail(w, http.StatusBadRequest, "规则包里没有 rules")
		return
	}

	all, err := s.Store.ListParseRules(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	byKey := map[string]*store.ParseRule{}
	for _, x := range all {
		byKey[x.Key] = x
	}

	rep := bundleImportReport{Total: len(b.Rules), DryRun: env.DryRun, Errors: []string{}, Items: []bundleImportItemResult{}}
	for _, in := range b.Rules {
		key := strings.TrimSpace(in.Key)
		one := bundleImportItemResult{Key: key}
		if key == "" {
			one.Action, one.Detail = "error", "key 不能为空"
			rep.Errors = append(rep.Errors, one.Detail)
			rep.Items = append(rep.Items, one)
			continue
		}
		if !fieldKeyRE.MatchString(key) {
			one.Action, one.Detail = "error", "key 含非法字符（只允许字母数字 . _ -）"
			rep.Errors = append(rep.Errors, key+": "+one.Detail)
			rep.Items = append(rep.Items, one)
			continue
		}
		pat := strings.TrimSpace(in.Pattern)
		if pat == "" {
			one.Action, one.Detail = "error", "pattern 不能为空"
			rep.Errors = append(rep.Errors, key+": "+one.Detail)
			rep.Items = append(rep.Items, one)
			continue
		}
		if _, err := regexp.Compile(pat); err != nil {
			one.Action, one.Detail = "error", "正则无法编译："+err.Error()
			rep.Errors = append(rep.Errors, key+": "+one.Detail)
			rep.Items = append(rep.Items, one)
			continue
		}
		if in.Category != "" && !bundleCategoryOK[in.Category] {
			one.Action, one.Detail = "error", "category 非法："+in.Category
			rep.Errors = append(rep.Errors, key+": "+one.Detail)
			rep.Items = append(rep.Items, one)
			continue
		}
		if err := validateFieldMap(in.FieldMap); err != nil {
			one.Action, one.Detail = "error", err.Error()
			rep.Errors = append(rep.Errors, key+": "+err.Error())
			rep.Items = append(rep.Items, one)
			continue
		}

		cur := byKey[key]
		in.LogLevel, in.Risk = clampBundleLevel(in.LogLevel), clampBundleLevel(in.Risk)
		if in.Category == "" {
			in.Category = "app"
		}
		if in.Name == "" {
			in.Name = key
		}
		if in.Priority == 0 {
			in.Priority = 200
		}
		// Enabled 缺省要么真要么假，JSON 里没写就按 true——AI 生成的包是想让它生效的。
		// 用指针区分「没写」和「显式 false」。
		if !bundleBoolProvided(raw, key) {
			in.Enabled = true
		}

		if env.DryRun {
			if cur == nil {
				one.Action, rep.Created = "created", rep.Created+1
			} else {
				one.Action, rep.Updated = "updated", rep.Updated+1
			}
			rep.Items = append(rep.Items, one)
			continue
		}

		if cur == nil {
			created, err := s.Store.CreateParseRule(r.Context(), &store.ParseRule{
				Key: key, Name: in.Name, Vendor: in.Vendor, Device: in.Device, Model: in.Model,
				OSName: in.OSName, OSVersion: in.OSVersion,
				Tags: in.Tags, Category: in.Category, Event: in.Event, LogLevel: in.LogLevel,
				Risk: in.Risk, SecEnabled: in.SecEnabled, Pattern: pat,
				SummaryOverride: in.SummaryTemplate, FieldMap: in.FieldMap, FieldLabels: in.FieldLabels, Sample: in.Sample,
				Note: in.Note, Priority: in.Priority, Enabled: in.Enabled,
			})
			if err != nil {
				one.Action, one.Detail = "error", err.Error()
				rep.Errors = append(rep.Errors, key+": "+err.Error())
			} else {
				one.Action, rep.Created = "created", rep.Created+1
				byKey[key] = created
			}
		} else {
			// 随程序发布的条目：pattern 列是随版本刷新的默认口径，导入的正则作为改写。
			if cur.CodeDriven {
				cur.PatternOverride = pat
			} else {
				cur.Pattern = pat
				cur.PatternOverride = ""
			}
			cur.Name, cur.Vendor, cur.Device, cur.Model = in.Name, in.Vendor, in.Device, in.Model
			cur.OSName, cur.OSVersion = in.OSName, in.OSVersion
			cur.Tags, cur.Category, cur.Event = in.Tags, in.Category, in.Event
			cur.LogLevel, cur.Risk, cur.SecEnabled = in.LogLevel, in.Risk, in.SecEnabled
			cur.SummaryOverride, cur.FieldMap = in.SummaryTemplate, in.FieldMap
			if len(in.FieldLabels) > 0 {
				cur.FieldLabels = in.FieldLabels
			}
			if in.Sample != "" {
				cur.Sample = in.Sample
			}
			cur.Note, cur.Priority, cur.Enabled = in.Note, in.Priority, in.Enabled
			if err := s.Store.UpdateParseRule(r.Context(), cur); err != nil {
				one.Action, one.Detail = "error", err.Error()
				rep.Errors = append(rep.Errors, key+": "+err.Error())
			} else {
				one.Action, rep.Updated = "updated", rep.Updated+1
			}
		}
		rep.Items = append(rep.Items, one)
	}

	if !env.DryRun {
		rep.Loaded = s.ReloadParsers(r.Context())
		s.Store.Audit(r.Context(), currentUser(r).Username, "parser.import", clientIP(r),
			map[string]interface{}{"total": rep.Total, "created": rep.Created, "updated": rep.Updated, "errors": len(rep.Errors)})
	}
	rep.Message = fmt.Sprintf("共 %d 条：新建 %d，更新 %d，失败 %d", rep.Total, rep.Created, rep.Updated, len(rep.Errors))
	if env.DryRun {
		rep.Message = "试运行（未写库）：" + rep.Message
	}
	ok(w, rep)
}

// bundleBoolProvided 判断某个 key 在 JSON 里是否显式写了 enabled。
// 只看这一条规则对应的原始片段，避免把别的条目的 enabled 认到它头上。
func bundleBoolProvided(raw json.RawMessage, key string) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return false
	}
	listRaw, ok := obj["rules"]
	if !ok {
		return false
	}
	var list []map[string]json.RawMessage
	if json.Unmarshal(listRaw, &list) != nil {
		return false
	}
	for _, item := range list {
		var k string
		if json.Unmarshal(item["key"], &k) != nil || k != key {
			continue
		}
		_, has := item["enabled"]
		return has
	}
	return false
}

func clampBundleLevel(v int) int {
	if v < -1 {
		return -1
	}
	if v > 7 {
		return 7
	}
	return v
}
