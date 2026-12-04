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
	if ctx.Err() != nil {
		return nil // 時間切れなら途中までの出力は使わない（次にまた読む）
	}
	if len(out) == 0 && err != nil {
		return nil
	}
	got := parseEnv(out)
	// 出てこなかったプロセス（終わった・ほかのユーザー）は Warp の外として覚え、毎回 ps をやり直さない
	for _, p := range pids {
		if _, ok := got[p]; !ok && p > 0 {
			got[p] = ""
		}
	}
	return got
}
