// Package syslogd 接收 RFC3164 / RFC5424 syslog 报文（UDP + TCP）。
//
// 存在的理由：交换机、防火墙、路由器、数据库、存储这些设备装不了 Agent，
// 只能把日志按 syslog 推出来。没有这层，日志审计的覆盖面就是残缺的。
//
// 报文收上来后不自己解析，统一交给 logparse，与 Agent 上报走完全相同的
// 标准化链路，保证同一套字段、同一套分类、同一套告警规则。
package syslogd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/loglens/loglens/internal/alert"
	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

// Config 是接收器的运行参数。
type Config struct {
	UDPAddr    string        // 例 "0.0.0.0:514"，为空则不开 UDP
	TCPAddr    string        // 例 "0.0.0.0:514"，为空则不开 TCP
	MaxHosts   func() int    // 授权允许的主机上限，返回 <=0 表示不限
	Workers    int           // 解析协程数，默认 4
	QueueSize  int           // 待解析队列长度，默认 20000
	BatchSize  int           // 单批入库条数，默认 400
	FlushEvery time.Duration // 刷盘间隔，默认 500ms
}

// ListenerStat 是单个采集接口（监听地址）的运行状态。
type ListenerStat struct {
	ID       int64  `json:"id"`
	Protocol string `json:"protocol"`
	Addr     string `json:"addr"`
	Received int64  `json:"received"`
	Error    string `json:"error"`
}

// Stats 暴露给 /api/syslog/status。
type Stats struct {
	Enabled      bool           `json:"enabled"`
	UDPAddr      string         `json:"udp_addr"`
	TCPAddr      string         `json:"tcp_addr"`
	Listeners    []ListenerStat `json:"listeners"`
	Received     int64     `json:"received"`
	Inserted     int64     `json:"inserted"`
	Failed       int64     `json:"failed"`
	Dropped      int64     `json:"dropped"`
	Filtered     int64     `json:"filtered"` // 被匹配规则丢弃（不是队列溢出）
	Decoded      int64     `json:"decoded"`  // 按设备登记编码转码过的报文数
	QueueDepth   int       `json:"queue_depth"`
	Pending      int       `json:"pending"`
	LastMessage  time.Time `json:"last_message_at"`
	LastSourceIP string    `json:"last_source_ip"`
	UptimeSec    int64     `json:"uptime_sec"`
	RuleErr      string    `json:"rule_error"`
}

type rawItem struct {
	ip    string
	line  string
	proto string
}

type queued struct {
	host  *store.Host
	entry *store.LogEntry
}

type cacheItem struct {
	host *store.Host
	at   time.Time
}

// listenerInfo 对应一条动态采集接口。conn 实际类型是 net.PacketConn 或 net.Listener。
type listenerInfo struct {
	id       int64
	proto    string
	addr     string
	conn     interface{}
	cancel   context.CancelFunc
	done     chan struct{}
	received int64
	err      string
}

// Server 是 syslog 接收服务。
type Server struct {
	cfg    Config
	store  *store.Store
	logs   store.LogStore // 当前生效的日志明细后端（PG / ClickHouse）
	engine *alert.Engine
	rules  *RuleSet

	rawCh    chan rawItem
	mu       sync.Mutex
	buf      []*queued
	udp      net.PacketConn
	tcp      net.Listener
	listenMu sync.Mutex
	listeners map[string]*listenerInfo // key = protocol@addr，运行时可增删
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	cacheMu sync.Mutex
	cache   map[string]*cacheItem
	regMu   sync.Mutex // 串行化设备登记，保证授权上限不被并发突破
	countOK bool
	countAt time.Time

	// touchMu 节流刷新 syslog 设备的最后活跃时间：同一条流每 30s 最多写一次库。
	touchMu sync.Mutex
	touched map[string]time.Time

	received  int64
	inserted  int64
	failed    int64
	dropped   int64
	filtered  int64
	decoded   int64
	lastAt    int64
	lastIP    atomic.Value
	startedAt time.Time
}

