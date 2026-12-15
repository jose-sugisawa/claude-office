package server

import (
	"os"
	"path/filepath"

	"github.com/jose-sugisawa/claude-office/internal/update"
)

// warpStatus は GET /api/warp の返事。
type warpStatus struct {
	Blocked  bool   `json:"blocked"`            // Warp の中のセッションがあるのに、Warp のタブを読めない（macOS の許可が無い）
	Readable bool   `json:"readable"`           // 最後の読み直しで読めた（画面は、閉じた知らせをこのときだけ忘れる）
	Exe      string `json:"exe,omitempty"`      // フルディスクアクセスに足す、今動いているこのプログラムの場所（blocked で、自動起動のときだけ）
	Restart  string `json:"restart,omitempty"`  // 許可のあとに立ち上げ直す1行（自動起動で動いているときだけ）
	Terminal bool   `json:"terminal,omitempty"` // ターミナルから開いている（macOS はターミナルのアプリに許可を聞く）。分からなければ false
}

// warpFixInfo は、直し方に出す場所と、立ち上げ直す1行を決める。
// ほかの機械からも開ける（-allow-remote）ときは、ホームのパスを見せないように出さない。
func warpFixInfo(cfg Config) warpStatus {
	var v warpStatus
	if cfg.AllowRemote || cfg.Demo {
		return v
	}
	switch {
	case update.Supervisor() == "launchd":
		// 自動起動なら、許可するのはこのプログラム（場所はホームを含むので、使うときだけ出す）
		if exe, err := os.Executable(); err == nil {
			if r, err := filepath.EvalSymlinks(exe); err == nil {
				exe = r
			}
			v.Exe = exe
		}
		v.Restart = "launchctl kickstart -k gui/$(id -u)/" + update.LaunchdLabel
	case os.Getenv("TERM_PROGRAM") != "":
		// ターミナルのアプリが入れる印。ログイン項目・nohup などでは入らないので、分からないままにする
		v.Terminal = true
	}
	return v
}
