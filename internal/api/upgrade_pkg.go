package api

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// upgradePkg 是上传安装包的元数据。包结构（tar.gz / zip）：
//
//	loglens-server          必需：新版服务端二进制（前端已 embed 在内）
//	VERSION / version.txt   可选：版本号文本
//	manifest.json           可选：version / changelog / released_at
//	CHANGELOG.md            可选：更新说明
//	release/loglens-agent-* 可选：新版 Agent 程序，应用时一并替换
type upgradePkg struct {
	Version   string
	Changelog string
	HasServer bool
	Agents    []string
	path      string
	kind      string // "tgz" | "zip"
}

var versionRe = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:[-.][0-9A-Za-z]+)*)`)

// inspectUpgradePackage 只读取包内元数据，不做任何解压落盘。
func inspectUpgradePackage(file string) (*upgradePkg, error) {
	p := &upgradePkg{path: file}
	switch strings.ToLower(filepath.Ext(file)) {
	case ".zip":
		p.kind = "zip"
	default:
		p.kind = "tgz" // .tar.gz / .tgz / 上传时的临时后缀都按 tar.gz 处理
	}
	var manifest struct {
		Version   string `json:"version"`
		Changelog string `json:"changelog"`
		Notes     string `json:"notes"`
	}
	versionTxt := ""
	changelogTxt := ""

	err := p.forEach(func(name string, open func() (io.ReadCloser, error), _ int64) error {
		base := path.Base(name)
		switch {
		case base == "loglens-server" && !strings.HasPrefix(name, "release/"):
			p.HasServer = true
		case strings.HasPrefix(name, "release/") && strings.HasPrefix(base, "loglens-agent"):
			p.Agents = append(p.Agents, name)
		case base == "VERSION" || base == "version.txt":
			versionTxt = readSmall(open)
		case base == "manifest.json":
			if raw := readSmall(open); raw != "" {
				_ = json.Unmarshal([]byte(raw), &manifest)
			}
		case strings.EqualFold(base, "CHANGELOG.md") || base == "CHANGELOG":
			changelogTxt = readSmall(open)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	p.Version = firstNonEmpty(manifest.Version, versionTxt, versionRe.FindString(filepath.Base(file)))
	p.Changelog = strings.TrimSpace(firstNonEmpty(manifest.Changelog, manifest.Notes, changelogTxt))
	if len(p.Changelog) > 2000 {
		p.Changelog = p.Changelog[:2000] + "…"
	}
	return p, nil
}

// extract 把包内指定条目解压到 dest（调用方负责后续校验与原子替换）。
func (p *upgradePkg) extract(entry, dest string) error {
	want := normalizeEntry(entry)
	tmp := dest + ".part"
	os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		out.Close()
		if !ok {
			os.Remove(tmp)
		}
	}()

	found := false
	err = p.forEach(func(name string, open func() (io.ReadCloser, error), _ int64) error {
		if normalizeEntry(name) != want {
			return nil
		}
		rc, err := open()
		if err != nil {
			return err
		}
		defer rc.Close()
		if _, err := io.Copy(out, rc); err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("安装包内找不到 %s", entry)
	}
	if err := out.Chmod(0o755); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	ok = true
	return nil
}

// forEach 遍历包内条目。open 必须在使用完 ReadCloser 后关闭。
// 目录穿越条目直接跳过，避免恶意包写入系统任意路径。
func (p *upgradePkg) forEach(fn func(name string, open func() (io.ReadCloser, error), size int64) error) error {
	if p.kind == "zip" {
		zr, err := zip.OpenReader(p.path)
		if err != nil {
			return fmt.Errorf("打开 zip 安装包失败: %w", err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			name := normalizeEntry(f.Name)
			if name == "" {
				continue
			}
			entry := f
			if err := fn(name, func() (io.ReadCloser, error) { return entry.Open() }, int64(entry.UncompressedSize64)); err != nil {
				return err
			}
		}
		return nil
	}

	f, err := os.Open(p.path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 安装包失败: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := normalizeEntry(h.Name)
		if name == "" || h.Typeflag != tar.TypeReg {
			continue
		}
		buf, err := io.ReadAll(io.LimitReader(tr, 1<<30))
		if err != nil {
			return err
		}
		if err := fn(name, func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(string(buf))), nil
		}, h.Size); err != nil {
			return err
		}
	}
}

// readSmall 读取元数据文本（最多 64KB，避免超大文件拖慢请求）。
func readSmall(open func() (io.ReadCloser, error)) string {
	rc, err := open()
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 64<<10))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func normalizeEntry(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "./")
	c := path.Clean(name)
	if c == "." || strings.HasPrefix(c, "/") || c == ".." || strings.HasPrefix(c, "../") ||
		(len(c) > 1 && c[1] == ':') {
		return ""
	}
	return c
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// safeFilePart 把版本号处理成可安全用于文件名的片段。
func safeFilePart(s string) string {
	re := regexp.MustCompile(`[^0-9A-Za-z._-]+`)
	s = re.ReplaceAllString(s, "-")
	if len(s) > 48 {
		s = s[:48]
	}
	if s == "" {
		s = "unknown"
	}
	return s
}
