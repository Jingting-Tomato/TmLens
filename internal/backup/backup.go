// Package backup 实现日志归档文件的远程备份：NFS（服务器已挂载的本地目录）、
// FTP、SFTP 三种方式统一成同一套「测试 / 列出 / 上传 / 下载 / 删除」接口。
//
// 社区版不提供远程备份：闸门在 API 层（requirePaid）统一拦截，前端也隐藏入口。
// 连接参数保存在 settings 表（backup_target），密码不回显给前端。
package backup

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jlaffaye/ftp"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Type 支持的远程备份类型。
const (
	TypeNFS  = "nfs"  // 服务器已挂载的 NFS 共享，按本地目录读写
	TypeFTP  = "ftp"  // 明文 FTP
	TypeSFTP = "sftp" // SSH 文件传输
	TypeFTPS = "ftps" // FTP over TLS（显式 TLS）
)

// Config 是保存在 settings 表里的备份目标配置。
type Config struct {
	Type     string `json:"type"`     // nfs | ftp | sftp | ftps
	Host     string `json:"host"`     // FTP/SFTP 主机
	Port     int    `json:"port"`     // 端口，0 表示用协议默认
	User     string `json:"user"`
	Password string `json:"password"` // 保存时不回显，前端拿到的是 ******
	Path     string `json:"path"`     // 远程目录 / NFS 挂载目录
	Timeout  int    `json:"timeout"`  // 秒，0 表示 15
}

// File 是远程备份列表里的一条。
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Time string `json:"time,omitempty"`
}

// Remote 是三种备份方式共用的最小接口。
type Remote interface {
	Test(ctx context.Context) error
	List(ctx context.Context) ([]File, error)
	Upload(ctx context.Context, localPath, remoteName string) error
	Download(ctx context.Context, remoteName, localPath string) error
	Remove(ctx context.Context, remoteName string) error
	Close() error
}

// New 按配置创建远程句柄；调用方用完必须 Close。
func New(ctx context.Context, c Config) (Remote, error) {
	switch strings.ToLower(c.Type) {
	case TypeNFS:
		return newNFS(c)
	case TypeFTP:
		return newFTP(c, false)
	case TypeFTPS:
		return newFTP(c, true)
	case TypeSFTP:
		return newSFTP(c)
	default:
		return nil, fmt.Errorf("不支持的备份类型：%s", c.Type)
	}
}

func timeoutOf(c Config) time.Duration {
	if c.Timeout > 0 && c.Timeout <= 300 {
		return time.Duration(c.Timeout) * time.Second
	}
	return 15 * time.Second
}

// safeName 只允许归档文件名这种简单 basename，杜绝路径穿越。
func safeName(name string) (string, error) {
	n := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "\x00") ||
		strings.HasPrefix(n, "/") || strings.Contains(n, "..") {
		return "", fmt.Errorf("非法文件名")
	}
	return n, nil
}

// joinRemote 把文件名拼到配置的远程目录下。
func joinRemote(dir, name string) (string, error) {
	n, err := safeName(name)
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return n, nil
	}
	return strings.TrimRight(dir, "/") + "/" + n, nil
}

// ---------- NFS：服务器的本地挂载目录 ----------

type nfsRemote struct{ dir string }

func newNFS(c Config) (Remote, error) {
	dir := strings.TrimSpace(c.Path)
	if dir == "" {
		return nil, fmt.Errorf("请填写 NFS 挂载目录")
	}
	st, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("无法访问挂载目录 %s：%v", dir, err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("挂载路径不是目录：%s", dir)
	}
	return &nfsRemote{dir: dir}, nil
}

