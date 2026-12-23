package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/loglens/loglens/internal/forward"
	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

// 日志转发与 Kafka 采集的管理接口。

func (s *Server) handleForwardList(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListForwardTargets(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	runtime := map[int64]map[string]interface{}{}
	if s.Fwd != nil {
		runtime = s.Fwd.Stats()
	}
	ok(w, map[string]interface{}{"items": items, "runtime": runtime})
}

func (s *Server) handleForwardCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.ForwardTarget
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := validateForward(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.Store.CreateForwardTarget(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadForward(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "forward.create", clientIP(r),
		map[string]interface{}{"name": created.Name, "kind": created.Kind, "addr": created.Addr})
	ok(w, map[string]interface{}{"item": created})
}

func (s *Server) handleForwardUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in store.ForwardTarget
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	if err := validateForward(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Store.UpdateForwardTarget(r.Context(), &in); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadForward(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "forward.update", clientIP(r),
		map[string]interface{}{"id": id, "name": in.Name})
	item, _ := s.Store.GetForwardTarget(r.Context(), id)
	ok(w, map[string]interface{}{"item": item})
}

func (s *Server) handleForwardDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteForwardTarget(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadForward(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "forward.delete", clientIP(r),
		map[string]interface{}{"id": id})
	ok(w, map[string]interface{}{"deleted": true})
}

// handleForwardTest 发一条测试日志，验证连通性与对端解析。
func (s *Server) handleForwardTest(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.GetForwardTarget(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "目标不存在")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	if t.Kind == "kafka" {
		if err := forward.SendKafkaTest(ctx, t); err != nil {
			fail(w, http.StatusBadGateway, "Kafka 写入失败："+err.Error())
			return
		}
		ok(w, map[string]interface{}{"ok": true, "detail": "已向 topic " + t.Topic + " 写入一条测试消息"})
		return
	}

	payload := fmt.Sprintf("<14>1 %s tmlens - - - - TmLens 日志转发连通性测试（%s）",
		time.Now().Format(time.RFC3339), time.Now().Format("15:04:05"))
	network := "udp"
	if strings.EqualFold(t.Protocol, "tcp") {
		network = "tcp"
	}
	conn, err := net.DialTimeout(network, t.Addr, 5*time.Second)
	if err != nil {
		fail(w, http.StatusBadGateway, "连接失败："+err.Error())
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(payload + "\n")); err != nil {
		fail(w, http.StatusBadGateway, "发送失败："+err.Error())
		return
	}
	ok(w, map[string]interface{}{"ok": true, "detail": "已通过 " + strings.ToUpper(network) + " 发送到 " + t.Addr})
}

func validateForward(t *store.ForwardTarget) error {
	t.Name = strings.TrimSpace(t.Name)
	t.Addr = strings.TrimSpace(t.Addr)
	if t.Name == "" {
		return fmt.Errorf("请填写目标名称")
	}
	if t.Addr == "" {
		return fmt.Errorf("请填写地址")
	}
	if t.Kind != "kafka" {
		t.Kind = "syslog"
	}
	if t.Kind == "syslog" {
		if t.Protocol != "tcp" {
			t.Protocol = "udp"
		}
		if _, _, err := net.SplitHostPort(t.Addr); err != nil {
			return fmt.Errorf("syslog 地址需为 host:port 形式，例如 10.0.0.9:514")
		}
	} else {
		if t.Topic == "" {
			return fmt.Errorf("Kafka 目标需要填写 topic")
		}
		if t.Protocol == "" {
			t.Protocol = "tcp"
		}
	}
	if t.Format == "" {
		t.Format = "json"
	}
	return nil
}

func (s *Server) reloadForward(ctx context.Context) {
	if s.Fwd == nil {
		return
	}
	targets, err := s.Store.ListForwardTargets(ctx)
	if err != nil {
		return
	}
	s.Fwd.Reload(targets)
}

// ---------- Kafka 采集源 ----------

func (s *Server) handleKafkaList(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListKafkaSources(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	running := map[int64]bool{}
	if s.Col != nil {
		running = s.Col.Running()
	}
	ok(w, map[string]interface{}{"items": items, "running": running, "charsets": logparse.Charsets})
}

func (s *Server) handleKafkaCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in store.KafkaSource
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := validateKafka(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.Store.CreateKafkaSource(r.Context(), &in)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadKafka(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "kafka.create", clientIP(r),
		map[string]interface{}{"name": created.Name, "topic": created.Topic})
	ok(w, map[string]interface{}{"item": created})
}

func (s *Server) handleKafkaUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in store.KafkaSource
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	in.ID = id
	if err := validateKafka(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Store.UpdateKafkaSource(r.Context(), &in); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadKafka(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "kafka.update", clientIP(r),
		map[string]interface{}{"id": id, "topic": in.Topic})
	item, _ := s.Store.GetKafkaSource(r.Context(), id)
	ok(w, map[string]interface{}{"item": item})
}

func (s *Server) handleKafkaDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Store.DeleteKafkaSource(r.Context(), id); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadKafka(r.Context())
	ok(w, map[string]interface{}{"deleted": true})
}

// handleKafkaTest 探测 broker 与 topic 是否可读（拉一次 leader 元数据）。
func (s *Server) handleKafkaTest(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		Brokers string `json:"brokers"`
		Topic   string `json:"topic"`
	}
	if err := readJSON(r, &in); err != nil || in.Brokers == "" {
		fail(w, http.StatusBadRequest, "请填写 broker 地址")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	brokers := strings.FieldsFunc(in.Brokers, func(c rune) bool { return c == ',' || c == ' ' || c == ';' })
	conn, err := kafka.DialContext(ctx, "tcp", strings.TrimSpace(brokers[0]))
	if err != nil {
		fail(w, http.StatusBadGateway, "连接 broker 失败："+err.Error())
		return
	}
	defer conn.Close()
	parts, err := conn.ReadPartitions(in.Topic)
	if err != nil {
		fail(w, http.StatusBadGateway, "读取 topic 失败（可能是 topic 不存在或无权限）："+err.Error())
		return
	}
	ok(w, map[string]interface{}{"ok": true, "partitions": len(parts), "brokers": len(brokers)})
}

func validateKafka(k *store.KafkaSource) error {
	k.Name = strings.TrimSpace(k.Name)
	k.Brokers = strings.TrimSpace(k.Brokers)
	k.Topic = strings.TrimSpace(k.Topic)
	if k.Name == "" {
		return fmt.Errorf("请填写采集源名称")
	}
	if k.Brokers == "" {
		return fmt.Errorf("请填写 broker 地址")
	}
	if k.Topic == "" {
		return fmt.Errorf("请填写 topic")
	}
	if k.GroupID == "" {
		k.GroupID = "tmlens"
	}
	if k.Format == "" {
		k.Format = "auto"
	}
	k.Encoding = logparse.NormalizeCharset(k.Encoding)
	return nil
}

func (s *Server) reloadKafka(ctx context.Context) {
	if s.Col == nil {
		return
	}
	items, err := s.Store.ListKafkaSources(ctx)
	if err != nil {
		return
	}
	s.Col.Reload(items)
}
