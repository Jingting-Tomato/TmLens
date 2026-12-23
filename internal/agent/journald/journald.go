package journald

import (
	"bufio"
	"context"
	"log"
	"os/exec"
	"runtime"
	"strings"

	"github.com/loglens/loglens/internal/agent/tailer"
)

// Stream 通过 journalctl 实时读取 systemd 日志（仅 Linux）。units 为空表示全部。
func Stream(ctx context.Context, out chan<- tailer.Line, units []string) {
	if runtime.GOOS != "linux" {
		return
	}
	if _, err := exec.LookPath("journalctl"); err != nil {
		log.Printf("[journald] 未找到 journalctl，跳过系统 journal 采集")
		return
	}
	args := []string{"-f", "-o", "json", "--no-pager", "-n", "0"}
	args = append(args, units...)
	source := "journald:" + strings.Join(units, ",")
	if len(units) == 0 {
		source = "journald:all"
	}
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, "journalctl", args...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			log.Printf("[journald] 启动失败: %v", err)
			return
		}
		if err := cmd.Start(); err != nil {
			log.Printf("[journald] 启动失败: %v", err)
			return
		}
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				continue
			}
			select {
			case out <- tailer.Line{Source: source, Line: line}:
			case <-ctx.Done():
				_ = cmd.Process.Kill()
				return
			}
		}
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return
		}
	}
}
