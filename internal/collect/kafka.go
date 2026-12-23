// Package collect 负责主动拉取型日志源。目前是 Kafka：
// 业务系统把日志投到 topic，平台作为 consumer 消费后统一解析入库。
//
// 和 syslog 的区别：syslog 是被推过来的，Kafka 是我们去拉，
// 所以这里要自己管 offset（交给 kafka-go 的 group 协调）、重连与限速。
package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

const (
	readBatch   = 200
	flushEvery  = time.Second
	maxMsgBytes = 1 << 20 // 单条消息上限 1MB，超长截断
)

// KafkaCollector 管理所有 Kafka 采集源。
type KafkaCollector struct {
	st   *store.Store
	logs store.LogStore // 当前生效的日志明细后端（PG / ClickHouse）

	mu      sync.Mutex
	workers map[int64]context.CancelFunc
	state   map[int64]*runState

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type runState struct {
	mu       sync.Mutex
	consumed int64
	failed   int64
	err      string
	last     time.Time
}

// NewKafka 创建采集器并按配置启动所有启用的源。
func NewKafka(ctx context.Context, st *store.Store, logs store.LogStore, sources []*store.KafkaSource) *KafkaCollector {
	if logs == nil {
		logs = st
	}
	c, cancel := context.WithCancel(ctx)
	k := &KafkaCollector{
		st: st, logs: logs, workers: map[int64]context.CancelFunc{}, state: map[int64]*runState{},
		ctx: c, cancel: cancel,
	}
	k.Reload(sources)
	k.wg.Add(1)
	go k.loopFlush()
	return k
}

// Reload 按新配置重建消费者：停掉不需要的，启动新增的。
func (k *KafkaCollector) Reload(sources []*store.KafkaSource) {
	k.mu.Lock()
	defer k.mu.Unlock()

	want := map[int64]*store.KafkaSource{}
	for _, s := range sources {
		if s.Enabled && s.Brokers != "" && s.Topic != "" {
			want[s.ID] = s
		}
	}
	for id, cancel := range k.workers {
		if _, ok := want[id]; !ok {
			cancel()
			delete(k.workers, id)
		}
	}
	for id, src := range want {
		if _, running := k.workers[id]; running {
			continue
		}
		ctx, cancel := context.WithCancel(k.ctx)
		k.workers[id] = cancel
		k.state[id] = &runState{}
		k.wg.Add(1)
		go k.consume(ctx, src)
	}
}

// Running 返回当前正在消费的源 ID。
func (k *KafkaCollector) Running() map[int64]bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[int64]bool{}
	for id := range k.workers {
		out[id] = true
	}
	return out
}

func (k *KafkaCollector) Close() {
	k.cancel()
	k.wg.Wait()
}

func (k *KafkaCollector) consume(ctx context.Context, src *store.KafkaSource) {
	defer k.wg.Done()

	group := src.GroupID
	if group == "" {
		group = "tmlens"
	}
	// 先探一次元数据：broker 不可达时 ReadMessage 会一直阻塞重试，
	// 页面上却显示"消费中"，看起来像是正常的。先探一次把真实错误记下来。
	if err := probe(src); err != nil {
		k.setErr(src.ID, err.Error())
		log.Printf("[kafka] %s 初始化探测失败（会继续重试）: %v", src.Name, err)
	}

	r := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        splitList(src.Brokers),
		GroupID:        group,
		Topic:          src.Topic,
		MinBytes:       1,
		MaxBytes:       10 << 20,
		MaxWait:        500 * time.Millisecond,
		CommitInterval: time.Second, // 自动提交位点，重启最多重复一秒的量
		StartOffset:    kafka.FirstOffset,
		ErrorLogger:    kafka.LoggerFunc(func(msg string, args ...interface{}) {}),
	})
	defer r.Close()

	log.Printf("[kafka] 开始消费 %s（%s → %s）", src.Name, src.Brokers, src.Topic)
	k.setErr(src.ID, "")

	var (
		buf    []*store.LogEntry
		lastFl = time.Now()
	)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		wctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		n, err := k.logs.InsertLogs(wctx, buf)
		cancel()
		if err != nil {
			k.bump(src.ID, int64(n), int64(len(buf)-n), err.Error())
			log.Printf("[kafka] %s 入库失败: %v", src.Name, err)
			return
		}
		k.bump(src.ID, int64(n), 0, "")
		buf = buf[:0]
		lastFl = time.Now()
	}

	for {
		select {
		case <-ctx.Done():
			flush()
			return
		default:
		}

		m, err := r.ReadMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				flush()
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				continue
			}
			k.setErr(src.ID, err.Error())
			log.Printf("[kafka] %s 读取失败（3 秒后重试）: %v", src.Name, err)
			select {
			case <-ctx.Done():
				flush()
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}

		e := parseMessage(src, m.Value, m.Time)
		if e != nil {
			buf = append(buf, e)
		}
		if len(buf) >= readBatch || time.Since(lastFl) >= flushEvery {
			flush()
		}
	}
}

