package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v3/host"

	"github.com/loglens/loglens/internal/store"
)

const maxUpgradeBytes = 600 << 20 // 单个安装包上限 600MB

func (s *Server) upgradeRoot() string { return filepath.Join(s.DataDir, "updates") }

func serverBinPath() string {
	if v := strings.TrimSpace(os.Getenv("LOGLENS_SERVER_BIN")); v != "" {
		return v
	}
	return "/opt/loglens/bin/loglens-server"
}

func agentReleaseDir() string {
	if v := strings.TrimSpace(os.Getenv("LOGLENS_RELEASE_DIR")); v != "" {
		return v
	}
	return "/opt/loglens/release"
}

// GET /api/upgrade —— 当前版本 + 安装包历史。
func (s *Server) handleUpgradeList(w http.ResponseWriter, r *http.Request) {
	pkgs, err := s.Store.ListUpgradePackages(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	bin := serverBinPath()
	st, statErr := os.Stat(bin)
	binSize := int64(0)
	binMtime := time.Time{}
	if statErr == nil {
		binSize, binMtime = st.Size(), st.ModTime()
	}
	// 系统版本/架构供版本更新页展示；运行时架构取实际编译目标，
	// 内核架构取宿主机 uname 结果（例如 x86_64），两者都能看到。
	osVersion := runtime.GOOS
	arch := runtime.GOARCH
	if hi, err := host.Info(); err == nil {
		if v := strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion); v != "" {
			osVersion = v
		}
		if hi.KernelArch != "" {
			arch = hi.KernelArch
		}
	}
	supportOK, supportMsg := s.Lic.SupportActive()
	sc := s.Lic.Current()
	ok(w, map[string]interface{}{
		"current_version": s.Version,
		"os_version":      osVersion,
		"arch":            arch,
		"build_arch":      runtime.GOOS + "/" + runtime.GOARCH,
		"binary_path":     bin,
		"binary_size":     binSize,
		"binary_mtime":    binMtime,
		"started_at":      s.StartedAt,
		"busy":            s.upgradeBusy.Load(),
		"packages":        pkgs,
		// 服务支持状态仅用于授权页展示；版本升级社区版也可自行应用
		"support": map[string]interface{}{
			"active": supportOK, "level": sc.SupportLevel,
			"until": sc.SupportUntil, "message": supportMsg,
		},
	})
}

// POST /api/upgrade/upload —— multipart 上传安装包（multipart/form-data，字段名 file）。
func (s *Server) handleUpgradeUpload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpgradeBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		fail(w, http.StatusBadRequest, "安装包解析失败或超过 600MB 上限")
		return
	}
	fh, hdr, err := r.FormFile("file")
	if err != nil {
		fail(w, http.StatusBadRequest, "请选择安装包文件（字段名 file）")
		return
	}
	defer fh.Close()

	// filepath.Ext("x.tar.gz") 只返回 .gz，必须按完整后缀判断。
	lowerName := strings.ToLower(filepath.Base(hdr.Filename))
	ext := ""
	switch {
	case strings.HasSuffix(lowerName, ".tar.gz"), strings.HasSuffix(lowerName, ".tgz"), strings.HasSuffix(lowerName, ".gz"):
		ext = ".tar.gz"
	case strings.HasSuffix(lowerName, ".zip"):
		ext = ".zip"
	default:
		fail(w, http.StatusBadRequest, "仅支持 .tar.gz / .tgz / .zip 格式的安装包")
		return
	}

	incoming := filepath.Join(s.upgradeRoot(), "incoming")
	if err := os.MkdirAll(incoming, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "创建上传目录失败: "+err.Error())
		return
	}
	tmp, err := os.CreateTemp(incoming, "upload-*"+ext)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), fh)
	_ = tmp.Close()
	if err != nil {
		fail(w, http.StatusBadRequest, "读取安装包失败: "+err.Error())
		return
	}
	if size == 0 {
		fail(w, http.StatusBadRequest, "安装包为空")
		return
	}

	meta, err := inspectUpgradePackage(tmpName)
	if err != nil {
		fail(w, http.StatusBadRequest, "无法识别安装包: "+err.Error())
		return
	}
	if !meta.HasServer && len(meta.Agents) == 0 {
		fail(w, http.StatusBadRequest, "安装包内没有 loglens-server，也没有 Agent 程序，无法用于升级")
		return
	}
	version := firstNonEmpty(meta.Version, r.FormValue("version"), "未标注版本")

	final := filepath.Join(incoming, fmt.Sprintf("pkg-%d-%s%s", time.Now().UnixNano(), safeFilePart(version), ext))
	if err := os.Rename(tmpName, final); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	p := &store.UpgradePackage{
		Version: version, Filename: filepath.Base(hdr.Filename), SizeBytes: size,
		SHA256: hex.EncodeToString(h.Sum(nil)), Changelog: meta.Changelog,
		FilePath: final, Status: "uploaded", UploadedBy: currentUser(r).Username,
	}
	created, err := s.Store.CreateUpgradePackage(r.Context(), p)
	if err != nil {
		os.Remove(final)
		fail(w, http.StatusInternalServerError, "保存升级记录失败: "+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "upgrade.upload", clientIP(r),
		map[string]interface{}{"version": version, "filename": p.Filename, "size": size})
	msg := "安装包已上传，可在列表中点击「应用更新」"
	if supportOK, _ := s.Lic.SupportActive(); !supportOK {
		msg = "安装包已上传暂存；当前没有在期服务支持，需续订后才能应用更新"
	}
	ok(w, map[string]interface{}{
		"message": msg, "package": created,
		"has_server": meta.HasServer, "agents": len(meta.Agents),
	})
}