// New 构造接收器。是否启用由调用方决定；具体监听地址来自采集管理接口表，
// cfg 里的 UDPAddr/TCPAddr 仅用于兼容旧启动参数，保留为可选固定监听。
func New(cfg Config, st *store.Store, logs store.LogStore, engine *alert.Engine) *Server {
	if logs == nil {
		logs = st
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 20000
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 400
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = 500 * time.Millisecond
	}
	s := &Server{
		cfg: cfg, store: st, logs: logs, engine: engine,
		rawCh: make(chan rawItem, cfg.QueueSize),
		cache: map[string]*cacheItem{},
		listeners: map[string]*listenerInfo{},
	}
	s.rules = NewRuleSet(st)
	s.lastIP.Store("")
	return s
}

// ReloadRules 配置变更后立即生效，不必等 30 秒缓存过期。
func (s *Server) ReloadRules() {
	if s == nil || s.rules == nil {
		return
	}
	s.rules.Invalidate()
}

// RuleError 返回规则加载错误，供管理接口提示。
func (s *Server) RuleError() string {
	if s == nil || s.rules == nil {
		return ""
	}
	return s.rules.Err()
}

// LogAuditOff 判断某台主机在资产台账里是否关掉了「日志审计」。
// Agent 上报的日志直接带 host_id，不经过 syslog 的规则归并，但台账开关必须同样生效：
// 关掉的目的就是「这台机器不要日志了」，不能因为走的是 Agent 通道就照收。
// 查的是内存里的台账快照（30 秒刷新），不会给每批上报都加一次查库。
func (s *Server) LogAuditOff(ip, hostname string) bool {
	if s == nil || s.rules == nil {
		return false
	}
	return s.rules.LogAuditOff(ip, hostname)
}

// Start 启动解析协程与启动参数里配置的固定监听地址。
// 采集管理里新增的接口通过 AddListener 运行时挂载，不需要重启服务。
func (s *Server) Start(parent context.Context) error {
	if s == nil {
		return nil
	}
	s.ctx, s.cancel = context.WithCancel(parent)
	s.startedAt = time.Now()

	if addr := s.cfg.UDPAddr; addr != "" {
		if err := s.AddListener(0, "udp", addr); err != nil {
			s.Stop()
			return err
		}
	}
	if addr := s.cfg.TCPAddr; addr != "" {
		if err := s.AddListener(0, "tcp", addr); err != nil {
			s.Stop()
			return err
		}
	}

	for i := 0; i < s.cfg.Workers; i++ {
		s.wg.Add(1)
		go s.worker()
	}
	s.wg.Add(1)
	go s.loopFlush()
	s.wg.Add(1)
	go s.loopReport()
	return nil
}

// AddListener 运行时新增一条 syslog 监听接口，重复添加同一地址视为成功。
func (s *Server) AddListener(id int64, proto, addr string) error {
	if s == nil {
		return fmt.Errorf("syslog 接收器未启用")
	}
	if s.ctx == nil {
		return fmt.Errorf("syslog 接收器尚未启动")
	}
	proto = strings.ToLower(strings.TrimSpace(proto))
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fmt.Errorf("监听地址不能为空")
	}
	if proto != "udp" && proto != "tcp" {
		return fmt.Errorf("不支持的协议: %s", proto)
	}
	key := proto + "@" + addr
	s.listenMu.Lock()
	defer s.listenMu.Unlock()
	if old, ok := s.listeners[key]; ok {
		old.id = id
		return nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	li := &listenerInfo{id: id, proto: proto, addr: addr, cancel: cancel, done: make(chan struct{})}
	switch proto {
	case "udp":
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			cancel()
			return fmt.Errorf("监听 syslog UDP %s 失败: %w", addr, err)
		}
		li.conn = pc
		s.wg.Add(1)
		go s.readUDP(ctx, pc, li)
	case "tcp":
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			cancel()
			return fmt.Errorf("监听 syslog TCP %s 失败: %w", addr, err)
		}
		li.conn = ln
		s.wg.Add(1)
		go s.acceptTCP(ctx, ln, li)
	}
	s.listeners[key] = li
	log.Printf("syslog 采集接口已启用：%s %s", strings.ToUpper(proto), addr)
	return nil
}

