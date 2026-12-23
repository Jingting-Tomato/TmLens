// Package archive 负责把过期日志按天导出为压缩文件并清出数据库，支持原样恢复。
//
// 按「天」切片：一天是一个天然的事务边界，失败只影响一天；文件名可读
// （logs-20261203.csv.zst），需要翻旧账时既可在页面点「恢复」导回库，
// 也可以解压出标准 CSV 用其它工具分析。
//
// 压缩用 zstd 最高级别，比原来的 gzip 默认级别小 20%~40%；压缩前原始字节数
// 单独记到库里，页面直接显示压缩比。
package archive

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/klauspost/compress/zstd"
	"github.com/loglens/loglens/internal/chstore"
	"github.com/loglens/loglens/internal/store"
)

type Manager struct {
	Store *store.Store     // 元数据（log_archives）始终在 PostgreSQL
	CH    *chstore.Store   // 非 nil 表示日志在 ClickHouse；nil 时回退 PostgreSQL 路径
	Dir   string           // 归档根目录，如 /data/loglens/archive
}

type Result struct {
	Day      string `json:"day"`
	Rows     int64  `json:"rows"`
	RawBytes int64  `json:"raw_bytes"` // 压缩前 CSV 字节数
	GzBytes  int64  `json:"gz_bytes"`  // 压缩后文件字节数（字段名沿用，兼容旧调用）
	Path     string `json:"path"`
	Deleted  int64  `json:"deleted"`
}

// columns 是 PostgreSQL 后端的导出列（无 summary 列），与 logs 表写入顺序一致。
const columns = `id, ts, host_id, hostname, source, category, severity, level, risk,
	facility, app, event, message, fields, raw`

// Run 把 cutoff 之前的日志按天导出，最多处理 maxDays 天。
// keepOnline=true 时只生成离线副本、保留在线日志（在线/离线共存）；
// false 时沿用旧行为：导出成功后从在线库删除。
func (m *Manager) Run(ctx context.Context, cutoff time.Time, maxDays int, keepOnline bool) ([]Result, error) {
	if m.Dir == "" {
		return nil, fmt.Errorf("未配置归档目录")
	}
	if maxDays <= 0 {
		maxDays = 30
	}
	out := []Result{}

	earliest, ok, err := m.earliestBefore(ctx, cutoff)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, nil
	}

	day := truncDay(earliest)
	done := 0
	for day.Before(cutoff) && done < maxDays {
		next := day.AddDate(0, 0, 1)
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		default:
		}

		rec, gerr := m.Store.ArchiveGet(ctx, day)
		if gerr == nil && rec.Status == "done" {
			// 已归档：保留在线时完全跳过；旧模式下补删上次中断留下的残留
			if !keepOnline {
				if n, derr := m.deleteRange(ctx, day, next); derr == nil && n > 0 {
					out = append(out, Result{Day: day.Format("2006-01-02"), Rows: rec.Rows,
						RawBytes: rec.RawBytes, GzBytes: rec.Bytes, Path: rec.Path, Deleted: n})
				}
			}
			day = next
			continue
		}
		if gerr != nil && !errors.Is(gerr, pgx.ErrNoRows) {
			return out, gerr
		}

		id, err := m.Store.ArchiveCreate(ctx, day)
		if err != nil {
			return out, err
		}
		res, err := m.exportDay(ctx, day, next)
		if err != nil {
			_ = m.Store.ArchiveFinish(ctx, id, 0, 0, 0, "", "failed", err.Error())
			return out, fmt.Errorf("归档 %s 失败: %w", day.Format("2006-01-02"), err)
		}
		if res.Rows == 0 {
			// 空切片：没有数据就不留空文件，直接删记录
			_ = m.Store.ArchiveDelete(ctx, id)
			day = next
			continue
		}
		if err := m.Store.ArchiveFinish(ctx, id, res.Rows, res.GzBytes, res.RawBytes,
			res.Path, "done", ""); err != nil {
			return out, err
		}
		if !keepOnline {
			deleted, derr := m.deleteRange(ctx, day, next)
			if derr != nil {
				// 文件已落盘，删除失败只影响下一轮重试，不算整批失败
				res.Deleted = 0
				out = append(out, res)
				return out, fmt.Errorf("归档文件已生成，但清理 %s 数据失败: %w", day.Format("2006-01-02"), derr)
			}
			res.Deleted = deleted
		}
		out = append(out, res)
		day = next
		done++
	}
	return out, nil
}

