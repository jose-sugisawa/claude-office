package warp

// envOf は Windows では読まない（ほかのプロセスの環境変数を手軽に読む方法が無いため。名前で島を決める）。
func envOf(pids []int) map[int]string { return nil }
