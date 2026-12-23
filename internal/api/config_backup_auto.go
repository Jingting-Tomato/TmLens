package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 配置备份的自动定时备份与本地快照。
// 备份文件存放在数据目录的 config-backups/ 下（权限 0700 / 文件 0600），
// 内容与「导出配置备份」完全一致（含用户、密钥等敏感配置，注意保管）。
// 自动备份按 每天/每周 + 时分 触发，只按保留份数清理自动备份，不动手动快照。

const (
	configBackupAutoKey      = "config_backup_auto"
	configBackupAutoStateKey = "config_backup_auto_state"
	configBackupDirName      = "config-backups"
)

type configAutoBackup struct {
	Enabled   bool   `json:"enabled"`
	Frequency string `json:"frequency"` // daily | weekly
	Weekday   int    `json:"weekday"`   // 1=周一 … 7=周日（weekly 生效）
	Hour      int    `json:"hour"`      // 0-23
	Minute    int    `json:"minute"`    // 0-59
	Keep      int    `json:"keep"`      // 自动备份保留最近 N 份
}

type configAutoBackupState struct {
	LastSlot  string `json:"last_slot,omitempty"` // 已处理过的计划时间点（成功或失败都记，避免失败后反复重试）
	LastRun   string `json:"last_run,omitempty"`
	LastFile  string `json:"last_file,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

type configBackupSnapshot struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"` // auto | manual
	CreatedAt string `json:"created_at"`
	Size      int64  `json:"size"`
	Tables    int    `json:"tables"`
	Rows      int    `json:"rows"`
}

var configBackupNameRe = regexp.MustCompile(`^config-backup-(auto|manual)-(\d{8}-\d{6})(?:-\d+)?\.json$`)

func defaultConfigAutoBackup() configAutoBackup {
	return configAutoBackup{Enabled: false, Frequency: "daily", Weekday: 1, Hour: 2, Minute: 0, Keep: 7}
}

func normalizeConfigAutoBackup(c configAutoBackup) (configAutoBackup, error) {
	freq := strings.ToLower(strings.TrimSpace(c.Frequency))
	switch freq {
	case "", "daily":
		freq = "daily"
	case "weekly":
	default:
		return c, fmt.Errorf("不支持的备份周期")
	}
	if c.Hour < 0 || c.Hour > 23 {
		return c, fmt.Errorf("备份时间小时需在 0-23 之间")
	}
	if c.Minute < 0 || c.Minute > 59 {
		return c, fmt.Errorf("备份时间分钟需在 0-59 之间")
	}
	if c.Weekday < 1 || c.Weekday > 7 {
		c.Weekday = 1
	}
	if c.Keep < 1 {
		c.Keep = 1
	}
	if c.Keep > 60 {
		c.Keep = 60
	}
	c.Frequency = freq
	return c, nil
}

func (s *Server) configBackupDir() string {
	base := strings.TrimSpace(s.DataDir)
	if base == "" {
		return ""
	}
	return filepath.Join(base, configBackupDirName)
}

func (s *Server) configAutoBackupFromStore(ctx context.Context) configAutoBackup {
	c := defaultConfigAutoBackup()
	raw, err := s.Store.GetSetting(ctx, configBackupAutoKey)
	if err != nil {
		return c
	}
	_ = json.Unmarshal(raw, &c)
	if c.Frequency != "weekly" {
		c.Frequency = "daily"
	}
	if c.Weekday < 1 || c.Weekday > 7 {
		c.Weekday = 1
	}
	if c.Keep < 1 {
		c.Keep = 7
	}
	if c.Keep > 60 {
		c.Keep = 60
	}
	if c.Hour < 0 || c.Hour > 23 {
		c.Hour = 2
	}
	if c.Minute < 0 || c.Minute > 59 {
		c.Minute = 0
	}
	return c
}

