package api

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/loglens/loglens/internal/store"
)

func (s *Server) handleScanCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	var in struct {
		Target string `json:"target"`
		Ports  string `json:"ports"`
		Args   string `json:"args"`
	}
	if err := readJSON(r, &in); err != nil || in.Target == "" {
		fail(w, http.StatusBadRequest, "请填写扫描目标（IP、CIDR 或逗号分隔）")
		return
	}
	if !s.Scan.Available() {
		fail(w, http.StatusBadRequest, "服务器未安装 nmap，无法执行无 Agent 扫描")
		return
	}
	job, err := s.Store.CreateScanJob(r.Context(), in.Target, in.Ports, in.Args, currentUser(r).Username)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "scan.create", clientIP(r),
		map[string]interface{}{"target": in.Target, "ports": in.Ports})
	go s.runScan(job.ID, in.Target, in.Ports, in.Args)
	ok(w, job)
}

func (s *Server) runScan(jobID, target, ports, args string) {
	ctx := context.Background()
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	res, err := s.Scan.Scan(ctx, target, ports, args)
	if err != nil {
		log.Printf("[scan] %s 失败: %v", target, err)
		_ = s.Store.FinishScanJob(ctx, jobID, "failed", 0, 0, err.Error())
		return
	}
	for _, h := range res.Hosts {
		asset := &store.Asset{
			IP: h.IP, Hostname: h.Hostname, MAC: h.MAC, Vendor: h.Vendor,
			OSGuess: h.OSGuess, Ports: h.Ports,
		}
		_, newPorts, err := s.Store.UpsertAsset(ctx, asset, jobID)
		if err != nil {
			log.Printf("[scan] 写入资产失败 %s: %v", h.IP, err)
			continue
		}
		if len(newPorts) > 0 {
			s.Engine.NewPorts(ctx, h.IP, h.Hostname, newPorts)
		}
	}
	_ = s.Store.FinishScanJob(ctx, jobID, "done", len(res.Hosts), res.Ports, "")
	log.Printf("[scan] %s 完成：%d 台主机 / %d 个开放端口", target, len(res.Hosts), res.Ports)
}

func (s *Server) handleScanList(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.Store.ListScanJobs(r.Context(), queryInt(r, "limit", 20))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{
		"items": jobs, "nmap": s.Scan.Available(), "nmap_version": s.Scan.Version(r.Context()),
	})
}

func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	assets, err := s.Store.ListAssets(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": assets, "total": len(assets), "ts": time.Now()})
}
