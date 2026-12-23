package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// 存储管理：在线数据（日志库）与离线数据（归档文件）各有一条保留规则。
// 规则按「天数」保留，或当数据盘使用率达到「百分比」时清理最旧数据。
// 配置存进 settings 表，沿用现有设置通路，后台每小时与手动触发共用同一套执行逻辑。
type storagePolicy struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"` // days | percent
	Days    int    `json:"days"`
	Pct     int    `json:"pct"`
}

type storagePolicies struct {
	Online  storagePolicy `json:"online"`
	Offline storagePolicy `json:"offline"`
}

type storageCleanupResult struct {
	OnlineRows  int64    `json:"online_rows"`
	OfflineFiles int     `json:"offline_files"`
	OfflineBytes int64   `json:"offline_bytes"`
	Notes       []string `json:"notes"`
}

func (s *Server) storageString(ctx context.Context, key, def string) string {
	raw, err := s.Store.GetSetting(ctx, key)
	if err != nil {
		return def
	}
	var v struct {
		V string `json:"v"`
	}
	if jsonUnmarshal(raw, &v) != nil || strings.TrimSpace(v.V) == "" {
		return def
	}
	return v.V
}

func (s *Server) storageInt(ctx context.Context, key string, def int) int {
	raw, err := s.Store.GetSetting(ctx, key)
	if err != nil {
		return def
	}
	var v struct {
		V int `json:"v"`
	}
	if jsonUnmarshal(raw, &v) != nil || v.V < 1 {
		return def
	}
	return v.V
}

func (s *Server) storageBool(ctx context.Context, key string, def bool) bool {
	raw, err := s.Store.GetSetting(ctx, key)
	if err != nil {
		return def
	}
	var v struct {
		V bool `json:"v"`
	}
	if jsonUnmarshal(raw, &v) != nil {
		return def
	}
	return v.V
}

// loadStoragePolicies 默认值与社区版上限一致：在线 30 天、离线 60 天。
// 已是旧配置的部署不会被动改写——只在用户未配置时才用默认值。
func (s *Server) loadStoragePolicies(ctx context.Context) storagePolicies {
	retention := s.storageInt(ctx, "retention_days", 30)
	archiveAfter := s.storageInt(ctx, "archive_after_days", 60)
	onlineMode := strings.ToLower(s.storageString(ctx, "storage_online_mode", "days"))
	offlineMode := strings.ToLower(s.storageString(ctx, "storage_offline_mode", "days"))
	if onlineMode != "percent" {
		onlineMode = "days"
	}
	if offlineMode != "percent" {
		offlineMode = "days"
	}
	p := storagePolicies{
		Online: storagePolicy{
			Enabled: s.storageBool(ctx, "storage_online_enabled", true),
			Mode:    onlineMode,
			Days:    s.storageInt(ctx, "storage_online_days", retention),
			Pct:     s.storageInt(ctx, "storage_online_pct", 80),
		},
		Offline: storagePolicy{
			Enabled: s.storageBool(ctx, "storage_offline_enabled", true),
			Mode:    offlineMode,
			Days:    s.storageInt(ctx, "storage_offline_days", archiveAfter),
			Pct:     s.storageInt(ctx, "storage_offline_pct", 80),
		},
	}
	// 从高授权降级到社区版后，配置里可能还留着 365 天；读取与执行都按授权上限收紧。
	s.clampStoragePolicies(&p)
	return p
}

// clampStoragePolicies 按当前授权收紧留存天数，返回是否真的改了。
func (s *Server) clampStoragePolicies(p *storagePolicies) bool {
	onlineMax, offlineMax := s.Lic.RetentionLimits()
	before := *p
	if onlineMax > 0 && p.Online.Days > onlineMax {
		p.Online.Days = onlineMax
	}
	if offlineMax > 0 && p.Offline.Days > offlineMax {
		p.Offline.Days = offlineMax
	}
	return p.Online.Days != before.Online.Days || p.Offline.Days != before.Offline.Days
}

