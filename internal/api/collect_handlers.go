package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
	"github.com/loglens/loglens/internal/syslogd"
)

// 采集管理：把 syslog 监听接口与 Kafka 采集源合成一张清单。
// syslog 接口支持运行时增删启停；Kafka 沿用原有的 /api/kafka/sources 接口，
// 这里只负责在列表里带回它的运行状态，页面再按类型分派编辑请求。

type collectInterfaceIn struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Protocol    string `json:"protocol"`
	ListenHost  string `json:"listen_host"`
	Port        int    `json:"port"`
	Enabled     *bool  `json:"enabled"`
	Note        string `json:"note"`
	Token       string `json:"token"`
	APIMode     string `json:"api_mode"`
	URL         string `json:"url"`
	Headers     string `json:"headers"`
	IntervalSec int    `json:"interval_sec"`
	Format      string `json:"format"`
	DefaultHost string `json:"default_host"`
	Category    string `json:"category"`
	Encoding    string `json:"encoding"`
}

func (in *collectInterfaceIn) toModel() *store.CollectInterface {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return &store.CollectInterface{
		Name: strings.TrimSpace(in.Name), Kind: strings.ToLower(strings.TrimSpace(in.Kind)),
		Protocol: strings.ToLower(strings.TrimSpace(in.Protocol)),
		ListenHost: strings.TrimSpace(in.ListenHost), Port: in.Port,
		Enabled: enabled, Note: strings.TrimSpace(in.Note),
		Token: strings.TrimSpace(in.Token), APIMode: strings.TrimSpace(in.APIMode),
		URL: strings.TrimSpace(in.URL), Headers: strings.TrimSpace(in.Headers),
		IntervalSec: in.IntervalSec, Format: strings.TrimSpace(in.Format),
		DefaultHost: strings.TrimSpace(in.DefaultHost), Category: strings.TrimSpace(in.Category),
		Encoding: strings.TrimSpace(in.Encoding),
	}
}

// reloadAPI 让 API 采集接口的增删启停立即生效。
func (s *Server) reloadAPI() {
	if s.API != nil {
		s.API.ReloadAll(context.Background())
	}
}

// applyInterface 把数据库里的接口配置实时应用到 syslog 接收器。
// oldAddr 非空时先摘掉旧地址（编辑场景），避免同一协议占两个端口。
func (s *Server) applyInterface(ctx context.Context, id int64, proto, oldAddr string, it *store.CollectInterface) {
	if it.Kind != "" && it.Kind != "syslog" {
		return // API 接口由 APICollector 负责
	}
	if s.Syslog == nil {
		s.Store.SetCollectInterfaceError(ctx, id, "syslog 接收器未启用")
		return
	}
	if strings.TrimSpace(oldAddr) != "" {
		_ = s.Syslog.RemoveListener(proto, oldAddr)
	}
	if !it.Enabled {
		s.Store.SetCollectInterfaceError(ctx, id, "")
		return
	}
	if err := s.Syslog.AddListener(it.ID, it.Protocol, it.Addr()); err != nil {
		s.Store.SetCollectInterfaceError(ctx, id, err.Error())
		return
	}
	s.Store.SetCollectInterfaceError(ctx, id, "")
}

func (s *Server) handleCollectList(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListCollectInterfaces(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取采集接口失败: "+err.Error())
		return
	}
	stats := syslogd.Stats{}
	if s.Syslog != nil {
		stats = s.Syslog.Stats()
	}
	running := map[string]syslogd.ListenerStat{}
	for _, ls := range stats.Listeners {
		running[ls.Protocol+"@"+ls.Addr] = ls
	}
	apiRunning := s.API.Running()
	// Docker / 飞牛应用包会把宿主机端口映射到容器 514（例如飞牛版 5514→514），
	// 页面展示应以宿主机对外端口为准，同时保留容器内实际监听地址。
	hostPort := 0
	if v := strings.TrimSpace(os.Getenv("LOGLENS_SYSLOG_HOST_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			hostPort = n
		}
	}
	rows := make([]map[string]interface{}, 0, len(items))
	for _, it := range items {
		runningNow := false
		received := int64(0)
		if it.Kind == "api" {
			runningNow = it.Enabled && (it.APIMode == "push" || apiRunning[it.ID])
			received = it.Received
			if sr, _, _, _ := s.API.State(it.ID); sr > received {
				received = sr
			}
		} else {
			ls, ok := running[it.Protocol+"@"+it.Addr()]
			runningNow, received = ok, ls.Received
		}
		row := map[string]interface{}{
			"id": it.ID, "name": it.Name, "kind": it.Kind, "protocol": it.Protocol,
			"listen_host": it.ListenHost, "port": it.Port, "listen": it.Addr(),
			"enabled": it.Enabled, "note": it.Note, "last_error": it.LastError,
			"created_at": it.CreatedAt,
			"running": runningNow, "received": received,
			"token": it.Token, "endpoint": it.Endpoint(), "api_mode": it.APIMode,
			"url": it.URL, "headers": it.Headers, "interval_sec": it.IntervalSec,
			"format": it.Format, "default_host": it.DefaultHost, "category": it.Category,
			"encoding": it.Encoding, "last_at": it.LastAt,
		}
		if it.Kind != "api" && hostPort > 0 && it.Port == 514 {
			addr := it.Addr()
			if h, _, err := net.SplitHostPort(addr); err == nil {
				if h == "" {
					h = "0.0.0.0"
				}
				row["host_listen"] = net.JoinHostPort(h, strconv.Itoa(hostPort))
				row["host_port"] = hostPort
			}
		}
		rows = append(rows, row)
	}

	kafkaItems := make([]*store.KafkaSource, 0)
	if ks, err := s.Store.ListKafkaSources(r.Context()); err == nil {
		kafkaItems = ks
	}
	kafkaRunning := map[int64]bool{}
	if s.Col != nil {
		kafkaRunning = s.Col.Running()
	}
	ok(w, map[string]interface{}{
		"items": rows, "kafka": kafkaItems, "kafka_running": kafkaRunning,
		"syslog": stats, "charsets": logparse.Charsets, "syslog_host_port": hostPort,
	})
}

