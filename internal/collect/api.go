// API 采集：外部系统把日志 POST 到平台，或平台定时去目标地址拉取。
// 两种模式共用同一套 JSON / syslog / 纯文本解析与入库链路，
// 日志的 source 记为 api/<接口名>，检索页可按「接入方式」筛出来。
package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/alert"
	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

const (
	maxAPIBody    = 8 << 20 // 单次请求上限 8MB
	maxAPIEntries = 5000    // 单次请求最多入库条数
)

// APICollector 管理 API 采集接口；只有 pull 模式需要后台任务。
type APICollector struct {
	st     *store.Store
	logs   store.LogStore // 当前生效的日志明细后端（PG / ClickHouse）
	engine *alert.Engine

	mu      sync.Mutex
	workers map[int64]context.CancelFunc
	state   map[int64]*apiState

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type apiState struct {
	mu       sync.Mutex
	received int64
	failed   int64
	err      string
	last     time.Time
}

// NewAPICollector 创建采集器并拉起所有启用的拉取接口。
func NewAPICollector(ctx context.Context, st *store.Store, logs store.LogStore, engine *alert.Engine, items []*store.CollectInterface) *APICollector {
	if logs == nil {
		logs = st
	}
	c, cancel := context.WithCancel(ctx)
	a := &APICollector{
		st: st, logs: logs, engine: engine, workers: map[int64]context.CancelFunc{},
		state: map[int64]*apiState{}, ctx: c, cancel: cancel,
	}
	a.Reload(items)
	return a
}

// Reload 按最新配置重建拉取任务。
func (a *APICollector) Reload(items []*store.CollectInterface) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	want := map[int64]*store.CollectInterface{}
	for _, it := range items {
		if it.Kind == "api" && it.APIMode == "pull" && it.Enabled && it.URL != "" {
			want[it.ID] = it
		}
	}
	for id, cancel := range a.workers {
		if _, ok := want[id]; !ok {
			cancel()
			delete(a.workers, id)
		}
	}
	for id, it := range want {
		if _, running := a.workers[id]; running {
			continue
		}
		ctx, cancel := context.WithCancel(a.ctx)
		a.workers[id] = cancel
		a.state[id] = &apiState{}
		a.wg.Add(1)
		go a.pull(ctx, it)
	}
}

// ReloadAll 从数据库重新读取 API 接口并应用；供增删改后立即生效。
func (a *APICollector) ReloadAll(ctx context.Context) {
	if a == nil {
		return
	}
	items, err := a.st.ListAPIInterfaces(ctx)
	if err != nil {
		log.Printf("[api] 读取 API 采集接口失败: %v", err)
		return
	}
	a.Reload(items)
}

// Running 返回当前正在拉取的接口 ID。
func (a *APICollector) Running() map[int64]bool {
	out := map[int64]bool{}
	if a == nil {
		return out
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range a.workers {
		out[id] = true
	}
	return out
}

// State 返回接口的运行时统计（接收/失败/错误/最近时间）。
func (a *APICollector) State(id int64) (received, failed int64, errMsg string, last time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	st := a.state[id]
	a.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.received, st.failed, st.err, st.last
}

func (a *APICollector) Close() {
	if a == nil {
		return
	}
	a.cancel()
	a.wg.Wait()
}

func (a *APICollector) bump(id, n, failed int64, errMsg string) {
	a.mu.Lock()
	st := a.state[id]
	a.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	st.received += n
	st.failed += failed
	st.err = errMsg
	if n > 0 {
		st.last = time.Now()
	}
	st.mu.Unlock()
}

// Ingest 把一次 HTTP 请求体解析、入库，并触发告警评估。
// 返回成功入库条数。
func (a *APICollector) Ingest(ctx context.Context, it *store.CollectInterface, body []byte, remoteIP string) (int, error) {
	entries := parseAPIPayload(it, body, remoteIP)
	if len(entries) == 0 {
		return 0, nil
	}
	if len(entries) > maxAPIEntries {
		entries = entries[:maxAPIEntries]
	}
	wctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	n, err := a.logs.InsertLogs(wctx, entries)
	if err != nil {
		a.bump(it.ID, 0, int64(len(entries)), err.Error())
		return 0, fmt.Errorf("日志入库失败: %w", err)
	}
	a.bump(it.ID, int64(n), int64(len(entries)-n), "")
	if n > 0 {
		bg := context.Background()
		a.st.BumpCollectReceived(bg, it.ID, int64(n))
		a.evaluate(it, entries[:n])
	}
	return n, nil
}

// evaluate 尽力把 API 日志关联到资产台账，让告警规则同样生效。
func (a *APICollector) evaluate(it *store.CollectInterface, entries []*store.LogEntry) {
	if a.engine == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	byName := map[string][]*store.LogEntry{}
	for _, e := range entries {
		if e.Hostname != "" {
			byName[e.Hostname] = append(byName[e.Hostname], e)
		}
	}
	for name, es := range byName {
		h, _ := a.st.HostByHostname(ctx, name)
		a.engine.EvaluateLogs(ctx, h, es)
	}
}

// pull 定时请求外部地址取日志。
func (a *APICollector) pull(ctx context.Context, it *store.CollectInterface) {
	defer a.wg.Done()
	interval := time.Duration(it.IntervalSec) * time.Second
	if interval < time.Second {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	client := &http.Client{Timeout: 30 * time.Second}
	fetch := func() {
		target := expandAPIVars(it.URL, it.Token)
		reqCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
		if err != nil {
			a.bump(it.ID, 0, 0, err.Error())
			a.st.SetCollectInterfaceError(context.Background(), it.ID, err.Error())
			return
		}
		for k, v := range parseAPIHeaders(it.Headers) {
			req.Header.Set(k, expandAPIVars(v, it.Token))
		}
		resp, err := client.Do(req)
		if err != nil {
			a.bump(it.ID, 0, 0, err.Error())
			a.st.SetCollectInterfaceError(context.Background(), it.ID, err.Error())
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBody+1))
		if err != nil {
			a.bump(it.ID, 0, 0, err.Error())
			a.st.SetCollectInterfaceError(context.Background(), it.ID, err.Error())
			return
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			detail := strings.TrimSpace(string(body))
			msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, detail[:minAPI(len(detail), 200)])
			a.bump(it.ID, 0, 0, msg)
			a.st.SetCollectInterfaceError(context.Background(), it.ID, msg)
			return
		}
		if _, err := a.Ingest(reqCtx, it, body, apiRemoteIP(target)); err != nil {
			a.st.SetCollectInterfaceError(context.Background(), it.ID, err.Error())
			return
		}
		a.st.SetCollectInterfaceError(context.Background(), it.ID, "")
	}

	log.Printf("[api] 开始拉取 %s（%s，每 %s）", it.Name, it.URL, interval)
	fetch()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fetch()
		}
	}
}