// parseMessage 把一条 Kafka 消息转成标准日志。
//
// auto 模式的判断顺序：JSON（业务系统最常见）→ syslog（部分网关直接转发原文）→ 纯文本。
func parseMessage(src *store.KafkaSource, raw []byte, mt time.Time) *store.LogEntry {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) > maxMsgBytes {
		raw = raw[:maxMsgBytes]
	}
	// 业务系统往 Kafka 写 GBK 的情况不少（老 Java 应用、部分中间件），
	// 统一在这里按源配置转成 UTF-8，后面的 JSON / syslog / 文本分支都不必再关心编码。
	if dec, ok := logparse.DecodeBytes(raw, src.Encoding); ok {
		raw = dec
	}
	s := strings.TrimRight(string(raw), "\r\n")
	if strings.TrimSpace(s) == "" {
		return nil
	}

	format := strings.ToLower(src.Format)
	if format == "json" || (format == "auto" && strings.HasPrefix(strings.TrimSpace(s), "{")) {
		if e := parseJSONMessage(src, s, mt); e != nil {
			return e
		}
		if format == "json" {
			// 声明是 JSON 但解析失败，仍按文本收下，避免丢日志
			return finish(parseText(src, s))
		}
	}

	e := logparse.ParseLine(s, src.DefaultHost, "kafka/"+src.Topic)
	if e == nil {
		return nil
	}
	if mt.After(time.Time{}) && time.Since(mt) > 0 && time.Since(mt) < 30*24*time.Hour {
		// 消息时间比日志里写的更可信（业务侧时钟通常准）
		e.TS = mt
	}
	return finish(e)
}

func parseText(src *store.KafkaSource, s string) *store.LogEntry {
	if e := logparse.ParseLine(s, src.DefaultHost, "kafka/"+src.Topic); e != nil {
		return e
	}
	return nil
}

func finish(e *store.LogEntry) *store.LogEntry {
	if e == nil {
		return nil
	}
	if e.Fields == nil {
		e.Fields = map[string]interface{}{}
	}
	return e
}

// parseJSONMessage 业务系统的 JSON 日志字段名五花八门，这里做一遍常见别名归一。
func parseJSONMessage(src *store.KafkaSource, s string, mt time.Time) *store.LogEntry {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil
	}
	ts := mt
	if ts.IsZero() {
		ts = time.Now()
	}
	e := &store.LogEntry{
		TS: ts, Hostname: src.DefaultHost, Source: "kafka/" + src.Topic,
		Category: src.Category, Severity: "info", Level: 6,
		Raw: s, Fields: map[string]interface{}{}, Message: "",
	}

	if v := pickStr(m, "ts", "time", "@timestamp", "timestamp", "datetime", "date"); v != "" {
		if t := parseTimeAny(v); t != nil {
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
		e.Message = s
	}
	// 其余字段整体留在 fields 里，检索时还能按名字查；
	// 字段名先按字段别名字典归一，原始名仅在超长时丢弃。
	for k, v := range m {
		switch k {
		case "ts", "time", "@timestamp", "timestamp", "datetime", "date":
			continue
		}
		if sv, ok := v.(string); ok && len(sv) > 512 {
			continue
		}
		logparse.PutField(e.Fields, k, v)
	}
	if e.Category == "" {
		e.Category = "app"
	}
	// 同 api 结构化推送：不走 ParseLine，风险等级在这里补。
	e.Risk = logparse.DecideRisk(e)
	return e
}