func (s *Server) handleCollectCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in collectInterfaceIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	it, err := s.Store.SaveCollectInterface(r.Context(), in.toModel())
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	if it.Kind == "api" {
		s.reloadAPI()
	} else {
		s.applyInterface(r.Context(), it.ID, "", "", it)
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "collect.interface.create", clientIP(r),
		map[string]interface{}{"name": it.Name, "kind": it.Kind, "addr": it.Addr()})
	ok(w, it)
}

func (s *Server) handleCollectUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	old, err := s.Store.GetCollectInterface(r.Context(), id)
	if err != nil {
		fail(w, http.StatusBadRequest, "接口不存在")
		return
	}
	var in collectInterfaceIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	it := in.toModel()
	it.ID = id
	if it.Kind == "api" && it.Token == "" {
		it.Token = old.Token // 编辑时留空表示沿用原 token
	}
	it, err = s.Store.SaveCollectInterface(r.Context(), it)
	if err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	if it.Kind == "api" {
		s.reloadAPI()
	} else {
		s.applyInterface(r.Context(), id, old.Protocol, old.Addr(), it)
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "collect.interface.update", clientIP(r),
		map[string]interface{}{"id": id, "kind": it.Kind, "addr": it.Addr()})
	ok(w, it)
}

func (s *Server) handleCollectDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	it, err := s.Store.GetCollectInterface(r.Context(), id)
	if err != nil {
		fail(w, http.StatusBadRequest, "接口不存在")
		return
	}
	if err := s.Store.DeleteCollectInterface(r.Context(), id); err != nil {
		fail(w, http.StatusBadRequest, "删除失败: "+err.Error())
		return
	}
	if it.Kind == "api" {
		s.reloadAPI()
	} else if s.Syslog != nil {
		_ = s.Syslog.RemoveListener(it.Protocol, it.Addr())
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "collect.interface.delete", clientIP(r),
		map[string]interface{}{"id": id, "addr": it.Addr()})
	ok(w, map[string]interface{}{"deleted": id})
}

func (s *Server) handleCollectToggle(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	it, err := s.Store.GetCollectInterface(r.Context(), id)
	if err != nil {
		fail(w, http.StatusBadRequest, "接口不存在")
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := s.Store.SetCollectInterfaceEnabled(r.Context(), id, in.Enabled); err != nil {
		fail(w, http.StatusBadRequest, "保存失败: "+err.Error())
		return
	}
	it.Enabled = in.Enabled
	if it.Kind == "api" {
		s.reloadAPI()
	} else {
		s.applyInterface(r.Context(), id, it.Protocol, it.Addr(), it)
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "collect.interface.toggle", clientIP(r),
		map[string]interface{}{"id": id, "enabled": in.Enabled})
	ok(w, map[string]interface{}{"id": id, "enabled": in.Enabled})
}

// handleCollectToken 重置 API 推送 token；旧 token 立即失效。
func (s *Server) handleCollectToken(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	it, err := s.Store.GetCollectInterface(r.Context(), id)
	if err != nil || it.Kind != "api" {
		fail(w, http.StatusBadRequest, "API 接口不存在")
		return
	}
	token := store.NewCollectToken()
	if err := s.Store.RegenerateCollectToken(r.Context(), id, token); err != nil {
		fail(w, http.StatusBadRequest, "重置失败: "+err.Error())
		return
	}
	s.reloadAPI()
	s.Store.Audit(r.Context(), currentUser(r).Username, "collect.interface.token", clientIP(r),
		map[string]interface{}{"id": id})
	ok(w, map[string]interface{}{"token": token, "endpoint": "/api/collect/ingest/" + token})
}

// handleCollectIngest 是外部系统推日志的公开入口，靠接口 token 鉴权。
func (s *Server) handleCollectIngest(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	it, err := s.Store.CollectInterfaceByToken(r.Context(), token)
	if err != nil {
		fail(w, http.StatusUnauthorized, "无效的采集 token")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "请求体过大或读取失败")
		return
	}
	if s.API == nil {
		fail(w, http.StatusServiceUnavailable, "API 采集器未启用")
		return
	}
	n, err := s.API.Ingest(r.Context(), it, body, clientIP(r))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"accepted": n})
}
