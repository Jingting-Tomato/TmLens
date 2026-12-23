package api

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/backup"
	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

// 资产历史日志：从设备侧拉一批「既往日志」用于辨认这台机器，
// 解析成标准条目后先**暂存**（asset_history_logs），不入日志库——
// 所以「日志分析」里查不到；确认无误点「入库」才写进日志明细，
// 之后和正常采集的日志一样参与检索、事件与告警。
//
// 这也是资产发现的第五种来源：有些设备既没开 syslog 也没装 Agent，
// 但能读到自己的日志文件 / 暴露一个日志接口，靠这批历史日志就能
// 确认「它是什么设备、在报什么」，再决定要不要登记进台账。

const (
	// 单次最多保留 1000 条：再多也不是「看历史」，而是搬库了，
	// 真需要全量请配采集项持续收。
	maxHistoryLines = 1000
	// 预览一次给前 200 条，其余前端翻页取，避免一次响应几 MB。
	historyPreview = 200
)

type assetHistoryFetchIn struct {
	// Key 是暂存主键（台账 s<id> 或 IP）；不传时按 source_id / ip 推导。
	Key      string `json:"key"`
	SourceID int64  `json:"source_id"`
	IP       string `json:"ip"`
	Hostname string `json:"hostname"`
	// SourceKind：remotefile（SFTP/FTP/NFS 上的日志文件）、api（HTTP 拉取）、paste（手工粘贴）
	SourceKind string `json:"source_kind"`
	Protocol   string `json:"protocol"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Password   string `json:"password"`
	Path       string `json:"path"`
	URL        string `json:"url"`
	Headers    string `json:"headers"`
	Content    string `json:"content"`
	Limit      int    `json:"limit"`
}

// handleAssetHistoryFetch 拉取并解析一批历史日志，整行覆盖旧暂存。
func (s *Server) handleAssetHistoryFetch(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in assetHistoryFetchIn
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	ip := strings.TrimSpace(in.IP)
	hostname := strings.TrimSpace(in.Hostname)
	key := strings.TrimSpace(in.Key)
	if key == "" {
		key = store.AssetHistoryKeyFor(in.SourceID, ip)
	}
	if key == "" {
		fail(w, http.StatusBadRequest, "请指定要拉取日志的资产或 IP")
		return
	}
	if hostname == "" {
		hostname = ip
	}
	limit := in.Limit
	if limit <= 0 || limit > maxHistoryLines {
		limit = maxHistoryLines
	}
	kind := strings.ToLower(strings.TrimSpace(in.SourceKind))
	if kind == "" {
		kind = "remotefile"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	rawText, desc, err := s.readHistorySource(ctx, kind, &in, limit)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	lines := splitTailLines(rawText, limit)
	if len(lines) == 0 {
		fail(w, http.StatusBadRequest, "没有读到任何日志行（来源可能是空文件或接口返回为空）")
		return
	}

	// 解析走和实时入库完全同一套规则：否则暂存里看到的样子
	// 和真正入库后的样子会不一致，预览就失去意义。
	entries := make([]*store.LogEntry, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if e := logparse.ParseLine(line, hostname, "history-"+kind, ip); e != nil {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		fail(w, http.StatusBadRequest, "日志行没能解析出任何条目")
		return
	}

	rec := &store.AssetHistoryLog{
		HostKey: key, Hostname: hostname, IP: ip,
		SourceKind: kind, SourceDesc: desc,
		FetchedAt: time.Now(), Total: len(lines), Parsed: len(entries),
		Lines: entries,
	}
	if err := s.Store.SaveAssetHistory(ctx, rec); err != nil {
		fail(w, http.StatusInternalServerError, "保存暂存失败："+err.Error())
		return
	}
	s.Store.Audit(ctx, currentUser(r).Username, "asset.history.fetch", clientIP(r),
		map[string]interface{}{"key": key, "kind": kind, "total": len(lines), "parsed": len(entries)})

	ok(w, map[string]interface{}{
		"key": key, "source_kind": kind, "source_desc": desc,
		"total": len(lines), "parsed": len(entries),
		"limit": limit, "preview": previewEntries(entries, historyPreview),
		"first_ts": entries[0].TS, "last_ts": entries[len(entries)-1].TS,
		"committed": false,
	})
}

// readHistorySource 按来源类型把原始文本取回来。
func (s *Server) readHistorySource(ctx context.Context, kind string, in *assetHistoryFetchIn, limit int) (string, string, error) {
	switch kind {
	case "paste":
		return in.Content, "手工粘贴", nil
	case "api":
		url := strings.TrimSpace(in.URL)
		if url == "" {
			return "", "", fmt.Errorf("请填写日志接口地址")
		}
		client := &http.Client{Timeout: 60 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", "", fmt.Errorf("接口地址无效：%v", err)
		}
		for k, v := range probeHeaders(in.Headers) {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", "", fmt.Errorf("拉取失败：%v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			buf := make([]byte, 200)
			n, _ := resp.Body.Read(buf)
			return "", "", fmt.Errorf("接口返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(buf[:n])))
		}
		// 日志接口可能返回几十 MB，只留尾部够用的量：按行数截断更准，
		// 这里先整体读进来再切尾（limit 最大 1000 行，量级可控）。
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if err != nil {
			return "", "", fmt.Errorf("读取响应失败：%v", err)
		}
		return string(body), "HTTP 拉取 " + url, nil

	case "remotefile":
		protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
		if protocol == "" {
			protocol = backup.TypeSFTP
		}
		if strings.TrimSpace(in.Host) == "" && protocol != backup.TypeNFS {
			return "", "", fmt.Errorf("请填写设备地址")
		}
		fp := strings.ReplaceAll(strings.TrimSpace(in.Path), "\\", "/")
		if fp == "" {
			return "", "", fmt.Errorf("请填写日志文件路径")
		}
		dir, base := path.Split(fp)
		cfg := backup.Config{
			Type: protocol, Host: strings.TrimSpace(in.Host), Port: in.Port,
			User: in.User, Password: in.Password,
			Path: strings.TrimRight(dir, "/"), Timeout: 30,
		}
		rm, err := backup.New(ctx, cfg)
		if err != nil {
			return "", "", fmt.Errorf("连接失败：%v", err)
		}
		defer rm.Close()
		files, err := rm.List(ctx)
		if err != nil {
			return "", "", fmt.Errorf("列出目录失败：%v", err)
		}
		matched := []backup.File{}
		for _, f := range files {
			if base == "" || base == "*" {
				matched = append(matched, f)
				continue
			}
			if hit, _ := filepath.Match(base, f.Name); hit {
				matched = append(matched, f)
			}
		}
		if len(matched) == 0 {
			return "", "", fmt.Errorf("目录「%s」下没有匹配「%s」的文件（共 %d 个文件）", cfg.Path, base, len(files))
		}
		// 匹配到多个（如 /var/log/*.log）时取最近修改的那个：
		// 历史日志的意义是「最近发生过什么」，把历史归档文件拼进来反而更乱。
		sort.SliceStable(matched, func(i, j int) bool { return matched[i].Time > matched[j].Time })
		target := matched[0]
		tmp, err := os.CreateTemp("", "tmlens-history-*.log")
		if err != nil {
			return "", "", fmt.Errorf("创建临时文件失败：%v", err)
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		if err := rm.Download(ctx, target.Name, tmpPath); err != nil {
			return "", "", fmt.Errorf("读取文件「%s」失败：%v", target.Name, err)
		}
		fh, err := os.Open(tmpPath)
		if err != nil {
			return "", "", fmt.Errorf("打开临时文件失败：%v", err)
		}
		defer fh.Close()
		body, err := io.ReadAll(io.LimitReader(fh, 64<<20))
		if err != nil {
			return "", "", fmt.Errorf("读取文件内容失败：%v", err)
		}
		return string(body), fmt.Sprintf("%s %s/%s（%d 字节，匹配 %d 个文件取最新）",
			strings.ToUpper(protocol), cfg.Host, target.Name, target.Size, len(matched)), nil
	}
	return "", "", fmt.Errorf("不支持的日志来源：%s", kind)
}

// splitTailLines 取文本末尾 n 行：日志文件是追加写的，
// 「最近 1000 条」才是历史日志要看的那段，头部往往是几个月前的旧行。
func splitTailLines(text string, n int) []string {
	all := make([]string, 0, 1024)
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		all = append(all, sc.Text())
	}
	// Scanner 遇到超长行会报错并中断，此时保留已读到的部分即可。
	if n > 0 && len(all) > n {
		all = all[len(all)-n:]
	}
	return all
}

// previewEntries 去掉不适合一次性下发的重字段（原文可能很长），
// 但仍保留 raw 供「看原文」用——截断到 1KB 以内足够辨认。
func previewEntries(entries []*store.LogEntry, max int) []*store.LogEntry {
	if len(entries) > max {
		entries = entries[:max]
	}
	out := make([]*store.LogEntry, 0, len(entries))
	for _, e := range entries {
		c := *e
		if len(c.Raw) > 1024 {
			c.Raw = c.Raw[:1024] + "…"
		}
		if c.Fields != nil && len(c.Fields) > 24 {
			n := map[string]interface{}{}
			i := 0
			for k, v := range c.Fields {
				n[k] = v
				i++
				if i >= 24 {
					break
				}
			}
			c.Fields = n
		}
		out = append(out, &c)
	}
	return out
}

// handleAssetHistoryGet 读取某台资产的暂存明细（分页）。
func (s *Server) handleAssetHistoryGet(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		fail(w, http.StatusBadRequest, "请提供资产标识")
		return
	}
	rec, err := s.Store.GetAssetHistory(r.Context(), key)
	if err != nil {
		ok(w, map[string]interface{}{"key": key, "parsed": 0, "items": []interface{}{}, "exists": false})
		return
	}
	offset := queryInt(r, "offset", 0)
	limit := queryInt(r, "limit", 200)
	if limit <= 0 || limit > maxHistoryLines {
		limit = 200
	}
	items := rec.Lines
	total := len(items)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	ok(w, map[string]interface{}{
		"exists": true, "key": rec.HostKey, "hostname": rec.Hostname, "ip": rec.IP,
		"source_kind": rec.SourceKind, "source_desc": rec.SourceDesc,
		"fetched_at": rec.FetchedAt, "total": rec.Total, "parsed": rec.Parsed,
		"imported": rec.Imported, "committed": rec.CommittedAt != nil,
		"committed_at": rec.CommittedAt, "committed_by": rec.CommittedBy,
		"items": previewEntries(items[offset:end], limit), "offset": offset,
	})
}

// handleAssetHistoryPending 给资产列表/确认页标注「这台有过历史日志拉取」。
func (s *Server) handleAssetHistoryPending(w http.ResponseWriter, r *http.Request) {
	stamps, err := s.Store.ListAssetHistoryStamps(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": stamps})
}

// handleAssetHistoryCommit 把暂存条目真正写进日志明细：这一步之后
// 日志分析、事件、告警才开始"看得见"这批日志。同一批只入一次。
func (s *Server) handleAssetHistoryCommit(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in struct {
		Key      string `json:"key"`
		Hostname string `json:"hostname"`
		// TsMode=now 时把时间改成当前时间（设备日志时间不可信/太旧时用），
		// 默认 original：审计要看的是"当时发生了什么"。
		TsMode string `json:"ts_mode"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Key) == "" {
		fail(w, http.StatusBadRequest, "请提供资产标识")
		return
	}
	key := strings.TrimSpace(in.Key)
	rec, err := s.Store.GetAssetHistory(r.Context(), key)
	if err != nil || rec == nil {
		fail(w, http.StatusNotFound, "没有待入库的历史日志，请先拉取")
		return
	}
	if len(rec.Lines) == 0 {
		fail(w, http.StatusBadRequest, "暂存里没有可入库的条目")
		return
	}
	if rec.Imported > 0 {
		fail(w, http.StatusBadRequest, fmt.Sprintf("这批日志已入库 %d 条，不能重复入库；如需补收请重新拉取", rec.Imported))
		return
	}
	hostname := strings.TrimSpace(in.Hostname)
	if hostname == "" {
		hostname = rec.Hostname
	}
	if hostname == "" {
		hostname = rec.IP
	}
	now := time.Now()
	entries := make([]*store.LogEntry, 0, len(rec.Lines))
	for _, e := range rec.Lines {
		c := *e
		c.Hostname = hostname
		c.Source = "history"
		if strings.EqualFold(strings.TrimSpace(in.TsMode), "now") {
			c.TS = now
		}
		entries = append(entries, &c)
	}
	// InsertLogs 内部会触发入库钩子（转发 / 事件订阅 / 告警），
	// 所以入库后这批日志和实时采集的完全同权，不是"只写了个库"。
	n, err := s.Logs.InsertLogs(r.Context(), entries)
	if err != nil {
		fail(w, http.StatusInternalServerError, "入库失败："+err.Error())
		return
	}
	if err := s.Store.MarkAssetHistoryCommitted(r.Context(), key, currentUser(r).Username, n); err != nil {
		// 入库已成功，标记失败只是界面状态问题，不该回滚已写入的日志。
		fmt.Printf("[warn] 标记历史日志入库状态失败: %v\n", err)
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "asset.history.commit", clientIP(r),
		map[string]interface{}{"key": key, "hostname": hostname, "imported": n})
	ok(w, map[string]interface{}{"key": key, "imported": n, "hostname": hostname})
}

// handleAssetHistoryDelete 丢弃暂存（已入库的记录不清日志，只清暂存）。
func (s *Server) handleAssetHistoryDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		fail(w, http.StatusBadRequest, "请提供资产标识")
		return
	}
	if err := s.Store.DeleteAssetHistory(r.Context(), key); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok(w, map[string]interface{}{"deleted": key})
}
