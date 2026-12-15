package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jose-sugisawa/claude-office/internal/update"
)

// Updates は、新しい版の知らせと［更新する］に要るもの。Checker が nil なら知らせを出さない。
type Updates struct {
	Checker *update.Checker
	Exe     string                              // 入れ替える実行ファイル（"" なら画面からは入れ替えない）
	CanSelf bool                                // 入れ替えたあと、立ち上げ直してもらえるか（自動起動で動いているか）
	Restart func()                              // 入れ替えたあとに呼ぶ。待ち受けを閉じて立ち上げ直す
	apply   func(context.Context, string) error // テストで差し替える
}

// versionInfo は GET /api/version の返事。
type versionInfo struct {
	Current   string          `json:"current"`
	Latest    *update.Release `json:"latest,omitempty"`  // 新しい版があるときだけ
	CanUpdate bool            `json:"can_update"`        // ［更新する］を出すか
	Command   string          `json:"command,omitempty"` // 出せないときに、自分で打つコマンド
}

// handleVersion は、版の API を mux に足す。
//
//	GET  /api/version  今の版と、新しい版があればその版とリリースのページ
//	POST /api/update   新しい版に入れ替えて立ち上げ直す（画面の［更新する］から。このページからだけ）
func handleVersion(mux *http.ServeMux, cfg Config) {
	u := cfg.Updates
	var mu sync.Mutex
	info := func() versionInfo {
		v := versionInfo{Current: cfg.Version}
		if u == nil || u.Checker == nil {
			return v
		}
		if r, ok := u.Checker.Newer(); ok {
			v.Latest = &r
			v.CanUpdate = u.Exe != "" && u.CanSelf && !cfg.AllowRemote
			if !v.CanUpdate {
				v.Command = "claude-office update"
			}
		}
		return v
	}
	mux.HandleFunc("/api/version", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, info())
	})
	mux.HandleFunc("/api/update", func(rw http.ResponseWriter, r *http.Request) {
		// 入れ替えて立ち上げ直すので、画面のボタンからだけ（Origin の無い curl や、-allow-remote でほかの機械からは断る）
		if r.Method != http.MethodPost || r.Header.Get("Origin") == "" || !sameOrigin(r, cfg.Addr) || cfg.AllowRemote {
			http.Error(rw, "このページの［更新する］からだけ受け付けます", http.StatusForbidden)
			return
		}
		v := info()
		if v.Latest == nil || !v.CanUpdate {
			http.Error(rw, "ここからは更新できません。claude-office update を実行してください", http.StatusConflict)
			return
		}
		if !mu.TryLock() {
			http.Error(rw, "いま更新しています", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		apply := u.apply
		if apply == nil {
			apply = func(ctx context.Context, version string) error {
				return update.Apply(ctx, update.GitHub(), version, u.Exe)
			}
		}
		if err := apply(ctx, v.Latest.Version); err != nil {
			mu.Unlock()
			http.Error(rw, "更新できませんでした。前の版のままです: "+err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(rw, map[string]string{"version": v.Latest.Version}) // 錠は開けない（立ち上げ直すまで2度目を受けない）
		if f, ok := rw.(http.Flusher); ok {
			f.Flush()
		}
		if u.Restart != nil {
			go func() {
				time.Sleep(300 * time.Millisecond) // 返事が届いてから
				u.Restart()
			}()
		}
	})
}