// RemoveListener 运行时摘掉一条监听接口，不影响其它接口与已入库数据。
func (s *Server) RemoveListener(proto, addr string) error {
	if s == nil {
		return nil
	}
	proto = strings.ToLower(strings.TrimSpace(proto))
	key := proto + "@" + strings.TrimSpace(addr)
	s.listenMu.Lock()
	li, ok := s.listeners[key]
	if ok {
		delete(s.listeners, key)
	}
	s.listenMu.Unlock()
	if !ok {
		return nil
	}
	li.cancel()
	switch c := li.conn.(type) {
	case net.PacketConn:
		_ = c.Close()
	case net.Listener:
		_ = c.Close()
	}
	select {
	case <-li.done:
	case <-time.After(2 * time.Second):
	}
	log.Printf("syslog 采集接口已停用：%s %s", strings.ToUpper(proto), addr)
	return nil
}

// ListenerStats 返回当前所有动态接口的运行状态。
func (s *Server) ListenerStats() []ListenerStat {
	if s == nil {
		return nil
	}
	s.listenMu.Lock()
	defer s.listenMu.Unlock()
	out := make([]ListenerStat, 0, len(s.listeners))
	for _, li := range s.listeners {
		out = append(out, ListenerStat{
			ID: li.id, Protocol: li.proto, Addr: li.addr,
			Received: atomic.LoadInt64(&li.received), Error: li.err,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Stop 停止所有采集接口并尽量把缓冲刷完。
func (s *Server) Stop() {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.listenMu.Lock()
	for key, li := range s.listeners {
		delete(s.listeners, key)
		li.cancel()
		switch c := li.conn.(type) {
		case net.PacketConn:
			_ = c.Close()
		case net.Listener:
			_ = c.Close()
		}
	}
	s.listenMu.Unlock()
	if s.udp != nil {
		s.udp.Close()
	}
	if s.tcp != nil {
		s.tcp.Close()
	}
	s.wg.Wait()
	s.flush(context.Background())
}

// Stats 返回运行指标。
func (s *Server) Stats() Stats {
	if s == nil {
		return Stats{Enabled: false}
	}
	st := Stats{
		Enabled:      s.udp != nil || s.tcp != nil || len(s.listeners) > 0,
		UDPAddr:      s.cfg.UDPAddr,
		TCPAddr:      s.cfg.TCPAddr,
		Listeners:    s.ListenerStats(),
		Received:     atomic.LoadInt64(&s.received),
		Inserted:     atomic.LoadInt64(&s.inserted),
		Failed:       atomic.LoadInt64(&s.failed),
		Dropped:      atomic.LoadInt64(&s.dropped),
		Filtered:     atomic.LoadInt64(&s.filtered),
		Decoded:      atomic.LoadInt64(&s.decoded),
		QueueDepth:   len(s.rawCh),
		UptimeSec:    int64(time.Since(s.startedAt).Seconds()),
		LastSourceIP: s.lastIP.Load().(string),
	}
	s.mu.Lock()
	st.Pending = len(s.buf)
	s.mu.Unlock()
	if ns := atomic.LoadInt64(&s.lastAt); ns > 0 {
		st.LastMessage = time.Unix(0, ns)
	}
	st.RuleErr = s.RuleError()
	return st
}

// ---------- 网络接收 ----------

func (s *Server) readUDP(ctx context.Context, pc net.PacketConn, li *listenerInfo) {
	defer s.wg.Done()
	defer close(li.done)
	buf := make([]byte, 65535)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			log.Printf("[syslog] UDP 读取出错: %v", err)
			li.err = err.Error()
			return
		}
		ip := ipOf(addr)
		raw := string(buf[:n])
		// 必须整包判断：二进制探测包里常夹杂 \r\n，拆行后 "Host: localhost" 之类
		// 的残余行看起来像正常文本，会被漏过并自动登记成假资产。
		if IsJunkPayload(raw) {
			s.noteJunk(ip)
			continue
		}
		for _, line := range splitPayload(raw) {
			if IsJunkPayload(line) {
				s.noteJunk(ip)
				continue
			}
			atomic.AddInt64(&li.received, 1)
			s.dispatch(rawItem{ip: ip, line: line, proto: "udp"})
		}
	}
}

func (s *Server) acceptTCP(ctx context.Context, ln net.Listener, li *listenerInfo) {
	defer s.wg.Done()
	defer close(li.done)
	sem := make(chan struct{}, 200) // 并发连接上限，防止被打爆
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			log.Printf("[syslog] TCP 接受连接出错: %v", err)
			li.err = err.Error()
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			conn.Close() // 超过并发上限，直接拒
			continue
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer func() { <-sem; s.wg.Done(); c.Close() }()
			s.readTCP(c, li)
		}(conn)
	}
}