// RunDay 归档指定某一天（页面「每日在线数据」里直接点「归档」走这条路径）。
// 与 Run 的区别：不受归档阈值和保留天数限制，用户点哪天就处理哪天；
// keepOnline=true 时保留在线日志，只生成离线副本。
func (m *Manager) RunDay(ctx context.Context, dayStr string, keepOnline bool) (Result, error) {
	if m.Dir == "" {
		return Result{}, fmt.Errorf("未配置归档目录")
	}
	day, err := time.ParseInLocation("2006-01-02", dayStr, time.Local)
	if err != nil {
		return Result{}, fmt.Errorf("日期格式不正确: %s", dayStr)
	}
	next := day.AddDate(0, 0, 1)

	if rec, gerr := m.Store.ArchiveGet(ctx, day); gerr == nil && rec.Status == "done" {
		n := int64(0)
		var derr error
		if !keepOnline {
			n, derr = m.deleteRange(ctx, day, next)
		}
		return Result{Day: dayStr, Rows: rec.Rows, RawBytes: rec.RawBytes,
			GzBytes: rec.Bytes, Path: rec.Path, Deleted: n}, derr
	} else if gerr != nil && !errors.Is(gerr, pgx.ErrNoRows) {
		return Result{}, gerr
	}

	rows, err := m.countRange(ctx, day, next)
	if err != nil {
		return Result{}, err
	}
	if rows == 0 {
		return Result{}, fmt.Errorf("%s 没有在线日志可归档", dayStr)
	}

	id, err := m.Store.ArchiveCreate(ctx, day)
	if err != nil {
		return Result{}, err
	}
	res, err := m.exportDay(ctx, day, next)
	if err != nil {
		_ = m.Store.ArchiveFinish(ctx, id, 0, 0, 0, "", "failed", err.Error())
		return Result{}, err
	}
	if err := m.Store.ArchiveFinish(ctx, id, res.Rows, res.GzBytes, res.RawBytes,
		res.Path, "done", ""); err != nil {
		return Result{}, err
	}
	if !keepOnline {
		deleted, derr := m.deleteRange(ctx, day, next)
		if derr != nil {
			res.Deleted = 0
			return res, fmt.Errorf("归档文件已生成，但清理 %s 在线数据失败: %w", dayStr, derr)
		}
		res.Deleted = deleted
	}
	return res, nil
}

// countRange 统计某天在线日志条数，后端无关。
func (m *Manager) countRange(ctx context.Context, from, to time.Time) (int64, error) {
	if m.CH != nil {
		return m.CH.CountLogsRange(ctx, from, to)
	}
	return m.Store.LogsInRange(ctx, from, to)
}

func (m *Manager) earliestBefore(ctx context.Context, before time.Time) (time.Time, bool, error) {
	if m.CH != nil {
		return m.CH.EarliestLogBefore(ctx, before)
	}
	return m.Store.EarliestLog(ctx, before)
}

func (m *Manager) deleteRange(ctx context.Context, from, to time.Time) (int64, error) {
	if m.CH != nil {
		return m.CH.DeleteLogsRange(ctx, from, to)
	}
	return m.Store.DeleteLogsRange(ctx, from, to)
}

// countWriter 统计写入压缩器的原始 CSV 字节数。
type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (m *Manager) exportDay(ctx context.Context, from, to time.Time) (Result, error) {
	ext := ".csv.zst"
	if m.CH == nil {
		ext = ".csv.gz" // PostgreSQL 老路径保持旧格式
	}
	rel := filepath.Join(from.Format("2006"), from.Format("01"),
		fmt.Sprintf("logs-%s%s", from.Format("20060102"), ext))
	full := filepath.Join(m.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return Result{}, err
	}

	// 两段式：先流式导出原始 CSV（统计压缩前字节），再压成目标文件。
	// 这样系统 zstd CLI 能读文件跑 -19 高压缩；没有 CLI 时回退 Go 库。
	rawTmp := full + ".raw.tmp"
	raw, err := os.Create(rawTmp)
	if err != nil {
		return Result{}, err
	}
	cw := &countWriter{w: raw}
	var rows int64
	if m.CH != nil {
		rows, err = m.CH.ExportCSV(ctx, from, to, cw)
	} else {
		rows, err = m.exportDayPG(ctx, from, to, cw)
	}
	if cerr := raw.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if err != nil || rows == 0 {
		os.Remove(rawTmp)
		return Result{}, err
	}

	tmp := full + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		os.Remove(rawTmp)
		return Result{}, err
	}
	if m.CH != nil {
		err = compressZstd(ctx, rawTmp, out)
		if err != nil {
			// CLI 失败可能已写入半截数据：丢弃重来，用 Go 库回退
			out.Close()
			os.Remove(tmp)
			out, err = os.Create(tmp)
			if err == nil {
				err = compressZstdFallback(rawTmp, out)
			}
		}
	} else {
		err = compressGzip(rawTmp, out)
	}
	if cerr := out.Close(); cerr != nil && err == nil {
		err = cerr
	}
	os.Remove(rawTmp) // 原始 CSV 只是中间产物，压完即删
	if err != nil {
		os.Remove(tmp)
		return Result{}, err
	}
	if err := os.Rename(tmp, full); err != nil {
		os.Remove(tmp)
		return Result{}, err
	}
	var size int64
	if fi, err := os.Stat(full); err == nil {
		size = fi.Size()
	}
	return Result{Day: from.Format("2006-01-02"), Rows: rows,
		RawBytes: cw.n, GzBytes: size, Path: rel}, nil
}

