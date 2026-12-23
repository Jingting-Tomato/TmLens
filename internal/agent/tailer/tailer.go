package tailer

import (
	"bufio"
	"context"
	"io"
	"log"
	"os"
	"time"
)

// Line 是上报给服务端的一行原始日志。
type Line struct {
	Source string  `json:"source"`
	Line   string  `json:"line"`
	TS     float64 `json:"ts"`
}

// Tailer 以轮询方式跟踪单个日志文件，兼容 Windows / macOS，
// 不依赖 inotify，日志轮转（文件变小或重建）时自动从头读取。
type Tailer struct {
	Path   string
	Out    chan<- Line
	offset int64
	file   *os.File
}

func New(path string, out chan<- Line) *Tailer {
	return &Tailer{Path: path, Out: out}
}

func (t *Tailer) Run(ctx context.Context) {
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	defer func() {
		if t.file != nil {
			t.file.Close()
		}
	}()
	// 启动时从文件尾部开始，避免一次性灌入历史日志（脚本可通过 LOGLENS_TAIL_FROM_HEAD 改为从头读）
	fromHead := os.Getenv("LOGLENS_TAIL_FROM_HEAD") != ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.poll(fromHead)
			fromHead = false
		}
	}
}

func (t *Tailer) poll(fromHead bool) {
	fi, err := os.Stat(t.Path)
	if err != nil {
		if t.file != nil {
			t.file.Close()
			t.file = nil
			t.offset = 0
		}
		return
	}
	if t.file == nil {
		f, err := os.Open(t.Path)
		if err != nil {
			return
		}
		t.file = f
		if fromHead {
			t.offset = 0
		} else {
			t.offset = fi.Size()
		}
	}
	// 轮转检测：文件变小说明被截断或换新文件
	if fi.Size() < t.offset {
		t.file.Close()
		t.file = nil
		t.offset = 0
		return
	}
	if fi.Size() == t.offset {
		return
	}
	if _, err := t.file.Seek(t.offset, io.SeekStart); err != nil {
		t.file.Close()
		t.file = nil
		return
	}
	reader := bufio.NewReaderSize(t.file, 64*1024)
	now := float64(time.Now().UnixNano()) / 1e9
	for {
		b, err := reader.ReadBytes('\n')
		if len(b) > 0 {
			t.offset += int64(len(b))
			// 只处理完整行，避免把写了一半的日志当成一条
			if b[len(b)-1] == '\n' {
				t.emit(string(b), now)
			} else {
				t.offset -= int64(len(b))
				break
			}
		}
		if err != nil {
			break
		}
	}
	// 不再按文件大小重置 offset：os.File.Seek 的 offset 是 int64，天然支持大文件，
	// 之前「超过 512MB 就归零重开」会让 syslog 这类持续增长的日志反复回到末尾重新计数，
	// 叠加非阻塞 channel 满即丢弃，导致新日志被跳过、日志断流。轮转靠上面的 fi.Size() < offset 判定即可。
}

func (t *Tailer) emit(line string, ts float64) {
	select {
	case t.Out <- Line{Source: t.Path, Line: line, TS: ts}:
	default:
		log.Printf("[tailer] 缓冲已满，丢弃 %s 的一行日志", t.Path)
	}
}