// persistClampedRetention 在授权变更后把超限的留存配置写回上限，
// 避免界面显示被夹紧、设置里却还是旧的大数。
func (s *Server) persistClampedRetention(ctx context.Context) {
	p := s.loadStoragePolicies(ctx)
	onlineMax, offlineMax := s.Lic.RetentionLimits()
	if onlineMax > 0 {
		_ = s.Store.SetSetting(ctx, "storage_online_days", map[string]interface{}{"v": p.Online.Days})
		_ = s.Store.SetSetting(ctx, "retention_days", map[string]interface{}{"v": p.Online.Days})
	}
	if offlineMax > 0 {
		_ = s.Store.SetSetting(ctx, "storage_offline_days", map[string]interface{}{"v": p.Offline.Days})
	}
}

func normalizeStoragePolicy(p storagePolicy, defaultDays int) (storagePolicy, bool) {
	p.Mode = strings.ToLower(strings.TrimSpace(p.Mode))
	if p.Mode == "" {
		p.Mode = "days"
	}
	if p.Mode != "days" && p.Mode != "percent" {
		return p, false
	}
	if p.Days < 1 {
		p.Days = defaultDays
	}
	if p.Days > 3650 {
		p.Days = 3650
	}
	if p.Pct < 1 {
		p.Pct = 80
	}
	if p.Pct > 99 {
		p.Pct = 99
	}
	return p, true
}

func (s *Server) handleStoragePoliciesGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := s.loadStoragePolicies(ctx)
	usage := map[string]interface{}{}
	if s.Logs != nil {
		if info, err := s.Logs.LogStorageInfo(ctx); err == nil {
			usage["online"] = info
		} else {
			usage["online"] = &store.LogStorageInfo{}
		}
	}
	files, bytes, rawBytes, rows, _ := s.Store.ArchiveSum(ctx)
	usage["offline"] = map[string]interface{}{
		"files": files, "bytes": bytes, "raw_bytes": rawBytes, "rows": rows,
	}
	pct, total := s.diskUsage()
	usage["disk_pct"] = pct
	usage["disk_total"] = total
	if s.Host != nil {
		usage["disk_mount"] = s.Host.Snapshot().DiskMount
	}
	backend := s.Backend
	if backend == "" {
		backend = "postgres"
	}
	onlineMax, offlineMax := s.Lic.RetentionLimits()
	ok(w, map[string]interface{}{
		"policies": p, "usage": usage,
		"preview": s.storagePreview(ctx, p, pct, total), "backend": backend,
		"retention_limits": map[string]int{"online_days": onlineMax, "offline_days": offlineMax},
	})
}