// compressZstd 优先用系统 zstd -19（比 Go 库最高级别还小 ~25%），
// 机器上没装 zstd 或执行失败时回退到 Go 库，保证任何环境都能归档。
func compressZstd(ctx context.Context, src string, dst io.Writer) error {
	if cli, err := exec.LookPath("zstd"); err == nil {
		cmd := exec.CommandContext(ctx, cli, "-q", "-19", "--ultra", "-c", src)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		pipe, perr := cmd.StdoutPipe()
		if perr == nil {
			if serr := cmd.Start(); serr == nil {
				_, cerr := io.Copy(dst, pipe)
				wait := cmd.Wait()
				if cerr == nil && wait == nil {
					return nil
				}
			}
		}
		// CLI 失败：dst 可能已被写入部分数据，调用方会丢弃这个临时文件，
		// 这里返回后由 compressZstdFallback 重写一个全新的临时文件。
		return fmt.Errorf("系统 zstd 压缩失败: %s", strings.TrimSpace(stderr.String()))
	}
	return compressZstdFallback(src, dst)
}

func compressZstdFallback(src string, dst io.Writer) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	zw, err := zstd.NewWriter(dst,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithEncoderConcurrency(2))
	if err != nil {
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}

func compressGzip(src string, dst io.Writer) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	gw, err := gzip.NewWriterLevel(dst, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := io.Copy(gw, in); err != nil {
		gw.Close()
		return err
	}
	return gw.Close()
}

// exportDayPG 是 PostgreSQL 后端的流式导出（保留旧部署兼容）。
func (m *Manager) exportDayPG(ctx context.Context, from, to time.Time, w io.Writer) (int64, error) {
	conn, err := m.Store.Pool.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	sql := fmt.Sprintf(`COPY (SELECT %s FROM logs WHERE ts >= '%s' AND ts < '%s' ORDER BY ts)
		TO STDOUT WITH (FORMAT csv)`, columns,
		from.Format(time.RFC3339), to.Format(time.RFC3339))
	tag, err := conn.Conn().PgConn().CopyTo(ctx, w, sql)
	return tag.RowsAffected(), err
}

func truncDay(t time.Time) time.Time {
	y, m, d := t.In(time.Local).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// safePath 把库里记录的相对路径拼成绝对路径，并挡掉 ../ 之类的越界。
func (m *Manager) safePath(rel string) (string, error) {
	clean := filepath.Clean("/" + rel)
	full := filepath.Join(m.Dir, clean)
	if !strings.HasPrefix(full, filepath.Clean(m.Dir)+string(os.PathSeparator)) {
		return "", fmt.Errorf("非法路径")
	}
	return full, nil
}

// Open 打开归档文件供下载。
func (m *Manager) Open(rel string) (*os.File, error) {
	full, err := m.safePath(rel)
	if err != nil {
		return nil, err
	}
	return os.Open(full)
}

// Remove 删除归档文件（数据库记录由调用方处理）。
func (m *Manager) Remove(rel string) error {
	full, err := m.safePath(rel)
	if err != nil {
		return err
	}
	err = os.Remove(full)
	if err != nil && os.IsNotExist(err) {
		return nil
	}
	return err
}

// DiskUsage 统计归档目录占用（文件数 / 总字节）。
func (m *Manager) DiskUsage() (files int, bytes int64) {
	_ = filepath.Walk(m.Dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		files++
		bytes += info.Size()
		return nil
	})
	return
}

// Restore 把一个归档文件恢复回 ClickHouse：先把该天现有日志清掉，再导入，
// 因此重复点「恢复」是幂等的，不会产生重复日志。
func (m *Manager) Restore(ctx context.Context, a *store.Archive) (int64, error) {
	if m.CH == nil {
		return 0, fmt.Errorf("当前日志后端不支持归档恢复（仅 ClickHouse）")
	}
	from, err := time.ParseInLocation("2006-01-02", a.Day, time.Local)
	if err != nil {
		return 0, fmt.Errorf("归档日期格式不正确: %s", a.Day)
	}
	to := from.AddDate(0, 0, 1)
	f, err := m.Open(a.Path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	var r io.Reader
	switch {
	case strings.HasSuffix(a.Path, ".zst"):
		dec, derr := zstd.NewReader(f)
		if derr != nil {
			return 0, derr
		}
		defer dec.Close()
		r = dec
	case strings.HasSuffix(a.Path, ".gz"):
		gz, gerr := gzip.NewReader(f)
		if gerr != nil {
			return 0, gerr
		}
		defer gz.Close()
		r = gz
	default:
		return 0, fmt.Errorf("不支持的归档格式: %s", a.Path)
	}
	if _, err := m.CH.DeleteLogsRange(ctx, from, to); err != nil {
		return 0, fmt.Errorf("清理该天现有日志失败: %w", err)
	}
	return m.CH.ImportCSV(ctx, r)
}
