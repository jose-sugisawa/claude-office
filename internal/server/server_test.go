package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jose-sugisawa/claude-office/internal/review"
	"github.com/jose-sugisawa/claude-office/internal/session"
	"github.com/jose-sugisawa/claude-office/internal/update"
)

func TestSameOrigin(t *testing.T) {
	r, _ := http.NewRequest("POST", "/api/islands", nil)
	if !sameOrigin(r, "127.0.0.1:7777") {
		t.Error("Origin なし（curl など）は通すはず")
	}
	for o, want := range map[string]bool{"http://127.0.0.1:7777": true, "http://localhost:7777": true, "http://[::1]:7777": true, "https://evil.example": false, "http://127.0.0.1:8080": false} {
		r.Header.Set("Origin", o)
		if got := sameOrigin(r, "127.0.0.1:7777"); got != want {
			t.Errorf("Origin %s: got %v", o, got)
		}
	}
}

func TestGuardRejectsForeignHost(t *testing.T) {
	ok := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(http.StatusOK) })
	for host, want := range map[string]int{
		"127.0.0.1:7777": 200, "localhost:7777": 200, "LOCALHOST": 200, "[::1]:7777": 200,
		"attacker.example:7777": 403, "192.168.1.10:7777": 403, "127.0.0.1.attacker.example": 403, "": 403,
	} {
		r := httptest.NewRequest("GET", "/api/crew", nil)
		r.Host = host
		rec := httptest.NewRecorder()
		guard(ok, false).ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("Host %q: got %d, want %d", host, rec.Code, want)
		}
		if want == 200 && rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("Host %q: 枠に埋め込ませないヘッダーが無い", host)
		}
	}
	r := httptest.NewRequest("GET", "/api/crew", nil)
	r.Host = "192.168.1.10:7777"
	rec := httptest.NewRecorder()
	guard(ok, true).ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Errorf("-allow-remote なのに LAN の名前を断った: %d", rec.Code)
	}
}

func TestCheckLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:7777": true, "localhost:7777": true, "[::1]:7777": true,
		"0.0.0.0:7777": false, ":7777": false, "192.168.1.10:7777": false, "[::]:7777": false, "7777": false,
		// ポートの所に別の引数や改行を入れて、自動起動の設定に書かせない
		"127.0.0.1:7777 -allow-remote": false, "127.0.0.1:7777\nExecStartPre=/bin/sh": false, "127.0.0.1:0": false, "127.0.0.1:99999": false, "127.0.0.1:07777": false,
	} {
		if got := CheckLoopback(addr) == nil; got != want {
			t.Errorf("%s: got %v, want %v", addr, got, want)
		}
	}
}

func TestHandlerDemo(t *testing.T) {
	cfg := Config{Addr: "127.0.0.1:7777", Islands: filepath.Join(t.TempDir(), "islands.json"), Demo: true}
	os.WriteFile(cfg.Islands, demoIslands, 0o644)
	h := Handler(cfg, nil) // -demo は Watcher を使わない
	do := func(method, path, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader("[]"))
		r.Host = "127.0.0.1:7777"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for path, want := range map[string]string{"/": "Claude オフィス", "/api/crew": "app@review", "/api/islands": "ネットショップ", "/api/usage": "five_hour", "/api/today": "blog@draft", "/api/warp": `"blocked":false`} {
		if rec := do("GET", path, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s: %d に %q が無い", path, rec.Code, want)
		}
	}
	if rec := do("GET", "/nope", ""); rec.Code != 404 {
		t.Errorf("知らないパスが %d", rec.Code)
	}
	if rec := do("POST", "/api/islands", "https://evil.example"); rec.Code != 403 {
		t.Errorf("ほかのサイトからの書き換えが %d", rec.Code)
	}
	if rec := do("POST", "/api/islands", "http://127.0.0.1:7777"); rec.Code != 204 {
		t.Errorf("この画面からの書き換えが %d: %s", rec.Code, rec.Body)
	}
}