func (r *nfsRemote) Test(ctx context.Context) error {
	f, err := os.CreateTemp(r.dir, ".ll-test-*")
	if err != nil {
		return fmt.Errorf("挂载目录不可写：%v", err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func (r *nfsRemote) full(name string) (string, error) {
	n, err := safeName(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.dir, n), nil
}

func (r *nfsRemote) List(ctx context.Context) ([]File, error) {
	ents, err := os.ReadDir(r.dir)
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".ll-") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, File{Name: e.Name(), Size: fi.Size(), Time: fi.ModTime().Format("2006-01-02 15:04:05")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (r *nfsRemote) Upload(ctx context.Context, localPath, remoteName string) error {
	full, err := r.full(remoteName)
	if err != nil {
		return err
	}
	return copyFile(localPath, full)
}

func (r *nfsRemote) Download(ctx context.Context, remoteName, localPath string) error {
	full, err := r.full(remoteName)
	if err != nil {
		return err
	}
	return copyFile(full, localPath)
}

func (r *nfsRemote) Remove(ctx context.Context, remoteName string) error {
	full, err := r.full(remoteName)
	if err != nil {
		return err
	}
	err = os.Remove(full)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (r *nfsRemote) Close() error { return nil }

// copyFile 流式复制，原子落盘避免下载到一半被读走。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".ll-partial"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// ---------- FTP / FTPS ----------

type ftpRemote struct {
	c   *ftp.ServerConn
	dir string
}

func newFTP(c Config, tlsMode bool) (Remote, error) {
	port := c.Port
	if port == 0 {
		port = 21
	}
	addr := net.JoinHostPort(c.Host, fmt.Sprintf("%d", port))
	opts := []ftp.DialOption{ftp.DialWithTimeout(timeoutOf(c)), ftp.DialWithContext(context.Background())}
	if tlsMode {
		opts = append(opts, ftp.DialWithExplicitTLS(&tls.Config{InsecureSkipVerify: true, ServerName: c.Host}))
	}
	conn, err := ftp.Dial(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("连接 FTP 服务器失败：%v", err)
	}
	if err := conn.Login(c.User, c.Password); err != nil {
		_ = conn.Quit()
		return nil, fmt.Errorf("FTP 登录失败：%v", err)
	}
	return &ftpRemote{c: conn, dir: strings.TrimRight(strings.TrimSpace(c.Path), "/")}, nil
}

func (r *ftpRemote) Test(ctx context.Context) error {
	if r.dir == "" {
		_, err := r.c.List(".")
		return err
	}
	if err := r.c.MakeDir(r.dir); err != nil {
		// 目录已存在时 MakeDir 会报错，用 List 再确认一次
		if _, lerr := r.c.List(r.dir); lerr != nil {
			return fmt.Errorf("无法访问备份目录：%v", err)
		}
	}
	return nil
}

func (r *ftpRemote) List(ctx context.Context) ([]File, error) {
	dir := r.dir
	if dir == "" {
		dir = "."
	}
	ents, err := r.c.List(dir)
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range ents {
		if e.Type == ftp.EntryTypeFolder || strings.HasPrefix(e.Name, ".ll-") {
			continue
		}
		out = append(out, File{Name: e.Name, Size: int64(e.Size), Time: e.Time.Format("2006-01-02 15:04:05")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (r *ftpRemote) Upload(ctx context.Context, localPath, remoteName string) error {
	full, err := joinRemote(r.dir, remoteName)
	if err != nil {
		return err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	return r.c.Stor(full, f)
}

func (r *ftpRemote) Download(ctx context.Context, remoteName, localPath string) error {
	full, err := joinRemote(r.dir, remoteName)
	if err != nil {
		return err
	}
	resp, err := r.c.Retr(full)
	if err != nil {
		return err
	}
	defer resp.Close()
	out, err := os.OpenFile(localPath+".ll-partial", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, resp); err != nil {
		_ = out.Close()
		_ = os.Remove(localPath + ".ll-partial")
		return err
	}
	if err = out.Close(); err != nil {
		_ = os.Remove(localPath + ".ll-partial")
		return err
	}
	return os.Rename(localPath+".ll-partial", localPath)
}

func (r *ftpRemote) Remove(ctx context.Context, remoteName string) error {
	full, err := joinRemote(r.dir, remoteName)
	if err != nil {
		return err
	}
	return r.c.Delete(full)
}

func (r *ftpRemote) Close() error { return r.c.Quit() }

// ---------- SFTP ----------

type sftpRemote struct {
	c   *sftp.Client
	dir string
}

func newSFTP(c Config) (Remote, error) {
	port := c.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(c.Host, fmt.Sprintf("%d", port))
	signer := ssh.Password(c.Password)
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            c.User,
		Auth:            []ssh.AuthMethod{signer},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         timeoutOf(c),
	})
	if err != nil {
		return nil, fmt.Errorf("连接 SSH 服务器失败：%v", err)
	}
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("开启 SFTP 失败：%v", err)
	}
	dir := strings.TrimRight(strings.TrimSpace(c.Path), "/")
	if dir != "" {
		if err := sftpClient.MkdirAll(dir); err != nil {
			_ = sftpClient.Close()
			_ = client.Close()
			return nil, fmt.Errorf("无法访问备份目录：%v", err)
		}
	}
	return &sftpRemote{c: sftpClient, dir: dir}, nil
}

func (r *sftpRemote) Test(ctx context.Context) error {
	dir := r.dir
	if dir == "" {
		dir = "."
	}
	_, err := r.c.ReadDir(dir)
	return err
}

func (r *sftpRemote) List(ctx context.Context) ([]File, error) {
	dir := r.dir
	if dir == "" {
		dir = "."
	}
	ents, err := r.c.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".ll-") {
			continue
		}
		out = append(out, File{Name: e.Name(), Size: e.Size(), Time: e.ModTime().Format("2006-01-02 15:04:05")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (r *sftpRemote) Upload(ctx context.Context, localPath, remoteName string) error {
	full, err := joinRemote(r.dir, remoteName)
	if err != nil {
		return err
	}
	in, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := r.c.Create(full)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func (r *sftpRemote) Download(ctx context.Context, remoteName, localPath string) error {
	full, err := joinRemote(r.dir, remoteName)
	if err != nil {
		return err
	}
	in, err := r.c.Open(full)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(localPath+".ll-partial", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(localPath + ".ll-partial")
		return err
	}
	if err = out.Close(); err != nil {
		_ = os.Remove(localPath + ".ll-partial")
		return err
	}
	return os.Rename(localPath+".ll-partial", localPath)
}

func (r *sftpRemote) Remove(ctx context.Context, remoteName string) error {
	full, err := joinRemote(r.dir, remoteName)
	if err != nil {
		return err
	}
	return r.c.Remove(full)
}

func (r *sftpRemote) Close() error { return r.c.Close() }