func (s *Server) handleStoragePoliciesPut(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Online  *storagePolicy `json:"online"`
		Offline *storagePolicy `json:"offline"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	ctx := r.Context()
	cur := s.loadStoragePolicies(ctx)
	onlineMax, offlineMax := s.Lic.RetentionLimits()
	if in.Online != nil {
		p, valid := normalizeStoragePolicy(*in.Online, cur.Online.Days)
		if !valid {
			fail(w, http.StatusBadRequest, "在线数据规则方式只能是 days 或 percent")
			return
		}
		if p.Mode == "days" && onlineMax > 0 && p.Days > onlineMax {
			fail(w, http.StatusForbidden, fmt.Sprintf("社区版在线数据最多保留 %d 天，请升级授权后再调高", onlineMax))
			return
		}
		_ = s.Store.SetSetting(ctx, "storage_online_enabled", map[string]interface{}{"v": p.Enabled})
		_ = s.Store.SetSetting(ctx, "storage_online_mode", map[string]interface{}{"v": p.Mode})
		_ = s.Store.SetSetting(ctx, "storage_online_days", map[string]interface{}{"v": p.Days})
		_ = s.Store.SetSetting(ctx, "storage_online_pct", map[string]interface{}{"v": p.Pct})
		// 与「存储管理」里在线数据的保留天数保持一致，避免两处配置互相打架。
		if p.Mode == "days" {
			_ = s.Store.SetSetting(ctx, "retention_days", map[string]interface{}{"v": p.Days})
		}
	}
	if in.Offline != nil {
		p, valid := normalizeStoragePolicy(*in.Offline, cur.Offline.Days)
		if !valid {
			fail(w, http.StatusBadRequest, "离线数据规则方式只能是 days 或 percent")
			return
		}
		if p.Mode == "days" && offlineMax > 0 && p.Days > offlineMax {
			fail(w, http.StatusForbidden, fmt.Sprintf("社区版离线数据最多保留 %d 天，请升级授权后再调高", offlineMax))
			return
		}
		_ = s.Store.SetSetting(ctx, "storage_offline_enabled", map[string]interface{}{"v": p.Enabled})
		_ = s.Store.SetSetting(ctx, "storage_offline_mode", map[string]interface{}{"v": p.Mode})
		_ = s.Store.SetSetting(ctx, "storage_offline_days", map[string]interface{}{"v": p.Days})
		_ = s.Store.SetSetting(ctx, "storage_offline_pct", map[string]interface{}{"v": p.Pct})
	}
	s.Store.Audit(ctx, currentUser(r).Username, "storage.policy.update", clientIP(r),
		map[string]interface{}{"online": in.Online, "offline": in.Offline})
	ok(w, map[string]interface{}{"policies": s.loadStoragePolicies(ctx), "message": "存储规则已保存"})
}

func (s *Server) handleStoragePoliciesApply(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	res := s.EnforceStoragePolicies(r.Context())
	s.Store.Audit(r.Context(), currentUser(r).Username, "storage.cleanup", clientIP(r), map[string]interface{}{
		"online_rows": res.OnlineRows, "offline_files": res.OfflineFiles, "offline_bytes": res.OfflineBytes,
	})
	ok(w, res)
}

func (s *Server) diskUsage() (float64, uint64) {
	if s.Host == nil {
		return 0, 0
	}
	st := s.Host.Snapshot()
	// 采样器把百分比四舍五入到一位小数，用量极小时会变成 0；
	// 阈值判断按字节重新计算，避免百分比规则误判。
	if st.DiskTotal > 0 {
		return float64(st.DiskUsed) / float64(st.DiskTotal) * 100, st.DiskTotal
	}
	return st.DiskPct, st.DiskTotal
}

// storagePreview 返回按当前规则下一次执行预计清理的规模，不改动任何数据。
func (s *Server) storagePreview(ctx context.Context, p storagePolicies, diskPct float64, diskTotal uint64) map[string]interface{} {
	out := map[string]interface{}{"online_rows": int64(0), "offline_files": 0, "offline_bytes": int64(0)}
	if p.Online.Enabled && s.Logs != nil && (p.Online.Mode == "days" || diskPct >= float64(p.Online.Pct)) {
		days := p.Online.Days
		if p.Online.Mode == "percent" {
			days = s.storagePressureDays(ctx, p.Online.Pct, diskPct, diskTotal)
		}
		arcOn, arcAfter, _ := s.archiveConfigCtx(ctx)
		if arcOn && arcAfter > days {
			days = arcAfter
		}
		n, _ := s.Logs.CountLogsBefore(ctx, time.Now().AddDate(0, 0, -days))
		out["online_rows"] = n
	}
	if p.Offline.Enabled {
		list, _ := s.Store.ArchiveListOldest(ctx, 500)
		victims := s.storageArchiveVictims(p.Offline, list, diskPct, diskTotal)
		var bytes int64
		for _, a := range victims {
			bytes += a.Bytes
		}
		out["offline_files"] = len(victims)
		out["offline_bytes"] = bytes
	}
	return out
}

// storageArchiveVictims 按离线规则挑选要清理的归档文件，始终保留最新一个。
func (s *Server) storageArchiveVictims(p storagePolicy, list []*store.Archive, diskPct float64, diskTotal uint64) []*store.Archive {
	out := []*store.Archive{}
	if len(list) <= 1 {
		return out
	}
	if p.Mode == "days" {
		cutoff := time.Now().AddDate(0, 0, -p.Days)
		for _, a := range list {
			day, err := time.ParseInLocation("2006-01-02", a.Day, time.Local)
			if err == nil && day.Before(cutoff) {
				out = append(out, a)
			}
		}
	} else if diskPct >= float64(p.Pct) {
		target := (diskPct - float64(p.Pct)) / 100 * float64(diskTotal)
		var acc float64
		for i, a := range list {
			if i == len(list)-1 {
				break // 最新一天不清，避免把离线数据全部删光
			}
			out = append(out, a)
			acc += float64(a.Bytes)
			if acc >= target {
				break
			}
		}
	}
	return out
}

// storagePressureDays 磁盘超阈值时估算要往前清多少天，按「每日平均占用」折算，单次最多 90 天。
func (s *Server) storagePressureDays(ctx context.Context, threshold int, diskPct float64, diskTotal uint64) int {
	days := 1
	if s.Logs == nil {
		return days
	}
	info, err := s.Logs.LogStorageInfo(ctx)
	if err != nil || info.Bytes <= 0 || info.Oldest == "" {
		return days
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", info.Oldest, time.Local)
	if err != nil {
		return days
	}
	age := int(time.Since(t).Hours()/24) + 1
	if age < 1 {
		return days
	}
	perDay := float64(info.Bytes) / float64(age)
	target := (diskPct - float64(threshold)) / 100 * float64(diskTotal)
	if perDay > 0 && target > 0 {
		days = int(math.Ceil(target / perDay))
	}
	if days < 1 {
		days = 1
	}
	if days > 90 {
		days = 90
	}
	return days
}

// EnforceStoragePolicies 执行一次在线与离线清理，供后台任务与手动触发共用。
func (s *Server) EnforceStoragePolicies(ctx context.Context) storageCleanupResult {
	res := storageCleanupResult{Notes: []string{}}
	p := s.loadStoragePolicies(ctx)
	diskPct, diskTotal := s.diskUsage()

	if p.Online.Enabled && s.Logs != nil {
		days := p.Online.Days
		if p.Online.Mode == "percent" {
			if diskPct < float64(p.Online.Pct) {
				res.Notes = append(res.Notes, fmt.Sprintf("在线数据：磁盘 %.1f%% 未达阈值 %d%%，未清理", diskPct, p.Online.Pct))
			} else {
				days = s.storagePressureDays(ctx, p.Online.Pct, diskPct, diskTotal)
			}
		}
		if p.Online.Mode == "days" || diskPct >= float64(p.Online.Pct) {
			// 归档开启时不能删掉尚未导出的日志。
			arcOn, arcAfter, _ := s.archiveConfigCtx(ctx)
			if arcOn && arcAfter > days {
				days = arcAfter
			}
			n, err := s.Logs.DeleteLogsBefore(ctx, time.Now().AddDate(0, 0, -days))
			if err != nil {
				res.Notes = append(res.Notes, fmt.Sprintf("在线数据清理失败：%v", err))
			} else {
				res.OnlineRows += n
			}
			if m, err := s.Store.PruneMetrics(ctx, p.Online.Days); err == nil && m > 0 {
				res.Notes = append(res.Notes, fmt.Sprintf("采样点清理 %d 行", m))
			}
		}
	}

	if p.Offline.Enabled {
		list, err := s.Store.ArchiveListOldest(ctx, 500)
		if err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("读取归档列表失败：%v", err))
		} else {
			for _, a := range s.storageArchiveVictims(p.Offline, list, diskPct, diskTotal) {
				if s.Arc != nil {
					if err := s.Arc.Remove(a.Path); err != nil {
						res.Notes = append(res.Notes, fmt.Sprintf("删除归档文件 %s 失败：%v", a.Day, err))
						continue
					}
				}
				if err := s.Store.ArchiveDelete(ctx, a.ID); err == nil {
					res.OfflineFiles++
					res.OfflineBytes += a.Bytes
				}
			}
		}
	}
	return res
}
