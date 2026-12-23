package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// 数据管理：两个高风险操作都只给超级管理员，前端另有二次确认。
// 这里不提供「撤销」：清空前请在界面上明确提示不可恢复。

func (s *Server) handleDataClear(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	ctx := r.Context()
	info, _ := s.Logs.LogStorageInfo(ctx)
	logs := int64(0)
	if info != nil {
		logs = info.Rows
	}
	// 在线日志可能在 ClickHouse；先把在线库清干净，再清管理库里的日志/告警/事件。
	if err := s.Logs.TruncateAll(ctx); err != nil {
		fail(w, http.StatusInternalServerError, "清空在线日志失败: "+err.Error())
		return
	}
	n, err := s.Store.ClearBusinessData(ctx)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	removed := s.removeRuntimeFiles()
	s.Store.Audit(ctx, currentUser(r).Username, "data.clear", clientIP(r), map[string]interface{}{
		"online_logs": logs, "rows": n, "files": removed,
	})
	ok(w, map[string]interface{}{
		"message":     "已清空日志、告警、事件等运行数据",
		"online_logs": logs,
		"rows":        n,
		"files":       removed,
	})
}

func (s *Server) handleFactoryReset(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	ctx := r.Context()
	user := currentUser(r).Username
	info, _ := s.Logs.LogStorageInfo(ctx)
	logs := int64(0)
	if info != nil {
		logs = info.Rows
	}
	// 先清在线日志，再重置管理库；管理库重置会重建默认管理员、设置与内置规则。
	if err := s.Logs.TruncateAll(ctx); err != nil {
		fail(w, http.StatusInternalServerError, "清空在线日志失败: "+err.Error())
		return
	}
	if err := s.Store.ResetToFactory(ctx); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	files := s.removeRuntimeFiles()
	s.removeBrandFiles()
	bakFiles := s.removeConfigBackupFiles()
	if s.Lic != nil {
		_ = s.Lic.Clear()
	}
	// 自定义证书恢复为系统自签；HTTPS 端口保持不变，避免重置后连不上设备。
	certMsg := ""
	if out, err := sysops("access-https-reset"); err != nil {
		certMsg = fmt.Sprintf("证书恢复失败：%s", strings.TrimSpace(out))
	}
	s.Store.Audit(ctx, user, "data.factory_reset", clientIP(r), map[string]interface{}{
		"online_logs": logs, "files": files, "config_backups": bakFiles, "cert": certMsg,
	})
	// 内存里还缓存着旧规则/角色/解析库，重启后由初始化流程全部重建。
	_ = scheduleRestart()
	ok(w, map[string]interface{}{
		"message":     "恢复出厂设置完成，服务正在重启，请使用 admin / Admin@123. 重新登录（首次登录强制改密）",
		"online_logs": logs,
		"files":       files,
		"cert":        certMsg,
		"restart":     true,
	})
}

// removeRuntimeFiles 删除归档目录里的文件（保留目录本身）。只删已知目录下的内容，
// 不碰数据库、程序目录、系统配置或网络配置。
func (s *Server) removeRuntimeFiles() int {
	dir := ""
	if s.Arc != nil {
		dir = s.Arc.Dir
	}
	if dir == "" && s.DataDir != "" {
		dir = filepath.Join(s.DataDir, "archive")
	}
	return removeDirChildren(dir, s.DataDir)
}

func (s *Server) removeBrandFiles() {
	if s.DataDir == "" {
		return
	}
	_ = removeDirChildren(filepath.Join(s.DataDir, "brand"), s.DataDir)
}

func removeDirChildren(dir, parent string) int {
	dir = filepath.Clean(dir)
	if dir == "" || dir == "." || dir == string(filepath.Separator) {
		return 0
	}
	// 防误删：目标必须是数据目录下的子目录，不能是数据目录本身或它的父目录。
	if parent != "" {
		p := filepath.Clean(parent)
		if dir == p || !strings.HasPrefix(dir, p+string(filepath.Separator)) {
			return 0
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err == nil {
			n++
		}
	}
	return n
}