// POST /api/upgrade/apply/{id} —— 应用安装包。
func (s *Server) handleUpgradeApply(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	// 社区版同样开放版本升级：上传后由管理员自行应用，升级前自动备份、支持回滚；
	// 服务支持仅影响远程协助、规则库与解析适配，不再阻断升级。
	if !s.upgradeBusy.CompareAndSwap(false, true) {
		fail(w, http.StatusConflict, "已有升级/回滚正在进行，请稍候")
		return
	}
	defer s.upgradeBusy.Store(false)

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusBadRequest, "无效的安装包 ID")
		return
	}
	p, err := s.Store.GetUpgradePackage(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "安装包记录不存在")
		return
	}
	if p.Status == "rolled_back" {
		fail(w, http.StatusBadRequest, "已回滚的版本不能再次应用")
		return
	}
	if _, err := os.Stat(p.FilePath); err != nil {
		fail(w, http.StatusBadRequest, "安装包文件已丢失，请重新上传")
		return
	}
	meta, err := inspectUpgradePackage(p.FilePath)
	if err != nil {
		fail(w, http.StatusBadRequest, "安装包校验失败: "+err.Error())
		return
	}
	if !meta.HasServer {
		fail(w, http.StatusBadRequest, "该安装包只有 Agent 程序，服务端升级需要包含 loglens-server")
		return
	}

	bin := serverBinPath()
	binDir := filepath.Dir(bin)
	ts := time.Now().Format("20060102-150405")

	// 1) 备份当前二进制（滚动保留最近 5 份）
	backupDir := filepath.Join(s.upgradeRoot(), "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "创建备份目录失败: "+err.Error())
		return
	}
	backup := filepath.Join(backupDir, fmt.Sprintf("loglens-server-%s-%s", safeFilePart(s.Version), ts))
	if err := copyFile(bin, backup); err != nil {
		fail(w, http.StatusInternalServerError, "备份当前版本失败（升级已中止）: "+err.Error())
		return
	}
	trimBackups(backupDir, 5)

	// 2) 解压到同目录的临时文件，rename 时才是原子替换
	candidate := filepath.Join(binDir, ".loglens-server.new-"+ts)
	if err := meta.extract("loglens-server", candidate); err != nil {
		os.Remove(candidate)
		fail(w, http.StatusBadRequest, "解包服务端程序失败（升级已中止）: "+err.Error())
		return
	}

	// 3) 先跑 -version 验证，避免把损坏/架构不符的二进制换上去
	out, err := exec.Command(candidate, "-version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "loglens-server") {
		os.Remove(candidate)
		fail(w, http.StatusBadRequest, "安装包里的服务端程序校验失败，已取消升级；当前版本未受影响")
		return
	}
	newVer := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "loglens-server "))

	// 4) 原子替换服务端二进制
	if err := os.Rename(candidate, bin); err != nil {
		os.Remove(candidate)
		fail(w, http.StatusInternalServerError, "替换服务端程序失败: "+err.Error())
		return
	}
	_ = os.Chmod(bin, 0o755)

	// 5) 包内带了 Agent 程序就一并更新下载目录
	agentsUpdated := []string{}
	for _, entry := range meta.Agents {
		name := path.Base(entry)
		tmp := filepath.Join(agentReleaseDir(), ".new-"+ts+"-"+name)
		if err := meta.extract(entry, tmp); err != nil {
			continue
		}
		if err := os.Rename(tmp, filepath.Join(agentReleaseDir(), name)); err == nil {
			agentsUpdated = append(agentsUpdated, name)
		}
	}

	// 6) 记录、审计、重启（重启由 systemd 自动拉起新二进制）
	_ = s.Store.MarkUpgradeApplied(r.Context(), id, backup)
	s.Store.Audit(r.Context(), currentUser(r).Username, "upgrade.apply", clientIP(r),
		map[string]interface{}{"version": p.Version, "detected": newVer, "backup": backup})
	s.scheduleRestart("升级到 " + newVer)

	ok(w, map[string]interface{}{
		"message": "升级包已应用，服务正在重启，请稍后刷新页面",
		"from": s.Version, "to": newVer, "restarting": true,
		"agents_updated": agentsUpdated,
	})
}

