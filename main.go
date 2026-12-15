// claude-office は、手元で動いている Claude Code のセッションをドット絵のオフィスに並べて見せる。
// 見るだけの画面で、Claude は呼ばない（トークンを使わない）。
//
//	claude-office                       http://127.0.0.1:7777 で開く（serve と同じ）
//	claude-office serve -demo           見本のデータで開く（Claude Code がなくても見た目を確かめられる）
//	claude-office install               ログイン時に自動で起動する（macOS・Linux・Windows）
//	claude-office uninstall             自動起動をやめる
//	claude-office statusline install    Claude Code のステータスラインに登録する（コンテキストと使用量が出る）
//	claude-office statusline uninstall  登録を外す
//	claude-office statusline            （Claude Code が呼ぶ。標準入力の JSON を読んで1行出す）
//
// ここではフラグを読んで、internal/ の各パッケージに渡すだけにする。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jose-sugisawa/claude-office/internal/autostart"
	"github.com/jose-sugisawa/claude-office/internal/claudehome"
	"github.com/jose-sugisawa/claude-office/internal/server"
	"github.com/jose-sugisawa/claude-office/internal/statusline"
	"github.com/jose-sugisawa/claude-office/internal/update"
)

const usage = `claude-office — Claude Code のセッションをドット絵のオフィスで見る

使い方:
  claude-office [serve] [-addr 127.0.0.1:7777] [-islands パス] [-demo] [-allow-remote]
  claude-office install [-addr 127.0.0.1:7777]
  claude-office uninstall
  claude-office statusline install [-force]
  claude-office statusline uninstall
  claude-office update
  claude-office version
`

// version はリリースのビルドが -ldflags "-X main.version=…" で入れる。
// 入っていなければ Go が埋め込んだ版を使う（go install …@vX ならその版。clone して go build したものは、
// Go 1.24 からは git から決めた仮の版 0.1.1-0.<日時>-<コミット> になる）。どちらも無ければ dev。
var version = ""

func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "dev"
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "エラー:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve":
		return serve(args)
	case "install":
		return installAutostart(args)
	case "uninstall":
		return autostart.Uninstall(os.Stdout)
	case "statusline":
		if len(args) > 0 && args[0] == "install" {
			return installStatusline(args[1:])
		}
		if len(args) > 0 && args[0] == "uninstall" {
			return statusline.Uninstall(os.Stdout, claudehome.Dir())
		}
		statusline.Run(os.Stdin, os.Stdout, claudehome.Office(claudehome.Dir()))
		return nil
	case "update":
		return runUpdate()
	case "version", "-v", "--version":
		fmt.Println("claude-office", versionString())
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	fmt.Fprint(os.Stderr, usage)
	return fmt.Errorf("知らないコマンド %q", cmd)
}

func serve(args []string) error {
	home := claudehome.Dir()
	cfg := server.Config{Home: home}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	fs.StringVar(&cfg.Addr, "addr", "127.0.0.1:7777", "待ち受けるアドレス（手元だけで開く）")
	fs.StringVar(&cfg.Islands, "islands", filepath.Join(claudehome.Office(home), claudehome.IslandsFile), "島の一覧のファイル（無ければ見本を置く）")
	fs.StringVar(&cfg.Decisions, "decisions", filepath.Join(claudehome.Office(home), claudehome.DecisionsFile), "判断箱のファイル（ボスが問いを置き、画面で答える）")
	fs.StringVar(&cfg.Balls, "balls", filepath.Join(claudehome.Office(home), claudehome.BallsFile), "ボールのファイル（ボスがタスクの一覧を置き、画面で済んだなどを付ける）")
	fs.StringVar(&cfg.Reviews, "reviews", filepath.Join(claudehome.Office(home), claudehome.ReviewsFile), "ボスのレビューの記録（係の段。画面で「戻す」を書く）")
	fs.StringVar(&cfg.Dev, "dev", "", "開発用：index.html をこのディレクトリから毎回読む（リポジトリでは -dev web）")
	fs.BoolVar(&cfg.Demo, "demo", false, "見本のデータで動かす（Claude Code のセッションを読まない）")
	fs.BoolVar(&cfg.AllowRemote, "allow-remote", false, "127.0.0.1・localhost 以外でも待ち受ける（パスワードは無いので、同じネットワークの誰でも会話の抜粋を見られます）")
	fs.Parse(args)
	cfg.Version = versionString()
	if update.Enabled(cfg.Version) {
		u := &server.Updates{Checker: &update.Checker{Current: cfg.Version, Source: update.GitHub()}}
		if exe, err := stableExecutable(); err == nil {
			u.Exe, u.CanSelf = exe, update.Supervisor() != ""
			if runtime.GOOS == "windows" { // スタートアップのスクリプトがあるだけでは、この exe から立ち上がったとは限らない
				c, ok := autostart.ConfiguredExe()
				u.CanSelf = u.CanSelf && ok && samePath(c, exe)
			}
		}
		cfg.Updates = u
	}
	return server.Run(cfg, os.Stdout, os.Stderr)
}

