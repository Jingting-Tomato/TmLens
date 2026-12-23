package api

import (
	"bufio"
	"compress/gzip"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/backup"
	"github.com/loglens/loglens/internal/store"
)

const backupConfigKey = "backup_target"

// requirePaid 远程备份是商业版能力：社区版（含未装/过期许可）一律拒绝。
func (s *Server) requirePaid(w http.ResponseWriter, r *http.Request) bool {
	if s.isCommunity() {
		fail(w, http.StatusForbidden, "远程备份需商业授权，社区版仅支持本地存储")
		return false
	}
	return true
}

// backupConfigFromStore 读取配置；密码用 ****** 占位返回给前端，保存时用原值。
func (s *Server) backupConfigFromStore(ctx context.Context) (backup.Config, error) {
	c := backup.Config{Type: backup.TypeNFS, Timeout: 15}
	raw, err := s.Store.GetSetting(ctx, backupConfigKey)
	if err != nil {
		return c, nil // 没配置过就给默认值
	}
	if jsonUnmarshal(raw, &c) != nil || strings.TrimSpace(c.Type) == "" {
		return backup.Config{Type: backup.TypeNFS, Timeout: 15}, nil
	}
	return c, nil
}

// handleBackupConfigGet 返回当前配置（密码打码）+ 版本门槛。
func (s *Server) handleBackupConfigGet(w http.ResponseWriter, r *http.Request) {
	c, _ := s.backupConfigFromStore(r.Context())
	hasPass := c.Password != ""
	if hasPass {
		c.Password = "******"
	}
	ok(w, map[string]interface{}{
		"config":  c,
		"allowed": !s.isCommunity(),
		"edition": s.Lic.Current().Edition,
		"types": []map[string]string{
			{"value": backup.TypeNFS, "label": "NFS 共享目录（服务器已挂载）"},
			{"value": backup.TypeFTP, "label": "FTP"},
			{"value": backup.TypeFTPS, "label": "FTPS（显式 TLS）"},
			{"value": backup.TypeSFTP, "label": "SFTP / SSH"},
		},
	})
}

// handleBackupConfigPut 保存配置；密码为 ****** 时保留原密码，避免前端误覆盖。
func (s *Server) handleBackupConfigPut(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") || !s.requirePaid(w, r) {
		return
	}
	var in backup.Config
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	in.Type = strings.ToLower(strings.TrimSpace(in.Type))
	switch in.Type {
	case backup.TypeNFS, backup.TypeFTP, backup.TypeFTPS, backup.TypeSFTP:
	default:
		fail(w, http.StatusBadRequest, "不支持的备份类型")
		return
	}
	in.Host = strings.TrimSpace(in.Host)
	in.User = strings.TrimSpace(in.User)
	in.Path = strings.TrimSpace(in.Path)
	if in.Type != backup.TypeNFS && in.Host == "" {
		fail(w, http.StatusBadRequest, "请填写主机地址")
		return
	}
	if in.Type == backup.TypeNFS && in.Path == "" {
		fail(w, http.StatusBadRequest, "请填写 NFS 挂载目录")
		return
	}
	if in.Password == "******" {
		old, _ := s.backupConfigFromStore(r.Context())
		in.Password = old.Password
	}
	if err := s.Store.SetSetting(r.Context(), backupConfigKey, in); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "backup.config", clientIP(r),
		map[string]interface{}{"type": in.Type, "host": in.Host})
	ok(w, map[string]string{"message": "备份配置已保存"})
}

// withRemote 打开一个远程句柄，执行 fn 后释放。
func (s *Server) withRemote(ctx context.Context, fn func(backup.Remote) error) error {
	c, err := s.backupConfigFromStore(ctx)
	if err != nil {
		return err
	}
	r, err := backup.New(ctx, c)
	if err != nil {
		return err
	}
	defer r.Close()
	return fn(r)
}

// handleBackupTest 测试连接是否可用（不落盘任何数据）。
func (s *Server) handleBackupTest(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") || !s.requirePaid(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	if err := s.withRemote(ctx, func(rm backup.Remote) error { return rm.Test(ctx) }); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	ok(w, map[string]string{"message": "连接成功"})
}

// backupTargetReady 是否已配置可用的备份目标（NFS 有目录 / 其他有主机）。
func (s *Server) backupTargetReady(ctx context.Context) bool {
	c, err := s.backupConfigFromStore(ctx)
	if err != nil {
		return false
	}
	if c.Type == backup.TypeNFS {
		return strings.TrimSpace(c.Path) != ""
	}
	return strings.TrimSpace(c.Host) != ""
}

