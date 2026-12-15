package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// LaunchdLabel は macOS の自動起動の名前（autostart と同じ）。
const LaunchdLabel = "dev.claude-office"

// Supervisor は、動いているオフィスを立ち上げ直してくれるもの。"" なら誰もいない（手で起動した）。
//
//	launchd  macOS の自動起動（止まると立ち上げ直す）
//	systemd  Linux の自動起動（Restart=always）
//	windows  Windows のスタートアップ（立ち上げ直しは自分で新しい方を起動する）
func Supervisor() string {
	switch runtime.GOOS {
	case "darwin":
		if os.Getenv("XPC_SERVICE_NAME") == LaunchdLabel {
			return "launchd"
		}
	case "linux":
		if os.Getenv("INVOCATION_ID") != "" { // systemd が起動したサービス
			return "systemd"
		}
	case "windows":
		if p := WindowsStartupScript(); p != "" {
			if _, err := os.Stat(p); err == nil {
				return "windows"
			}
		}
	}
	return ""
}

// WindowsStartupScript は、Windows の自動起動のスクリプトの場所（APPDATA が無ければ ""）。
func WindowsStartupScript() string {
	if os.Getenv("APPDATA") == "" {
		return ""
	}
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "claude-office.vbs")
}

// RestartSelf は、入れ替えたあとの serve を立ち上げ直す。待ち受けを閉じてから呼ぶ。
// launchd と systemd は、終わると新しい実行ファイルで立ち上げ直してくれるので、終わるだけ。
// Windows は、同じ引数で新しい方を起動してから終わる。戻らない。
func RestartSelf(exe string) {
	if Supervisor() == "windows" {
		exec.Command(exe, os.Args[1:]...).Start()
	}
	os.Exit(0)
}