func (s *Server) configAutoBackupStateFromStore(ctx context.Context) configAutoBackupState {
	var st configAutoBackupState
	if raw, err := s.Store.GetSetting(ctx, configBackupAutoStateKey); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	return st
}

// goWeekday 把 1=周一…7=周日 换成 time.Weekday 比较用的序号（周一=1…周日=7）。
func isoWeekday(t time.Time) int {
	w := int(t.Weekday())
	if w == 0 {
		return 7
	}
	return w
}

// latestConfigBackupSlot 返回不晚于 now 的最近一个计划时间点。
func latestConfigBackupSlot(now time.Time, c configAutoBackup) time.Time {
	loc := now.Location()
	slot := time.Date(now.Year(), now.Month(), now.Day(), c.Hour, c.Minute, 0, 0, loc)
	if c.Frequency == "weekly" {
		wd := c.Weekday
		if wd < 1 || wd > 7 {
			wd = 1
		}
		diff := (isoWeekday(now) - wd + 7) % 7
		slot = slot.AddDate(0, 0, -diff)
		if slot.After(now) {
			slot = slot.AddDate(0, 0, -7)
		}
		return slot
	}
	if slot.After(now) {
		slot = slot.AddDate(0, 0, -1)
	}
	return slot
}

// nextConfigBackupSlot 返回严格晚于 now 的下一个计划时间点。
func nextConfigBackupSlot(now time.Time, c configAutoBackup) time.Time {
	loc := now.Location()
	slot := time.Date(now.Year(), now.Month(), now.Day(), c.Hour, c.Minute, 0, 0, loc)
	if c.Frequency == "weekly" {
		wd := c.Weekday
		if wd < 1 || wd > 7 {
			wd = 1
		}
		diff := (wd - isoWeekday(now) + 7) % 7
		slot = slot.AddDate(0, 0, diff)
		if !slot.After(now) {
			slot = slot.AddDate(0, 0, 7)
		}
		return slot
	}
	if !slot.After(now) {
		slot = slot.AddDate(0, 0, 1)
	}
	return slot
}

// createConfigBackupSnapshot 在本地数据目录生成一份配置备份快照。
func (s *Server) createConfigBackupSnapshot(ctx context.Context, kind string) (*configBackupSnapshot, error) {
	dir := s.configBackupDir()
	if dir == "" {
		return nil, fmt.Errorf("数据目录未配置，无法保存本地备份")
	}
	if kind != "auto" {
		kind = "manual"
	}
	s.cfgBackupMu.Lock()
	defer s.cfgBackupMu.Unlock()

	backup, err := s.buildConfigBackup(ctx)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建备份目录失败：%s", err.Error())
	}
	stamp := time.Now().Format("20060102-150405")
	name := fmt.Sprintf("config-backup-%s-%s.json", kind, stamp)
	for i := 1; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("config-backup-%s-%s-%d.json", kind, stamp, i)
	}
	body, err := json.MarshalIndent(backup, "", "  ")
	if err != nil {
		return nil, err
	}
	full := filepath.Join(dir, name)
	tmp := full + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("写入备份文件失败：%s", err.Error())
	}
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("保存备份文件失败：%s", err.Error())
	}
	rows, tables := countConfigBackupRows(backup)
	return &configBackupSnapshot{
		Name:      name,
		Kind:      kind,
		CreatedAt: backup.CreatedAt,
		Size:      int64(len(body)),
		Tables:    tables,
		Rows:      rows,
	}, nil
}

func countConfigBackupRows(f *configBackupFile) (rows, tables int) {
	for _, raw := range f.Tables {
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) != nil {
			continue
		}
		tables++
		rows += len(arr)
	}
	return
}

