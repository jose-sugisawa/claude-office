package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
		// INVOCATION_ID は systemd から起動したターミナルのシェルにも残るので、自分の cgroup で見る
		if b, err := os.ReadFile("/proc/self/cgroup"); err == nil && InSystemdUnit(string(b)) {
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
// Windows は、スタートアップのスクリプトで（窓を出さずに）新しい方を起動してから終わる。
// うまくいけば戻らない。新しい方を起動できなかったときだけ、エラーを返して動き続ける（落ちたままにしない）。
func RestartSelf() error {
	if runtime.GOOS == "windows" {
		if err := exec.Command("wscript", WindowsStartupScript()).Start(); err != nil {
			return err
		}
	}
	os.Exit(0)
	return nil
}

// InSystemdUnit は、/proc/self/cgroup の中身から、自動起動の claude-office.service の中で動いているかを返す。
func InSystemdUnit(cgroup string) bool {
	for _, line := range strings.Split(cgroup, "\n") {
		if strings.HasSuffix(strings.TrimSpace(line), "/claude-office.service") {
			return true
		}
	}
	return false
}