func (s *Server) readTCP(conn net.Conn, li *listenerInfo) {
	ip := ipOf(conn.RemoteAddr())
	r := bufio.NewReaderSize(conn, 64*1024)
	// 一条 TCP 连接正常对应一台设备的 syslog 流；一旦读到 HTTP 探测或二进制乱码，
	// 说明对端不是 syslog 发送方，后续的 Host:/close 等请求头/碎片行一并丢弃。
	junkConn := false
	for {
		select {
		case <-s.ctx.Done():
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Minute))
		line, err := readFrame(r)
		if line = strings.TrimSpace(line); line != "" {
			if junkConn || IsHTTPProbe(line) || IsJunkPayload(line) {
				junkConn = true
				s.noteJunk(ip)
			} else {
				atomic.AddInt64(&li.received, 1)
				s.dispatch(rawItem{ip: ip, line: line, proto: "tcp"})
			}
		}
		if err != nil {
			if err != io.EOF {
				var ne net.Error
				if !errors.As(err, &ne) || !ne.Timeout() {
					return
				}
			}
			return
		}
	}
}

// noteJunk 累计被丢弃的非 syslog 报文，并按数量节流打日志。
func (s *Server) noteJunk(ip string) {
	atomic.AddInt64(&s.received, 1)
	if n := atomic.AddInt64(&s.filtered, 1); n == 1 || n%1000 == 1 {
		log.Printf("[syslog] 已忽略非 syslog 报文 %d 条（来自 %s）", n, ip)
	}
}

// readFrame 同时兼容 RFC6587 的两种分帧：
//   - octet-counting：   "123 <34>1 ..."（数字 + 空格 + 指定字节数）
//   - non-transparent：  以换行分隔
func readFrame(r *bufio.Reader) (string, error) {
	first, err := r.Peek(1)
	if err != nil {
		return "", err
	}
	if first[0] >= '0' && first[0] <= '9' {
		hdr, err := r.ReadString(' ')
		if err != nil {
			return "", err
		}
		n, cerr := strconv.Atoi(strings.TrimSpace(hdr))
		if cerr == nil && n > 0 && n <= 1<<20 {
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return string(buf), err
			}
			return string(buf), nil
		}
		// 头部不像长度，退回按行处理（把已读内容当作行首）
		rest, err := r.ReadString('\n')
		return hdr + rest, err
	}
	return r.ReadString('\n')
}

func (s *Server) dispatch(it rawItem) {
	if it.line == "" {
		return
	}
	select {
	case s.rawCh <- it:
	default:
		// 队列打满说明下游跟不上，宁可丢弃也不阻塞接收协程
		n := atomic.AddInt64(&s.dropped, 1)
		if n%1000 == 1 {
			log.Printf("[syslog] 队列已满，累计丢弃 %d 条（检查数据库写入速度）", n)
		}
	}
}

// ---------- 解析与归档 ----------

func (s *Server) worker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case it, ok := <-s.rawCh:
			if !ok {
				return
			}
			s.handle(it)
		}
	}
}