// listConfigBackupSnapshots 列出本地快照，按时间倒序。
func (s *Server) listConfigBackupSnapshots() []configBackupSnapshot {
	out := []configBackupSnapshot{}
	dir := s.configBackupDir()
	if dir == "" {
		return out
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		m := configBackupNameRe.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		full := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			continue
		}
		item := configBackupSnapshot{
			Name:   name,
			Kind:   m[1],
			Size:   info.Size(),
			Tables: 0,
			Rows:   0,
		}
		if t, err := time.ParseInLocation("20060102-150405", m[2], time.Local); err == nil {
			item.CreatedAt = t.Format(time.RFC3339)
		} else {
			item.CreatedAt = info.ModTime().Format(time.RFC3339)
		}
		// 单份配置备份通常很小，读取统计类目/条数便于界面展示。
		if body, err := os.ReadFile(full); err == nil {
			var f configBackupFile
			if json.Unmarshal(body, &f) == nil {
				item.Rows, item.Tables = countConfigBackupRows(&f)
				if f.CreatedAt != "" {
					item.CreatedAt = f.CreatedAt
				}
			}
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].Name > out[j].Name
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

// pruneAutoConfigBackups 只清理自动备份，保留最近 keep 份。
func (s *Server) pruneAutoConfigBackups(keep int) int {
	if keep < 1 {
		keep = 1
	}
	dir := s.configBackupDir()
	if dir == "" {
		return 0
	}
	n, removed := 0, 0
	for _, it := range s.listConfigBackupSnapshots() {
		if it.Kind != "auto" {
			continue
		}
		n++
		if n <= keep {
			continue
		}
		if err := os.Remove(filepath.Join(dir, it.Name)); err == nil {
			removed++
		}
	}
	return removed
}

// MaybeRunAutoConfigBackup 由后台定时器调用：判断是否需要执行自动备份。
func (s *Server) MaybeRunAutoConfigBackup(ctx context.Context) {
	s.cfgAutoMu.Lock()
	defer s.cfgAutoMu.Unlock()

	cfg := s.configAutoBackupFromStore(ctx)
	if !cfg.Enabled {
		return
	}
	now := time.Now()
	slot := latestConfigBackupSlot(now, cfg)
	st := s.configAutoBackupStateFromStore(ctx)
	if st.LastSlot != "" {
		if t, err := time.Parse(time.RFC3339, st.LastSlot); err == nil && !t.Before(slot) {
			return
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	snap, err := s.createConfigBackupSnapshot(runCtx, "auto")
	st.LastSlot = slot.Format(time.RFC3339)
	if err != nil {
		st.LastError = err.Error()
	} else {
		st.LastRun = time.Now().Format(time.RFC3339)
		st.LastFile = snap.Name
		st.LastError = ""
		s.pruneAutoConfigBackups(cfg.Keep)
	}
	_ = s.Store.SetSetting(ctx, configBackupAutoStateKey, st)
	if err != nil {
		s.Store.Audit(ctx, "system", "config_backup.auto", "", map[string]interface{}{
			"ok": false, "error": err.Error(), "slot": slot.Format(time.RFC3339),
		})
		return
	}
	s.Store.Audit(ctx, "system", "config_backup.auto", "", map[string]interface{}{
		"ok": true, "file": snap.Name, "size": snap.Size, "slot": slot.Format(time.RFC3339),
	})
}

func (s *Server) autoBackupResponse(ctx context.Context, cfg configAutoBackup) map[string]interface{} {
	st := s.configAutoBackupStateFromStore(ctx)
	next := ""
	if cfg.Enabled {
		next = nextConfigBackupSlot(time.Now(), cfg).Format(time.RFC3339)
	}
	return map[string]interface{}{
		"config":   cfg,
		"state":    st,
		"next_run": next,
		"dir":      "数据目录/" + configBackupDirName,
	}
}

// handleConfigAutoGet —— GET /api/config-backup/auto
func (s *Server) handleConfigAutoGet(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	cfg := s.configAutoBackupFromStore(r.Context())
	ok(w, s.autoBackupResponse(r.Context(), cfg))
}

// handleConfigAutoPut —— PUT /api/config-backup/auto
func (s *Server) handleConfigAutoPut(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in configAutoBackup
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cfg, err := normalizeConfigAutoBackup(in)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Store.SetSetting(r.Context(), configBackupAutoKey, cfg); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.pruneAutoConfigBackups(cfg.Keep)
	s.Store.Audit(r.Context(), currentUser(r).Username, "config_backup.auto_config", clientIP(r),
		map[string]interface{}{
			"enabled": cfg.Enabled, "frequency": cfg.Frequency, "weekday": cfg.Weekday,
			"hour": cfg.Hour, "minute": cfg.Minute, "keep": cfg.Keep,
		})
	ok(w, s.autoBackupResponse(r.Context(), cfg))
}

// handleConfigBackupSnapshots —— GET /api/config-backup/snapshots
func (s *Server) handleConfigBackupSnapshots(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	ok(w, map[string]interface{}{"items": s.listConfigBackupSnapshots()})
}

// handleConfigBackupSnapshotCreate —— POST /api/config-backup/snapshots
func (s *Server) handleConfigBackupSnapshotCreate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	item, err := s.createConfigBackupSnapshot(ctx, "manual")
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "config_backup.snapshot_create", clientIP(r),
		map[string]interface{}{"file": item.Name, "size": item.Size})
	ok(w, map[string]interface{}{"item": item, "message": "本地配置备份已生成"})
}

// configBackupSnapshotPath 校验文件名并返回绝对路径。
func (s *Server) configBackupSnapshotPath(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !configBackupNameRe.MatchString(name) {
		return "", fmt.Errorf("备份文件名不合法")
	}
	dir := s.configBackupDir()
	if dir == "" {
		return "", fmt.Errorf("数据目录未配置")
	}
	full := filepath.Join(dir, name)
	if _, err := os.Stat(full); err != nil {
		return "", fmt.Errorf("备份文件不存在")
	}
	return full, nil
}

// handleConfigBackupSnapshotDownload —— GET /api/config-backup/snapshots/{name}/download
func (s *Server) handleConfigBackupSnapshotDownload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	full, err := s.configBackupSnapshotPath(r.PathValue("name"))
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	body, err := os.ReadFile(full)
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取备份文件失败")
		return
	}
	name := filepath.Base(full)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// handleConfigBackupSnapshotRestore —— POST /api/config-backup/snapshots/{name}/restore