// runUpdate は、最新のリリースを確かめ、新しければ自分の実行ファイルと入れ替えて、動いているオフィスを立ち上げ直す。
func runUpdate() error {
	cur := versionString()
	exe, err := stableExecutable()
	if err != nil {
		return err
	}
	// 自動起動が別の場所の claude-office を起動しているなら、そちらを入れ替える（立ち上げ直すのはそちらなので）。
	// 比べる版も、そちらの版
	if c, ok := autostart.ConfiguredExe(); ok && !samePath(c, exe) {
		fmt.Printf("自動起動は %s を使っているので、そちらを更新します\n", c)
		exe, cur = c, versionOf(c)
	}
	if !update.IsRelease(cur) {
		return fmt.Errorf("%s（版 %s）はリリースの版ではないので、更新しません。clone したなら git pull してからビルドし直してください", exe, cur)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	src := update.GitHub()
	r, err := src.Latest(ctx, cur)
	if err != nil {
		return fmt.Errorf("最新の版を確かめられません: %w", err)
	}
	if !update.Newer(r.Version, cur) {
		fmt.Printf("最新の版です（%s）\n", cur)
		return nil
	}
	fmt.Printf("%s → %s に更新します（変わったこと: %s）\n", cur, r.Version, r.URL)
	if err := update.Apply(ctx, src, r.Version, exe); err != nil {
		return fmt.Errorf("更新できませんでした。前の版のままです: %w", err)
	}
	fmt.Printf("入れ替えました。前の版は %s.bak に残しています\n", exe)
	return autostart.Restart(os.Stdout)
}

func installAutostart(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7777", "待ち受けるアドレス")
	fs.Parse(args)
	exe, err := stableExecutable()
	if err != nil {
		return err
	}
	return autostart.Install(os.Stdout, exe, *addr)
}

func installStatusline(args []string) error {
	fs := flag.NewFlagSet("statusline install", flag.ExitOnError)
	force := fs.Bool("force", false, "ほかのステータスラインが登録されていても置き換える")
	fs.Parse(args)
	exe, err := stableExecutable()
	if err != nil {
		return err
	}
	return statusline.Install(os.Stdout, claudehome.Dir(), exe, *force)
}

// stableExecutable は自分の実行ファイルの場所（自動起動とステータスラインの設定に書く）。
// go run の一時ファイルなら、消えてしまうので断る。
func stableExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	if strings.Contains(exe, "go-build") {
		return "", errors.New("go run から実行しています。先に go install か go build で実行ファイルを作り、その claude-office から実行してください")
	}
	return exe, nil
}

// samePath は、a と b が同じファイルかを返す（シンボリックリンクをたどる）。
func samePath(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return os.SameFile(sa, sb)
}

// versionOf は、ほかの claude-office の版を「claude-office version」で調べる（分からなければ ""）。
func versionOf(exe string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		return ""
	}
	v, _ := strings.CutPrefix(strings.TrimSpace(string(out)), "claude-office ")
	return v
}