func (s *Server) handle(it rawItem) {
	atomic.AddInt64(&s.received, 1)
	atomic.StoreInt64(&s.lastAt, time.Now().UnixNano())
	s.lastIP.Store(it.ip)

	// 端口探测、健康检查或误配的 HTTP 请求打到 syslog 端口时，收到的是一串
	// 二进制/HTTP 报文；不拦截会变成满屏乱码日志，还会把来源 IP 自动登记成
	// 假资产、再触发离线事件。必须在解析和自动登记之前丢掉。
	if IsJunkPayload(it.line) {
		s.noteJunk(it.ip)
		return
	}

	// 与 Agent 上报完全同一套解析链，只是 source 标记成 syslog/udp|tcp
	// 编码必须在解析之前处理：GBK 报文里的中文如果按 UTF-8 硬解，
	// 会变成乱码落库，之后无论检索还是告警关键词匹配都对不上。
	// 这里用「源 IP + 报文里的主机名」找登记设备声明的编码。
	if enc := s.rules.EncodingFor(it.ip, quickHostname(it.line)); enc != "" && enc != "utf-8" {
		if dec, ok := logparse.DecodeString(it.line, enc); ok {
			it.line = dec
			atomic.AddInt64(&s.decoded, 1)
		}
	}

	// 源 IP 在解析前传入：按日志源定向生效的解析规则需要在同一次解析里
	// 就能匹配到设备，不能等解析完再补字段。
	e := logparse.ParseLine(it.line, "", "syslog/"+it.proto, it.ip)
	if e == nil {
		atomic.AddInt64(&s.failed, 1)
		return
	}
	// 审计要点：设备自报的 hostname 可以被伪造，发送方地址不行，两个都留。
	// 但解析规则若已从报文里提出来源（防火墙会话里的客户端 IP、nginx 的客户端地址），
	// 那才是这条日志描述的对象，不能拿发送方地址盖掉——发送方地址已在 device_ip 里。
	// 这里只补「报文没写来源」的情况，避免摘要说 10.0.0.201、字段却是 127.0.0.1。
	if v, _ := e.Fields["src_ip"].(string); strings.TrimSpace(v) == "" {
		e.Fields["src_ip"] = it.ip
	}

	// 接入台账与匹配规则：先判断丢不丢，再把上报的设备名归一成登记名。
	// 这样同一台设备换 IP、经汇聚器改名、大小写不一致，都不会在审计里裂成两行。
	m := s.rules.Apply(it.ip, e.Hostname, it.line)
	if m.Drop {
		atomic.AddInt64(&s.filtered, 1)
		return
	}
	if m.Name != "" {
		if e.Hostname != "" && !strings.EqualFold(e.Hostname, m.Name) {
			e.Fields["reported_hostname"] = e.Hostname
		}
		e.Hostname = m.Name
	}
	if m.Category != "" {
		e.Category = m.Category
	}
	if m.Severity != "" {
		e.Severity = m.Severity
		e.Level = syslogLevel(m.Severity)
	}
	if m.Kind != "" {
		e.Fields["device_kind"] = m.Kind
	}
	if m.Vendor != "" {
		e.Fields["device_vendor"] = m.Vendor
	}

	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	host := s.resolveHost(ctx, it.ip, e.Hostname)
	cancel()
	if host != nil {
		// 设备自报的名字与登记名不一致时（改名、伪造、经汇聚器改名），
		// 用登记名归并展示，原始值留档供审计核对
		if e.Hostname != "" && !strings.EqualFold(e.Hostname, host.Hostname) {
			e.Fields["reported_hostname"] = e.Hostname
		}
		e.HostID = host.ID
		e.Hostname = host.Hostname
	} else if e.Hostname == "" || e.Hostname == "localhost" || e.Hostname == "-" {
		// 未登记设备也照收，用 IP 兜底，绝不因为授权限制丢审计日志
		e.Hostname = it.ip
	}

	s.mu.Lock()
	s.buf = append(s.buf, &queued{host: host, entry: e})
	need := len(s.buf) >= s.cfg.BatchSize
	s.mu.Unlock()
	if need {
		s.flush(s.ctx)
	}
}

func (s *Server) resolveHost(ctx context.Context, ip, hostname string) *store.Host {
	// 缓存键必须带上设备名：经过日志汇聚器/NAT 时多个设备共用一个源 IP，
	// 只按 IP 缓存会把 fw-edge-01 的日志全部记到第一台设备名下。
	key := ip + "|" + hostname
	s.cacheMu.Lock()
	if it, ok := s.cache[key]; ok && time.Since(it.at) < 60*time.Second {
		s.cacheMu.Unlock()
		if it.host == nil {
			return nil
		}
		h := *it.host
		return &h
	}
	s.cacheMu.Unlock()

	var host *store.Host
	// 有设备名就只认设备名：报文自带的 hostname 是设备身份声明。
	// 绝不能再用源 IP 兜底，否则某台设备登记后占住 IP，
	// 经汇聚器同 IP 转发的其它设备会被它整片吞并（已实测踩坑）。
	// IP 兜底只留给"报文没给设备名"的情况。
	valid := hostname != "" && hostname != "-" && hostname != "localhost"
	if valid {
		if h, err := s.store.HostByHostname(ctx, hostname); err == nil && h != nil {
			host = h
		}
	} else {
		if h, err := s.store.HostByIP(ctx, ip); err == nil && h != nil {
			host = h
		}
	}
	if host == nil {
		host = s.register(ctx, hostname, ip)
	}

	s.cacheMu.Lock()
	if len(s.cache) > 5000 {
		s.cache = map[string]*cacheItem{}
	}
	// 写缓存必须用 key（ip|hostname）：早先写成 ip，导致读的 key 永远不命中，
	// 每条报文都要查一次库，高 EPS 下这台机器直接被数据库连接池拖死。
	s.cache[key] = &cacheItem{host: host, at: time.Now()}
	s.cacheMu.Unlock()

	if host == nil {
		return nil
	}
	h := *host
	return &h
}