func minAPI(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func expandAPIVars(s, token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "{token}", token), "${token}", token)
}

func apiRemoteIP(target string) string {
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// parseAPIHeaders 支持 JSON 对象或逐行的 "Key: value"。
func parseAPIHeaders(raw string) map[string]string {
	out := map[string]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &obj); err == nil {
		for k, v := range obj {
			out[k] = fmt.Sprint(v)
		}
		return out
	}
	for _, line := range strings.Split(raw, "\n") {
		if i := strings.Index(line, ":"); i > 0 {
			out[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
		}
	}
	return out
}

// ---------- 报文解析 ----------

func parseAPIPayload(it *store.CollectInterface, body []byte, remoteIP string) []*store.LogEntry {
	if len(body) == 0 {
		return nil
	}
	if len(body) > maxAPIBody {
		body = body[:maxAPIBody]
	}
	if dec, ok := logparse.DecodeBytes(body, it.Encoding); ok {
		body = dec
	}
	s := strings.TrimSpace(string(body))
	if s == "" {
		return nil
	}

	format := strings.ToLower(it.Format)
	// JSON：可能是单条对象、数组，或 {"logs":[...]} 包装，也可能是 JSONL。
	if format != "syslog" && format != "text" {
		if entries, ok := parseAPIJSON(it, s, remoteIP); ok && len(entries) > 0 {
			return entries
		}
	}
	if format == "json" {
		// 声明 JSON 但没解析出来，仍按文本收下，避免丢日志。
		return parseAPIText(it, s, remoteIP)
	}
	return parseAPIText(it, s, remoteIP)
}

func splitAPILines(s string) []string {
	out := make([]string, 0)
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if v := strings.TrimSpace(line); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func parseAPIText(it *store.CollectInterface, s string, remoteIP string) []*store.LogEntry {
	out := make([]*store.LogEntry, 0)
	for _, line := range splitAPILines(s) {
		e := logparse.ParseLine(line, it.DefaultHost, "api/"+it.Name)
		if e == nil {
			continue
		}
		if it.Category != "" {
			e.Category = it.Category
		}
		if e.Fields == nil {
			e.Fields = map[string]interface{}{}
		}
		logparse.SetDeviceIP(e.Fields, remoteIP)
		if e.Hostname == "" {
			e.Hostname = fallbackHost(it, remoteIP)
		}
		out = append(out, e)
	}
	return out
}

// parseAPIJSON 返回 (entries, ok)；ok=false 表示不是 JSON，交给文本解析。
func parseAPIJSON(it *store.CollectInterface, s string, remoteIP string) ([]*store.LogEntry, bool) {
	var root interface{}
	if err := json.Unmarshal([]byte(s), &root); err != nil {
		// JSONL：逐行解析，只要有一行是合法 JSON 对象就按 JSONL 处理。
		lines := splitAPILines(s)
		if len(lines) == 0 {
			return nil, false
		}
		out := make([]*store.LogEntry, 0, len(lines))
		okAny := false
		for _, line := range lines {
			var m map[string]interface{}
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				continue
			}
			okAny = true
			if e := parseAPIJSONEntry(it, m, remoteIP, line); e != nil {
				out = append(out, e)
			}
		}
		return out, okAny
	}
	raw, _ := json.Marshal(root)
	entries := parseAPIJSONValue(it, root, remoteIP, string(raw))
	return entries, len(entries) > 0
}

func parseAPIJSONValue(it *store.CollectInterface, v interface{}, remoteIP, raw string) []*store.LogEntry {
	switch t := v.(type) {
	case []interface{}:
		out := make([]*store.LogEntry, 0, len(t))
		for _, item := range t {
			b, _ := json.Marshal(item)
			out = append(out, parseAPIJSONValue(it, item, remoteIP, string(b))...)
		}
		return out
	case map[string]interface{}:
		for _, key := range []string{"logs", "events", "records", "data", "items", "list"} {
			if arr, ok := t[key]; ok {
				b, _ := json.Marshal(arr)
				if entries := parseAPIJSONValue(it, arr, remoteIP, string(b)); len(entries) > 0 {
					return entries
				}
			}
		}
		if e := parseAPIJSONEntry(it, t, remoteIP, raw); e != nil {
			return []*store.LogEntry{e}
		}
	}
	return nil
}

func parseAPIJSONEntry(it *store.CollectInterface, m map[string]interface{}, remoteIP, raw string) *store.LogEntry {
	e := &store.LogEntry{
		TS: time.Now(), Hostname: it.DefaultHost, Source: "api/" + it.Name,
		Category: it.Category, Severity: "info", Level: 6,
		Raw: raw, Fields: map[string]interface{}{}, Message: "",
	}
	if v := pickStr(m, "ts", "time", "@timestamp", "timestamp", "datetime", "date"); v != "" {
		if t := parseAPITime(v); t != nil {
			e.TS = *t
		}
	}
	if v := pickStr(m, "hostname", "host", "host_name", "instance", "node", "server"); v != "" {
		e.Hostname = v
	}
	if v := pickStr(m, "message", "msg", "log", "content", "text", "body", "event"); v != "" {
		e.Message = v
	}
	if v := pickStr(m, "app", "appname", "application", "service", "logger", "process"); v != "" {
		e.App = v
	}
	if v := pickStr(m, "severity", "level", "levelname", "loglevel", "lvl"); v != "" {
		sev := normalizeSeverity(v)
		e.Severity = sev
		e.Level = sevLevel(sev)
	}
	if v := pickStr(m, "event", "event_type", "action", "type"); v != "" && e.Event == "" {
		e.Event = v
	}
	if e.Message == "" {
		e.Message = raw
	}
	if e.Hostname == "" {
		e.Hostname = fallbackHost(it, remoteIP)
	}
	if e.Category == "" {
		e.Category = "app"
	}
	// 业务系统推送的 JSON 里往往自带 src_ip / 客户端地址，
	// 那个才是日志描述的对象；连接地址只作 device_ip。
	logparse.SetDeviceIP(e.Fields, remoteIP)
	e.Fields["api_source"] = it.Name
	// 其余字段整体留在 fields 里，检索时还能按名字查。
	for k, v := range m {
		switch k {
		case "ts", "time", "@timestamp", "timestamp", "datetime", "date",
			"hostname", "host", "host_name", "instance", "node", "server",
			"message", "msg", "log", "content", "text", "body", "event",
			"app", "appname", "application", "service", "logger", "process",
			"severity", "level", "levelname", "loglevel", "lvl", "event_type", "action", "type":
			continue
		}
		if sv, ok := v.(string); ok && len(sv) > 512 {
			continue
		}
		logparse.PutField(e.Fields, k, v)
	}
	// 结构化推送不经过 ParseLine，风险等级要在这里补，否则默认 0（流水）
	// 会让业务系统推上来的错误日志在列表里排到最不重要的位置。
	e.Risk = logparse.DecideRisk(e)
	return e
}

func fallbackHost(it *store.CollectInterface, remoteIP string) string {
	if it.DefaultHost != "" {
		return it.DefaultHost
	}
	if remoteIP != "" {
		return remoteIP
	}
	return "api-client"
}

func parseAPITime(v string) *time.Time {
	if t := parseTimeAny(v); t != nil {
		return t
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
		switch {
		case n > 1e18:
			n /= 1e9 // 纳秒
		case n > 1e14:
			n /= 1e3 // 毫秒
		}
		t := time.Unix(n, 0)
		return &t
	}
	return nil
}