func pickStr(m map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return t
			}
		case float64:
			return strconv.FormatFloat(t, 'f', -1, 64)
		}
	}
	return ""
}

func parseTimeAny(s string) *time.Time {
	layouts := []string{
		time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999", "2006-01-02 15:04:05", "2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return &t
		}
	}
	return nil
}

func normalizeSeverity(v string) string {
	switch strings.ToLower(v) {
	case "emergency", "emerg", "fatal", "panic":
		return "emergency"
	case "alert":
		return "alert"
	case "critical", "crit":
		return "critical"
	case "error", "err", "severe":
		return "error"
	case "warning", "warn":
		return "warning"
	case "notice":
		return "notice"
	case "debug", "trace":
		return "debug"
	}
	return "info"
}

func sevLevel(s string) int {
	switch s {
	case "emergency":
		return 0
	case "alert":
		return 1
	case "critical":
		return 2
	case "error":
		return 3
	case "warning":
		return 4
	case "notice":
		return 5
	case "debug":
		return 7
	}
	return 6
}

// probe 连一次 broker 并读 topic 元数据，5 秒超时，不阻塞消费主流程。
func probe(src *store.KafkaSource) error {
	brokers := splitList(src.Brokers)
	if len(brokers) == 0 {
		return errors.New("broker 地址为空")
	}
	d := &kafka.Dialer{Timeout: 5 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", brokers[0])
	if err != nil {
		return fmt.Errorf("连接 broker 失败：%w", err)
	}
	defer conn.Close()
	parts, err := conn.ReadPartitions(src.Topic)
	if err != nil {
		return fmt.Errorf("读取 topic %s 失败：%w", src.Topic, err)
	}
	if len(parts) == 0 {
		return fmt.Errorf("topic %s 不存在", src.Topic)
	}
	return nil
}

func (k *KafkaCollector) bump(id int64, consumed, failed int64, errMsg string) {
	k.mu.Lock()
	st, ok := k.state[id]
	if !ok {
		st = &runState{}
		k.state[id] = st
	}
	k.mu.Unlock()
	st.mu.Lock()
	st.consumed += consumed
	st.failed += failed
	if consumed > 0 {
		st.last = time.Now()
	}
	if errMsg != "" {
		st.err = errMsg
	} else if consumed > 0 {
		st.err = ""
	}
	st.mu.Unlock()
}

func (k *KafkaCollector) setErr(id int64, msg string) {
	k.mu.Lock()
	st, ok := k.state[id]
	if !ok {
		st = &runState{}
		k.state[id] = st
	}
	k.mu.Unlock()
	st.mu.Lock()
	st.err = msg
	st.mu.Unlock()
}

// loopFlush 每 20 秒把消费计数写回库。
func (k *KafkaCollector) loopFlush() {
	defer k.wg.Done()
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-k.ctx.Done():
			k.flush()
			return
		case <-t.C:
			k.flush()
		}
	}
}

func (k *KafkaCollector) flush() {
	k.mu.Lock()
	ids := make([]int64, 0, len(k.state))
	for id := range k.state {
		ids = append(ids, id)
	}
	k.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, id := range ids {
		k.mu.Lock()
		st := k.state[id]
		k.mu.Unlock()
		st.mu.Lock()
		c, f, e := st.consumed, st.failed, st.err
		st.consumed, st.failed = 0, 0
		st.mu.Unlock()
		if c == 0 && f == 0 && e == "" {
			continue
		}
		if err := k.st.BumpKafkaStats(ctx, id, c, f, e); err != nil {
			log.Printf("[kafka] 统计写库失败: %v", err)
		}
	}
}

func splitList(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