// handleBackupFiles 列出远程备份文件；未配置目标时返回空列表而非报错。
func (s *Server) handleBackupFiles(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") || !s.requirePaid(w, r) {
		return
	}
	if !s.backupTargetReady(r.Context()) {
		ok(w, map[string]interface{}{"items": []backup.File{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var files []backup.File
	if err := s.withRemote(ctx, func(rm backup.Remote) error {
		f, err := rm.List(ctx)
		files = f
		return err
	}); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	ok(w, map[string]interface{}{"items": files})
}

// handleBackupUpload 把本地归档文件上传到远程；body: { id } 或 { all: true }。
func (s *Server) handleBackupUpload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") || !s.requirePaid(w, r) {
		return
	}
	var in struct {
		ID  int64 `json:"id"`
		All bool  `json:"all"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if s.Arc == nil {
		fail(w, http.StatusBadRequest, "归档目录未配置")
		return
	}
	var items []*store.Archive
	if in.All || in.ID <= 0 {
		list, err := s.Store.ArchiveList(r.Context(), 500)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, a := range list {
			if a.Status == "done" && a.Path != "" {
				items = append(items, a)
			}
		}
	} else {
		a, err := s.Store.ArchiveByID(r.Context(), in.ID)
		if err != nil || a.Status != "done" || a.Path == "" {
			fail(w, http.StatusNotFound, "归档文件不存在或未完成")
			return
		}
		items = append(items, a)
	}
	if len(items) == 0 {
		fail(w, http.StatusBadRequest, "没有可上传的归档文件")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	done, failed := 0, []string{}
	err := s.withRemote(ctx, func(rm backup.Remote) error {
		for _, a := range items {
			local := localName(s.Arc.Dir, a.Path)
			if fi, err := os.Stat(local); err != nil || fi.IsDir() {
				failed = append(failed, a.Day+": 本地文件不存在")
				continue
			}
			name := filepath.Base(strings.ReplaceAll(a.Path, "\\", "/"))
			if err := rm.Upload(ctx, local, name); err != nil {
				failed = append(failed, a.Day+": "+err.Error())
				continue
			}
			done++
		}
		return nil
	})
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "backup.upload", clientIP(r),
		map[string]interface{}{"done": done, "failed": len(failed)})
	ok(w, map[string]interface{}{"uploaded": done, "failed": failed})
}

// localName 把归档记录的相对路径还原成本地绝对路径，限制在归档目录内。
func localName(dir, rel string) string {
	clean := filepath.Clean("/" + strings.ReplaceAll(rel, "\\", "/"))
	return filepath.Join(dir, clean)
}

// handleBackupDownload 从远程下载恢复到本地归档目录，并登记到归档列表。
// body: { name } —— 远程文件名；下载后可在「归档文件」里下载/再次上传。
func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") || !s.requirePaid(w, r) {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		fail(w, http.StatusBadRequest, "请指定要恢复的文件")
		return
	}
	name := filepath.Base(strings.ReplaceAll(in.Name, "\\", "/"))
	if !strings.HasSuffix(name, ".csv.gz") || !strings.HasPrefix(name, "logs-") {
		fail(w, http.StatusBadRequest, "只能恢复 logs-*.csv.gz 归档文件")
		return
	}
	day := strings.TrimSuffix(strings.TrimPrefix(name, "logs-"), ".csv.gz")
	if _, err := time.Parse("2006-01-02", day); err != nil {
		fail(w, http.StatusBadRequest, "归档文件名日期格式不正确")
		return
	}
	if s.Arc == nil {
		fail(w, http.StatusBadRequest, "归档目录未配置")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	rel := "logs-" + day + ".csv.gz"
	local := localName(s.Arc.Dir, rel)
	err := s.withRemote(ctx, func(rm backup.Remote) error { return rm.Download(ctx, name, local) })
	if err != nil {
		fail(w, http.StatusBadGateway, "下载失败："+err.Error())
		return
	}
	fi, statErr := os.Stat(local)
	size := int64(0)
	if statErr == nil {
		size = fi.Size()
	}
	// 登记归档记录：已存在则标记为 done 并更新大小，供列表直接展示。
	rows := countArchiveRows(local)
	if err := s.Store.ArchiveRestore(r.Context(), day, size, 0, rows, rel); err != nil {
		fail(w, http.StatusInternalServerError, "文件已下载，但登记归档记录失败："+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "backup.restore", clientIP(r),
		map[string]interface{}{"name": name, "bytes": size})
	ok(w, map[string]interface{}{"message": "已恢复到本地归档", "day": day, "bytes": size})
}

// countArchiveRows 数一下 gzip CSV 的行数（减去表头），失败返回 0 不影响恢复。
// 归档体积可能很大，用流式扫描避免整文件入内存。
func countArchiveRows(file string) int64 {
	f, err := os.Open(file)
	if err != nil {
		return 0
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0
	}
	defer gz.Close()
	var rows int64
	s := bufio.NewScanner(gz)
	s.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for s.Scan() {
		rows++
	}
	if rows > 0 {
		rows-- // 去掉表头
	}
	if rows < 0 {
		rows = 0
	}
	return rows
}

// handleBackupDelete 删除远程备份文件。
func (s *Server) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") || !s.requirePaid(w, r) {
		return
	}
	name := r.PathValue("name")
	if strings.TrimSpace(name) == "" {
		fail(w, http.StatusBadRequest, "请指定文件名")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	if err := s.withRemote(ctx, func(rm backup.Remote) error { return rm.Remove(ctx, name) }); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "backup.delete", clientIP(r),
		map[string]interface{}{"name": name})
	ok(w, map[string]string{"message": "远程备份已删除"})
}