// register 串行完成"查重 + 授权校验 + 落库"。
// 必须串行：并发登记时每个协程都会读到"尚有余额"，
// 实测五台设备同时接入会一起突破社区版 5 台上限。
func (s *Server) register(ctx context.Context, hostname, ip string) *store.Host {
	s.regMu.Lock()
	defer s.regMu.Unlock()

	name := hostname
	if name == "" || name == "-" || name == "localhost" {
		name = ip
	}
	if name == "" {
		return nil
	}
	// 等锁期间可能已被其它协程登记
	if h, err := s.store.HostByHostname(ctx, name); err == nil && h != nil {
		return h
	}
	if !s.canAddHost(ctx) {
		return nil
	}
	h, err := s.store.EnsureSyslogHost(ctx, name, ip)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("[syslog] 登记设备 %s 失败: %v", name, err)
		}
		return nil
	}
	// 名额刚被占用，让下一次校验重新查库，避免用旧计数放行
	s.cacheMu.Lock()
	s.countAt = time.Time{}
	s.cacheMu.Unlock()
	log.Printf("[syslog] 新设备接入：%s (%s)", name, ip)
	return h
}

func (s *Server) canAddHost(ctx context.Context) bool {
	if s.cfg.MaxHosts == nil {
		return true
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if time.Since(s.countAt) < 30*time.Second {
		return s.countOK
	}
	max := s.cfg.MaxHosts()
	if max <= 0 {
		s.countOK, s.countAt = true, time.Now()
		return true
	}
	n, err := s.store.CountHosts(ctx)
	if err != nil {
		return s.countOK
	}
	s.countOK, s.countAt = n < max, time.Now()
	return s.countOK
}

func (s *Server) loopFlush() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.flush(s.ctx)
		}
	}
}

func (s *Server) flush(parent context.Context) {
	s.mu.Lock()
	batch := s.buf
	s.buf = nil
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}

	entries := make([]*store.LogEntry, 0, len(batch))
	byHost := map[string][]*store.LogEntry{}
	hosts := map[string]*store.Host{}
	for _, q := range batch {
		entries = append(entries, q.entry)
		if q.host != nil {
			byHost[q.host.ID] = append(byHost[q.host.ID], q.entry)
			hosts[q.host.ID] = q.host
		}
	}

	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	n, err := s.logs.InsertLogs(ctx, entries)
	if err != nil {
		atomic.AddInt64(&s.failed, int64(len(entries)))
		log.Printf("[syslog] 批量入库失败（%d 条）: %v", len(entries), err)
		return
	}
	atomic.AddInt64(&s.inserted, int64(n))
	// 收到日志即代表设备还活着：刷新 last_seen/online（节流），
	// 否则 syslog 设备接入 2 分钟后就会被误判离线。
	for id := range byHost {
		s.touchHost(ctx, id)
	}

	if s.engine != nil {
		for id, es := range byHost {
			s.engine.EvaluateLogs(ctx, hosts[id], es)
		}
	}
}

// touchHost 刷新主机最后活跃时间，同一主机 30s 内只写一次库。
func (s *Server) touchHost(ctx context.Context, id string) {
	if id == "" {
		return
	}
	now := time.Now()
	s.touchMu.Lock()
	if s.touched == nil {
		s.touched = map[string]time.Time{}
	}
	if t, ok := s.touched[id]; ok && now.Sub(t) < 30*time.Second {
		s.touchMu.Unlock()
		return
	}
	s.touched[id] = now
	s.touchMu.Unlock()
	if err := s.store.TouchHost(ctx, id); err != nil {
		log.Printf("[syslog] 刷新主机活跃时间失败: %v", err)
	}
}