func (s *Server) handleConfigBackupSnapshotRestore(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	name := r.PathValue("name")
	full, err := s.configBackupSnapshotPath(name)
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	body, err := os.ReadFile(full)
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取备份文件失败")
		return
	}
	var in configBackupFile
	if err := json.Unmarshal(body, &in); err != nil {
		fail(w, http.StatusBadRequest, "备份文件格式错误")
		return
	}
	rows, code, err := s.importConfigBackup(r.Context(), &in)
	if err != nil {
		fail(w, code, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "config_backup.snapshot_restore", clientIP(r),
		map[string]interface{}{"file": name, "rows": rows})
	ok(w, map[string]interface{}{"rows": rows, "message": fmt.Sprintf("已从本地备份恢复 %d 条配置，建议刷新页面", rows)})
}

// handleConfigBackupSnapshotDelete —— DELETE /api/config-backup/snapshots/{name}
func (s *Server) handleConfigBackupSnapshotDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	name := r.PathValue("name")
	full, err := s.configBackupSnapshotPath(name)
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	if err := os.Remove(full); err != nil {
		fail(w, http.StatusInternalServerError, "删除备份文件失败")
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "config_backup.snapshot_delete", clientIP(r),
		map[string]interface{}{"file": name})
	ok(w, map[string]string{"message": "本地备份已删除"})
}

// removeConfigBackupFiles 恢复出厂设置时清空本地配置备份（含敏感配置）。
func (s *Server) removeConfigBackupFiles() int {
	dir := s.configBackupDir()
	if dir == "" {
		return 0
	}
	return removeDirChildren(dir, s.DataDir)
}
