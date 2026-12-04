//go:build !windows

package warp

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// envOf は ps でプロセスの環境変数を読む（自分のプロセスだけ読める。macOS・Linux とも `ps eww`）。
func envOf(pids []int) map[int]string {
	ids := make([]string, 0, len(pids))
	for _, p := range pids {
		if p > 0 {
			ids = append(ids, strconv.Itoa(p))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "eww", "-o", "pid=,command=", "-p", strings.Join(ids, ",")).Output()
	if len(out) == 0 && err != nil {
		return nil // 読めなかったプロセスは覚えず、次にまた読む
	}
	return parseEnv(out)
}