// IsHTTPProbe 判断是否是打到 syslog 端口上的 HTTP 探测请求行。
func IsHTTPProbe(s string) bool {
	upper := strings.ToUpper(strings.TrimSpace(s))
	for _, m := range []string{"HEAD /", "GET /", "POST /", "PUT /", "DELETE /", "OPTIONS /", "CONNECT "} {
		if strings.HasPrefix(upper, m) && (strings.Contains(upper, "HTTP/1.") || strings.Contains(upper, "HTTP/2")) {
			return true
		}
	}
	return false
}

// IsJunkPayload 判断收到的报文是否明显不是日志（二进制探测、HTTP 探测等）。
// 保留 GBK/GB18030 等旧编码的正常日志：非法 UTF-8 时先按 GB18030 尝试解码再判断。
func IsJunkPayload(s string) bool {
	if s == "" || len(s) > 1<<20 {
		return len(s) > 1<<20
	}
	if strings.IndexByte(s, 0) >= 0 {
		return true
	}
	if IsHTTPProbe(s) {
		return true
	}
	text := s
	if !utf8.ValidString(s) {
		if dec, ok := logparse.DecodeString(s, "gb18030"); ok {
			text = dec
		}
	}
	total, bad, meaningful := 0, 0, 0
	for _, r := range text {
		total++
		if r == utf8.RuneError {
			bad++
			continue
		}
		if r == '\t' || r == '\r' || r == '\n' {
			meaningful++
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Co, r) {
			bad++
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			meaningful++
			continue
		}
		if unicode.IsPrint(r) && strings.ContainsRune(" <>:/\\-_.=,+()[]{}@#%\"';|\\", r) {
			meaningful++
			continue
		}
		if unicode.IsPrint(r) && r > 0x7f {
			meaningful++
		}
	}
	if total == 0 {
		return true
	}
	if bad*100 > total*2 {
		return true
	}
	if meaningful*100 < total*25 {
		return true
	}
	return false
}

// loopReport 每 5 分钟打一行统计，便于在没有监控系统时也能看出接收是否正常。
func (s *Server) loopReport() {
	defer s.wg.Done()
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			st := s.Stats()
			log.Printf("[syslog] 收 %d / 入库 %d / 失败 %d / 丢弃 %d", st.Received, st.Inserted, st.Failed, st.Dropped)
		}
	}
}

// quickHostname 在完整解析之前，从原始报文里抠出设备名。
// 只处理 RFC5424 与 RFC3164 两种常见头部，抠不到就返回空——
// 它的唯一用途是让编码判断能按主机名匹配，不该有任何副作用。
func quickHostname(line string) string {
	i := strings.IndexByte(line, '>')
	if i < 0 || i+1 >= len(line) {
		return ""
	}
	f := strings.Fields(line[i+1:])
	if len(f) < 2 {
		return ""
	}
	// RFC5424: VERSION TIMESTAMP HOSTNAME APP-NAME ...
	if len(f[0]) == 1 && f[0] >= "1" && f[0] <= "9" && strings.Contains(f[1], "T") {
		if f[2] != "-" {
			return f[2]
		}
		return ""
	}
	// RFC3164: "Oct 11 22:14:15 hostname app: msg"
	if rfc3164Months[f[0]] && len(f) >= 4 {
		return f[3]
	}
	// 只有两段时按「时间戳 主机名」猜，宁缺勿错
	if len(f) == 2 {
		return f[1]
	}
	return ""
}

var rfc3164Months = map[string]bool{
	"Jan": true, "Feb": true, "Mar": true, "Apr": true, "May": true, "Jun": true,
	"Jul": true, "Aug": true, "Sep": true, "Oct": true, "Nov": true, "Dec": true,
}

// ---------- 工具 ----------

// syslogLevel 把级别名换算成 syslog 数字级别，保证 severity 与 level 一致。
func syslogLevel(sev string) int {
	switch strings.ToLower(sev) {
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
	return 6 // info
}

func ipOf(a net.Addr) string {
	switch v := a.(type) {
	case *net.UDPAddr:
		return v.IP.String()
	case *net.TCPAddr:
		return v.IP.String()
	}
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return host
}

// splitPayload 处理一个报文里塞了多条日志的情况（部分设备用换行拼装）。
func splitPayload(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.Contains(s, "\n") {
		return []string{s}
	}
	parts := strings.Split(s, "\n")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}