// POST /api/upgrade/rollback —— 回滚到最近一次升级前的版本。
func (s *Server) handleUpgradeRollback(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if !s.upgradeBusy.CompareAndSwap(false, true) {
		fail(w, http.StatusConflict, "已有升级/回滚正在进行，请稍候")
		return
	}
	defer s.upgradeBusy.Store(false)

	p, err := s.Store.LatestAppliedUpgrade(r.Context())
	if err != nil || p.BackupPath == "" {
		fail(w, http.StatusNotFound, "没有可回滚的版本")
		return
	}
	if _, err := os.Stat(p.BackupPath); err != nil {
		fail(w, http.StatusNotFound, "该版本的备份文件已丢失，无法回滚")
		return
	}
	bin := serverBinPath()
	ts := time.Now().Format("20060102-150405")
	candidate := bin + ".rollback-" + ts
	if err := copyFile(p.BackupPath, candidate); err != nil {
		fail(w, http.StatusInternalServerError, "读取备份失败: "+err.Error())
		return
	}
	_ = os.Chmod(candidate, 0o755)
	out, err := exec.Command(candidate, "-version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "loglens-server") {
		os.Remove(candidate)
		fail(w, http.StatusBadRequest, "备份文件校验失败，已取消回滚")
		return
	}
	if err := os.Rename(candidate, bin); err != nil {
		os.Remove(candidate)
		fail(w, http.StatusInternalServerError, "替换服务端程序失败: "+err.Error())
		return
	}
	_ = s.Store.MarkUpgradeRolledBack(r.Context(), p.ID)
	s.Store.Audit(r.Context(), currentUser(r).Username, "upgrade.rollback", clientIP(r),
		map[string]interface{}{"version": p.Version, "backup": p.BackupPath})
	s.scheduleRestart("回滚到 " + p.Version)

	ok(w, map[string]interface{}{
		"message": "已回滚，服务正在重启，请稍后刷新页面",
		"to": p.Version, "restarting": true,
	})
}

// DELETE /api/upgrade/packages/{id} —— 删除尚未应用的上传包。
func (s *Server) handleUpgradeDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusBadRequest, "无效的安装包 ID")
		return
	}
	p, err := s.Store.GetUpgradePackage(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "安装包记录不存在")
		return
	}
	if p.Status != "uploaded" {
		fail(w, http.StatusBadRequest, "已应用或已回滚的记录不能删除（保留用于审计追溯）")
		return
	}
	_ = os.Remove(p.FilePath)
	_ = s.Store.DeleteUpgradePackage(r.Context(), id)
	s.Store.Audit(r.Context(), currentUser(r).Username, "upgrade.delete", clientIP(r),
		map[string]interface{}{"version": p.Version, "filename": p.Filename})
	ok(w, map[string]interface{}{"message": "安装包已删除"})
}

// scheduleRestart 延迟给自身发 SIGTERM：先让 HTTP 响应写完，
// systemd 的 Restart=always 会用新二进制自动拉起服务。
func (s *Server) scheduleRestart(reason string) {
	log.Printf("[upgrade] %s，1.5 秒后重启进程（由 systemd 自动拉起）", reason)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		if p, err := os.FindProcess(os.Getpid()); err == nil {
			_ = p.Signal(syscall.SIGTERM)
		}
	}()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		out.Close()
		if !ok {
			os.Remove(dst + ".part")
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Chmod(0o755); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(dst+".part", dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func trimBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	files := []os.FileInfo{}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && !fi.IsDir() {
			files = append(files, fi)
		}
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	for _, f := range files[keep:] {
		_ = os.Remove(filepath.Join(dir, f.Name()))
	}
}