func TestDecisionsAPI(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Addr: "127.0.0.1:7777", Islands: filepath.Join(dir, "islands.json"), Decisions: filepath.Join(dir, "decisions.json"), Demo: true}
	os.WriteFile(cfg.Islands, demoIslands, 0o644)
	h := Handler(cfg, nil)
	do := func(method, path, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:7777"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	// ボス（curl。Origin なし）が問いを置く
	q := `[{"id":"app-1","island":"アプリ開発","title":"マージしてよいか","options":[{"v":"o1","label":"よい"}]}]`
	if rec := do("POST", "/api/decisions/questions", "", q); rec.Code != 204 {
		t.Fatalf("問いを置けない: %d %s", rec.Code, rec.Body)
	}
	// ほかのサイトからは答えられない。この画面からは答えられる
	a := `{"id":"app-1","choice":"o1","note":"OK"}`
	if rec := do("POST", "/api/decisions/answer", "https://evil.example", a); rec.Code != 403 {
		t.Errorf("ほかのサイトからの答えが %d", rec.Code)
	}
	if rec := do("POST", "/api/decisions/answer", "http://127.0.0.1:7777", a); rec.Code != 204 {
		t.Errorf("この画面からの答えが %d: %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/decisions/answer", "http://127.0.0.1:7777", `{"id":"app-1","choice":"o9"}`); rec.Code != 400 {
		t.Errorf("無い選択肢が %d", rec.Code)
	}
	if rec := do("GET", "/api/decisions/answer", "", ""); rec.Code != 403 {
		t.Errorf("GET での書き換えが %d", rec.Code)
	}
	rec := do("POST", "/api/decisions/notes", "http://127.0.0.1:7777", `{"to":"app@api","text":"テストを足して"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id"`) {
		t.Fatalf("指示を出せない: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/decisions/relayed", "", `{"answers":["app-1"]}`); rec.Code != 204 {
		t.Errorf("伝えた印が %d", rec.Code)
	}
	got := do("GET", "/api/decisions", "", "").Body.String()
	for _, want := range []string{`"status":"closed"`, `"relayed":true`, "テストを足して"} {
		if !strings.Contains(strings.ReplaceAll(got, " ", ""), strings.ReplaceAll(want, " ", "")) {
			t.Errorf("箱に %s が無い: %s", want, got)
		}
	}
}

func TestBallsAPI(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Addr: "127.0.0.1:7777", Islands: filepath.Join(dir, "islands.json"), Decisions: filepath.Join(dir, "decisions.json"), Balls: filepath.Join(dir, "balls.json"), Demo: true}
	os.WriteFile(cfg.Islands, demoIslands, 0o644)
	h := Handler(cfg, nil)
	do := func(method, path, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:7777"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	// ボス（curl。Origin なし）が一覧を置く。ほかのサイトからは置けない
	list := `[{"id":"app-1","title":"PR を出す","holder":"you","session":"app@review"},{"id":"app-2","title":"API","holder":"crew","session":"app@api"}]`
	if rec := do("POST", "/api/balls", "https://evil.example", list); rec.Code != 403 {
		t.Errorf("ほかのサイトから置けた: %d", rec.Code)
	}
	if rec := do("POST", "/api/balls", "", list); rec.Code != 204 {
		t.Fatalf("置けない: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/balls", "", `[{"id":"x","title":"t","holder":"boss"}]`); rec.Code != 400 {
		t.Errorf("知らない holder が %d", rec.Code)
	}
	// 画面から印を付ける。ほかのサイトからは付けられない
	if rec := do("POST", "/api/balls/mark", "https://evil.example", `{"id":"app-1","mark":"done"}`); rec.Code != 403 {
		t.Errorf("ほかのサイトから印が付いた: %d", rec.Code)
	}
	if rec := do("POST", "/api/balls/mark", "http://127.0.0.1:7777", `{"id":"app-1","mark":"done"}`); rec.Code != 204 {
		t.Errorf("印が付かない: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/balls/mark", "", `{"id":"app-2","mark":"done","by":"chat"}`); rec.Code != 204 {
		t.Errorf("ボスが写せない: %d %s", rec.Code, rec.Body)
	}
	rec := do("GET", "/api/balls", "", "")
	var got struct {
		Balls []struct{ ID string }
		Marks map[string]struct {
			Mark, By string
			At       int64
			Relayed  bool
		}
		Stats struct{ Days []struct{ Office, Chat int } }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err, rec.Body)
	}
	if len(got.Balls) != 2 || got.Marks["app-1"].Mark != "done" || got.Marks["app-2"].By != "chat" {
		t.Errorf("中身: %+v", got)
	}
	if d := got.Stats.Days[len(got.Stats.Days)-1]; d.Office != 1 || d.Chat != 1 {
		t.Errorf("計測: %+v", d)
	}
	if rec := do("POST", "/api/balls", "", "null"); rec.Code != 400 {
		t.Errorf("null で一覧が消えた: %d", rec.Code)
	}
	if rec := do("PUT", "/api/balls", "", list); rec.Code != 405 {
		t.Errorf("PUT が %d", rec.Code)
	}
	if rec := do("POST", "/api/balls/relayed", "", fmt.Sprintf(`{"marks":[{"id":"app-1","at":%d}]}`, got.Marks["app-1"].At)); rec.Code != 204 {
		t.Errorf("読んだ印: %d", rec.Code)
	}
	if rec := do("POST", "/api/balls/mark", "http://127.0.0.1:7777", `{"id":"app-1","mark":""}`); rec.Code != 400 {
		t.Errorf("読んだあとに取り消せた: %d", rec.Code)
	}
	// ボールのページを開いた記録（id は空）。ほかのサイトからは残せない。id があれば印として断る
	if rec := do("POST", "/api/balls/mark", "https://evil.example", `{"mark":"open"}`); rec.Code != 403 {
		t.Errorf("ほかのサイトから開いた記録: %d", rec.Code)
	}
	if rec := do("POST", "/api/balls/mark", "http://127.0.0.1:7777", `{"mark":"open"}`); rec.Code != 204 {
		t.Errorf("開いた記録: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/balls/mark", "http://127.0.0.1:7777", `{"id":"app-2","mark":"open"}`); rec.Code != 400 {
		t.Errorf("open がボールの印になった: %d", rec.Code)
	}
	var st struct {
		Stats struct {
			Days     []struct{ PageOpens int }
			WeekDone int
		}
	}
	json.Unmarshal(do("GET", "/api/balls", "", "").Body.Bytes(), &st)
	if st.Stats.Days[len(st.Stats.Days)-1].PageOpens != 1 {
		t.Errorf("開いた回数: %+v", st.Stats)
	}
	// 段と次の一手を置ける。段がそろっていなければ断る
	if rec := do("POST", "/api/balls", "", `[{"id":"a","title":"t","holder":"you","step":4,"steps":5,"stepLabel":"レビュー","next":"出す"}]`); rec.Code != 204 {
		t.Errorf("段を置けない: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/balls", "", `[{"id":"a","title":"t","holder":"you","step":4}]`); rec.Code != 400 {
		t.Errorf("steps の無い step: %d", rec.Code)
	}
}

func TestReviewsAPI(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Addr: "127.0.0.1:7777", Islands: filepath.Join(dir, "islands.json"), Decisions: filepath.Join(dir, "decisions.json"), Balls: filepath.Join(dir, "balls.json"), Reviews: filepath.Join(dir, "reviews.json"), Demo: true}
	os.WriteFile(cfg.Islands, demoIslands, 0o644)
	h := Handler(cfg, nil)
	do := func(method, path, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:7777"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	type got struct {
		Roles   map[string]struct{ Level, Reviews int }
		Steps   []struct{ Reviews, Pct, Likelihood int }
		Decided []struct {
			ID       string
			Reverted bool
			RevertID string `json:"revert_id"`
			Relayed  bool
		}
	}
	read := func() got {
		var g got
		if err := json.Unmarshal(do("GET", "/api/reviews", "", "").Body.Bytes(), &g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	if g := read(); len(g.Roles) != 0 || len(g.Steps) != 4 || g.Decided == nil {
		t.Fatalf("空のとき: %+v", g)
	}
	// ボス（curl）がレビューを書く。ほかのサイトからは書けない
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, `{"id":"r%d","at":"2026-12-14T10:%02d:00+09:00","role":"blog@draft","kind":"review","result":"ok"},`, i, i)
	}
	b.WriteString(`{"id":"r10","at":"2026-12-14T11:00:00+09:00","role":"blog@draft","result":"ok","title":"字間","decided_by_boss":true,"likelihood":90,"basis":"前と同じ","undo":"戻す"}]`)
	if rec := do("POST", "/api/reviews", "https://evil.example", b.String()); rec.Code != 403 {
		t.Errorf("ほかのサイトから書けた: %d", rec.Code)
	}
	if rec := do("POST", "/api/reviews", "", b.String()); rec.Code != 204 {
		t.Fatalf("書けない: %d %s", rec.Code, rec.Body)
	}
	if g := read(); g.Roles["blog@draft"].Level != 1 || len(g.Decided) != 1 || g.Decided[0].Reverted {
		t.Fatalf("段: %+v", g)
	}
	// 画面から戻す。ほかのサイトからは戻せない。2回は戻せない
	if rec := do("POST", "/api/reviews/revert", "https://evil.example", `{"ref":"r10"}`); rec.Code != 403 {
		t.Errorf("ほかのサイトから戻せた: %d", rec.Code)
	}
	if rec := do("POST", "/api/reviews/revert", "http://127.0.0.1:7777", `{"ref":"r10"}`); rec.Code != 200 {
		t.Fatalf("戻せない: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/reviews/revert", "http://127.0.0.1:7777", `{"ref":"r10"}`); rec.Code != 400 {
		t.Errorf("2回戻せた: %d", rec.Code)
	}
	g := read()
	if g.Roles["blog@draft"].Level != 0 || !g.Decided[0].Reverted || g.Decided[0].Relayed {
		t.Fatalf("戻した後: %+v", g)
	}
	if rec := do("POST", "/api/reviews/relayed", "", `{"ids":["`+g.Decided[0].RevertID+`"]}`); rec.Code != 204 {
		t.Errorf("伝えた印: %d", rec.Code)
	}
	if g := read(); !g.Decided[0].Relayed {
		t.Errorf("伝えた印が付かない: %+v", g.Decided[0])
	}
	if rec := do("POST", "/api/reviews", "", `[{"id":"x","at":"2026-12-14T11:00:00+09:00","role":"a","kind":"revert","ref":"r1"}]`); rec.Code != 400 {
		t.Errorf("ボスが revert を書けた: %d", rec.Code)
	}
	if rec := do("PUT", "/api/reviews", "", "[]"); rec.Code != 405 {
		t.Errorf("PUT が %d", rec.Code)
	}
}

func TestDemoReviewsLevels(t *testing.T) {
	s := review.NewStore(filepath.Join(t.TempDir(), "reviews.json"))
	if err := s.Put(demoReviews(time.Now())); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revert("blog-button"); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	lv := review.Levels(f)
	for role, want := range map[string]int{"app@docs": 3, "app@review": 2, "app@api": 1, "app@ios": 0, "blog@draft": 1} {
		if lv[role].Level != want {
			t.Errorf("%s：段 %d、want %d（%+v）", role, lv[role].Level, want, lv[role])
		}
	}
}

func TestDecidedListTimeOrder(t *testing.T) {
	f := review.File{Reviews: []review.Record{
		{ID: "old", At: "2026-12-14T10:00:00+09:00", Kind: review.KindReview, DecidedByBoss: true},
		{ID: "new", At: "2026-12-14T02:30:00Z", Kind: review.KindReview, DecidedByBoss: true},
	}}
	if got := decidedList(f); got[0].ID != "new" {
		t.Errorf("時刻の順でない: %s が先", got[0].ID)
	}
}

func TestVersionAPI(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"v0.5.0","html_url":"https://github.com/x/y/releases/tag/v0.5.0"}`))
	}))
	defer gh.Close()
	c := &update.Checker{Current: "0.4.0", Source: update.Source{API: gh.URL, Client: gh.Client()}}
	restarted := make(chan bool, 1)
	var applied string
	u := &Updates{Checker: c, Exe: "/x/claude-office", CanSelf: true, Restart: func() { restarted <- true },
		apply: func(_ context.Context, v string) error { applied = v; return nil }}
	cfg := Config{Addr: "127.0.0.1:7777", Version: "0.4.0", Updates: u}
	h := Handler(cfg, session.NewWatcher(t.TempDir()))
	get := func() versionInfo {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7777/api/version", nil))
		var v versionInfo
		json.Unmarshal(rec.Body.Bytes(), &v)
		return v
	}
	post := func(origin string) int {
		req := httptest.NewRequest("POST", "http://127.0.0.1:7777/api/update", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if v := get(); v.Current != "0.4.0" || v.Latest != nil {
		t.Fatalf("確かめる前: %+v", v)
	}
	if code := post("http://127.0.0.1:7777"); code != http.StatusConflict {
		t.Errorf("新しい版が無いのに更新した: %d", code)
	}
	c.CheckOnce(context.Background())
	if v := get(); v.Latest == nil || v.Latest.Version != "0.5.0" || !v.CanUpdate || v.Command != "" {
		t.Fatalf("%+v", v)
	}
	if code := post("http://evil.example"); code != http.StatusForbidden {
		t.Errorf("ほかのサイトから: %d", code)
	}
	if code := post("http://127.0.0.1:7777"); code != http.StatusOK || applied != "0.5.0" {
		t.Fatalf("%d %q", code, applied)
	}
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("立ち上げ直さなかった")
	}
	if code := post("http://127.0.0.1:7777"); code != http.StatusConflict {
		t.Errorf("2度目を受けた: %d", code)
	}

	// 失敗したら前の版のまま、立ち上げ直さない。もう一度押せる
	u2 := &Updates{Checker: c, Exe: "/x", CanSelf: true, Restart: func() { restarted <- true },
		apply: func(context.Context, string) error { return errors.New("checksum") }}
	h = Handler(Config{Addr: "127.0.0.1:7777", Version: "0.4.0", Updates: u2}, session.NewWatcher(t.TempDir()))
	for i := 0; i < 2; i++ {
		if code := post("http://127.0.0.1:7777"); code != http.StatusBadGateway {
			t.Errorf("失敗: %d", code)
		}
	}
	select {
	case <-restarted:
		t.Error("失敗したのに立ち上げ直した")
	case <-time.After(500 * time.Millisecond):
	}

	// 自動起動で動いていなければ、ボタンの代わりにコマンドを出す
	h = Handler(Config{Addr: "127.0.0.1:7777", Version: "0.4.0", Updates: &Updates{Checker: c, Exe: "/x"}}, session.NewWatcher(t.TempDir()))
	if v := get(); v.CanUpdate || v.Command != "claude-office update" {
		t.Errorf("%+v", v)
	}
	// Origin の無い POST（curl）と -allow-remote では、入れ替えない
	h = Handler(Config{Addr: "127.0.0.1:7777", Version: "0.4.0", Updates: u2}, session.NewWatcher(t.TempDir()))
	if code := post(""); code != http.StatusForbidden {
		t.Errorf("Origin なし: %d", code)
	}
	h = Handler(Config{Addr: "127.0.0.1:7777", Version: "0.4.0", AllowRemote: true, Updates: u2}, session.NewWatcher(t.TempDir()))
	if v := get(); v.CanUpdate || v.Command == "" {
		t.Errorf("allow-remote: %+v", v)
	}
	if code := post("http://127.0.0.1:7777"); code != http.StatusForbidden {
		t.Errorf("allow-remote: %d", code)
	}
	// 知らせを出さない設定では latest を返さない
	h = Handler(Config{Addr: "127.0.0.1:7777", Version: "dev"}, session.NewWatcher(t.TempDir()))
	if v := get(); v.Latest != nil || v.Current != "dev" {
		t.Errorf("%+v", v)
	}
}

// Warp を使っていなければ、知らせは出ない
func TestWarpNotBlocked(t *testing.T) {
	cfg := Config{Addr: "127.0.0.1:7777", Islands: filepath.Join(t.TempDir(), "islands.json")}
	os.WriteFile(cfg.Islands, demoIslands, 0o644)
	h := Handler(cfg, session.NewWatcher(t.TempDir()))
	r := httptest.NewRequest("GET", "/api/warp", nil)
	r.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"blocked":false,"readable":false}` {
		t.Errorf("GET /api/warp: %d %s", rec.Code, rec.Body)
	}
}
