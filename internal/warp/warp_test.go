package warp

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	u1 = "573de161821f4101a14bcc41d10857c1"
	u2 = "be0dd13c927a475786da047933873414"
)

func TestParseEnv(t *testing.T) {
	out := "  101 claude -n app@review TERM=xterm WARP_TERMINAL_SESSION_UUID=" + strings.ToUpper(u1) + " HOME=/h\n" +
		"  102 claude --resume x TERM_PROGRAM=iTerm.app\n" +
		"  103 claude WARP_TERMINAL_SESSION_UUID=not-a-uuid\n" +
		"  104 claude WARP_TERMINAL_SESSION_UUID=" + u2 + " TMUX=/tmp/tmux-1/default,1,0\n" +
		"junk\n"
	got := parseEnv([]byte(out))
	want := map[int]string{101: u1, 102: "", 103: "", 104: ""}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("pid %d: got %q, want %q", k, got[k], v)
		}
	}
}

func TestColorName(t *testing.T) {
	for in, want := range map[string]string{
		"---\nColor: magenta\n": "magenta",
		"---\nColor: Cyan\n":    "cyan",
		"":                      "",
		"---\nColor: pink\n":    "",
	} {
		if got := colorName(in); got != want {
			t.Errorf("colorName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseRows(t *testing.T) {
	if rows, err := parseRows([]byte("\n")); err != nil || rows != nil {
		t.Fatalf("empty: %v %v", rows, err)
	}
	color := hex.EncodeToString([]byte("---\nColor: yellow\n"))
	title := hex.EncodeToString([]byte("a|b"))
	rows, err := parseRows([]byte(u1 + "|1|3|" + title + "|" + color + "|1\n"))
	if err != nil || len(rows) != 1 || rows[0].Tab != 3 || rows[0].Focused != 1 || rows[0].Title != "a|b" || colorName(rows[0].Color) != "yellow" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	if _, err := parseRows([]byte("Error: no such table")); err == nil {
		t.Fatal("want error for an unexpected line")
	}
}

func fakeReader(t *testing.T) (*Reader, *int, *int, string) {
	dir := t.TempDir()
	db := filepath.Join(dir, "warp.sqlite")
	if err := os.WriteFile(db, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	envCalls, queries := 0, 0
	r := &Reader{uuids: map[int]string{}, now: time.Now, sync: true}
	r.dbs = func() []string { return []string{db} }
	r.perm = func(string) bool { return true } // 読めないときは許可が無いことにする（TestBlocked で分ける）
	r.envOf = func(pids []int) map[int]string {
		envCalls++
		m := map[int]string{}
		for _, p := range pids {
			switch p {
			case 1:
				m[p] = u1
			case 2:
				m[p] = u2
			case 3:
				m[p] = ""
			}
		}
		return m
	}
	r.query = func(string) ([]paneRow, error) {
		queries++
		return []paneRow{
			{UUID: u1, Window: 1, Tab: 6, Title: " press  team ", Color: "---\nColor: yellow\n", Focused: 1},
			{UUID: strings.ToUpper(u2), Window: 1, Tab: 6},
		}, nil
	}
	return r, &envCalls, &queries, db
}

func TestLookup(t *testing.T) {
	r, envCalls, queries, db := fakeReader(t)
	got := r.Lookup([]int{1, 2, 3})
	if len(got) != 2 || got[1].Tab == "" || got[1].Tab != got[2].Tab {
		t.Fatalf("got %v", got)
	}
	if got[1].Title != "press team" || got[1].Color != "yellow" || !got[1].Focused || got[2].Focused {
		t.Errorf("pane 1 %+v, pane 2 %+v", got[1], got[2])
	}
	// 2回目は環境変数も sqlite も読み直さない
	r.Lookup([]int{1, 2, 3})
	if *envCalls != 1 || *queries != 1 {
		t.Errorf("env %d query %d, want 1 1", *envCalls, *queries)
	}
	// ファイルが変われば sqlite だけ読み直す
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(db, later, later); err != nil {
		t.Fatal(err)
	}
	r.Lookup([]int{1, 2, 3})
	if *envCalls != 1 || *queries != 2 {
		t.Errorf("after touch: env %d query %d, want 1 2", *envCalls, *queries)
	}
	// 閉じたプロセスは忘れる。新しいプロセスだけ読む
	r.Lookup([]int{1, 4})
	if _, ok := r.uuids[2]; ok {
		t.Error("closed pid 2 is still cached")
	}
	if *envCalls != 2 {
		t.Errorf("env calls %d, want 2", *envCalls)
	}
	// Warp の外だけなら sqlite を読まない
	r2, _, q2, _ := fakeReader(t)
	if got := r2.Lookup([]int{3}); got != nil || *q2 != 0 {
		t.Errorf("outside warp: %v, queries %d", got, *q2)
	}
	var nilReader *Reader
	if nilReader.Lookup([]int{1}) != nil {
		t.Error("nil reader")
	}
}

func TestLookupKeepsLastOnError(t *testing.T) {
	r, _, _, db := fakeReader(t)
	r.Lookup([]int{1})
	fails := 0
	r.query = func(string) ([]paneRow, error) { fails++; return nil, os.ErrPermission }
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(db, later, later); err != nil {
		t.Fatal(err)
	}
	if got := r.Lookup([]int{1}); got[1].Tab == "" {
		t.Errorf("want the last result while the file can't be read, got %v", got)
	}
	// ファイルが変わらなければ、しばらく sqlite3 を起動し直さない。時間がたてば読み直す
	r.Lookup([]int{1})
	if fails != 1 {
		t.Errorf("queried %d times, want 1", fails)
	}
	r.now = func() time.Time { return time.Now().Add(retryAfter + time.Second) }
	r.Lookup([]int{1})
	if fails != 2 {
		t.Errorf("queried %d times after the retry wait, want 2", fails)
	}
}

// 片方の warp.sqlite が読めなくても、もう片方のタブは使う
func TestLookupOneDatabaseFails(t *testing.T) {
	r, _, _, db := fakeReader(t)
	bad := db + "0"
	if err := os.WriteFile(bad, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.dbs = func() []string { return []string{bad, db} }
	good := r.query
	r.query = func(path string) ([]paneRow, error) {
		if path == bad {
			return nil, os.ErrPermission
		}
		return good(path)
	}
	if got := r.Lookup([]int{1, 2}); len(got) != 2 {
		t.Errorf("got %v", got)
	}
}

func TestCandidates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	paths := []string{
		filepath.Join(home, "Library", "Group Containers", "ABC.dev.warp", "Library", "Application Support", "dev.warp.Warp-Stable", "warp.sqlite"),
		filepath.Join(home, ".local", "state", "warp-terminal", "warp.sqlite"),
	}
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := New(home)
	if got := r.candidates(); len(got) != 2 {
		t.Fatalf("candidates %v", got)
	}
	if got, _ := stamps(r.candidates()); len(got) != 2 {
		t.Errorf("stamps %v", got)
	}
}

// Stable と Preview を両方開いていれば、両方のタブを読む（タブの印は別になる）
func TestLookupTwoDatabases(t *testing.T) {
	r, _, _, db := fakeReader(t)
	db2 := db + "2"
	if err := os.WriteFile(db2, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.dbs = func() []string { return []string{db2, db} }
	r.query = func(path string) ([]paneRow, error) {
		if path == db {
			return []paneRow{{UUID: u1, Window: 1, Tab: 6}}, nil
		}
		return []paneRow{{UUID: u2, Window: 1, Tab: 6}}, nil
	}
	got := r.Lookup([]int{1, 2})
	if len(got) != 2 || got[1].Tab == got[2].Tab {
		t.Fatalf("got %v", got)
	}
}

// 本物の sqlite3 で、Warp と同じ形の表から読めるか（sqlite3 が無い OS では飛ばす）
func TestQuerySqlite(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 がない")
	}
	db := filepath.Join(t.TempDir(), "warp.sqlite")
	schema := `
create table tabs (id integer primary key, window_id integer not null, custom_title text, color text);
create table pane_nodes (id integer primary key, tab_id integer not null, parent_pane_node_id integer, flex float, is_leaf boolean not null);
create table pane_leaves (pane_node_id integer not null unique, kind text not null, is_focused boolean not null default false);
create table terminal_panes (id integer primary key, kind text not null default 'terminal', uuid blob not null unique, cwd text);
insert into tabs values (6, 1, null, '---
Color: yellow
');
insert into pane_nodes values (10, 6, null, null, 0), (11, 6, 10, 0.5, 1), (12, 6, 10, 0.5, 1);
insert into pane_leaves values (11, 'terminal', 0), (12, 'terminal', 1);
insert into terminal_panes (id, uuid) values (11, x'` + u1 + `'), (12, x'` + u2 + `');`
	if out, err := exec.Command("sqlite3", db, schema).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	rows, err := query(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %v", rows)
	}
	for _, row := range rows {
		if row.Tab != 6 || row.Window != 1 || colorName(row.Color) != "yellow" {
			t.Errorf("row %+v", row)
		}
		if (row.UUID == u2) != (row.Focused == 1) {
			t.Errorf("focus %+v", row)
		}
	}
}

// 裏の読み直しが止まっても、Lookup はすぐ返り、読めたら次の Lookup で使う
func TestLookupDoesNotBlock(t *testing.T) {
	r, _, _, _ := fakeReader(t)
	r.sync = false
	release := make(chan struct{})
	good := r.query
	r.query = func(path string) ([]paneRow, error) { <-release; return good(path) }
	begin := time.Now()
	if got := r.Lookup([]int{1}); got != nil {
		t.Errorf("first lookup %v, want nil while reading", got)
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Fatalf("Lookup blocked %v", d)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.Lookup([]int{1}); got[1].Tab != "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the result never arrived")
}

// 一度も読めていない warp.sqlite を開けないときだけ Blocked。形が違う・sqlite3 が無いときは知らせない
func TestBlocked(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		perm bool // 自分で開くと「許可が無い」で断られる
		want bool
	}{
		{"cannot open, no permission", errors.New("exit status 1: Error: unable to open database file"), true, true},
		{"timeout, no permission", errors.New("signal: killed"), true, true},
		{"cannot open, file readable", errors.New("exit status 1: Error: unable to open database file"), false, false},
		{"timeout, file readable", errors.New("signal: killed"), false, false},
		{"locked", errors.New("exit status 5: Error: database is locked"), false, false},
		{"format", fmt.Errorf("%w: no such table: tabs", errFormat), true, false},
		{"no sqlite3", &exec.Error{Name: "sqlite3", Err: exec.ErrNotFound}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _, _, _ := fakeReader(t)
			var logs []string
			r.logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
			r.query = func(string) ([]paneRow, error) { return nil, tc.err }
			r.perm = func(string) bool { return tc.perm }
			r.Lookup([]int{1})
			if got := r.Blocked(); got != tc.want {
				t.Errorf("Blocked = %v, want %v", got, tc.want)
			}
			r.Lookup([]int{1})
			if tc.want && len(logs) != 1 {
				t.Errorf("logs %q, want one line", logs)
			}
			if !tc.want && len(logs) != 0 {
				t.Errorf("logs %q, want none", logs)
			}
		})
	}
}

func TestBlockedRecovers(t *testing.T) {
	r, _, _, db := fakeReader(t)
	var logs []string
	r.logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	good := r.query
	r.query = func(string) ([]paneRow, error) { return nil, os.ErrPermission }
	r.Lookup([]int{1})
	if !r.Blocked() {
		t.Fatal("want blocked")
	}
	if r.Readable() {
		t.Error("want not readable while blocked")
	}
	// 許可されたら（ファイルが変わるか、時間がたって読み直すと）知らせを消す
	r.query = good
	r.now = func() time.Time { return time.Now().Add(retryAfter + time.Second) }
	if got := r.Lookup([]int{1}); got[1].Tab == "" {
		t.Errorf("want tabs after the permission is given, got %v", got)
	}
	if !r.Readable() {
		t.Error("want readable after a successful read")
	}
	if r.Blocked() || len(logs) != 2 {
		t.Errorf("Blocked %v, logs %q", r.Blocked(), logs)
	}
	// 前に読めていれば、あとで開けなくなっても前の結果で座れているので知らせない
	r.query = func(string) ([]paneRow, error) { return nil, os.ErrPermission }
	later := time.Now().Add(time.Hour)
	os.Chtimes(db, later, later)
	r.Lookup([]int{1})
	if r.Blocked() {
		t.Error("want not blocked while the last tabs are still used")
	}
	// Warp の外のセッションだけなら知らせない
	r2, _, _, _ := fakeReader(t)
	r2.query = func(string) ([]paneRow, error) { return nil, os.ErrPermission }
	r2.Lookup([]int{3})
	if r2.Blocked() {
		t.Error("want not blocked without Warp sessions")
	}
}

// 中身の形が違う warp.sqlite は errFormat（許可の知らせを出さない）
func TestQueryFormatError(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 がない")
	}
	db := filepath.Join(t.TempDir(), "warp.sqlite")
	if out, err := exec.Command("sqlite3", db, "create table other (id integer);").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := query(db); !errors.Is(err, errFormat) {
		t.Errorf("err %v, want errFormat", err)
	}
	// sqlite のファイルでないものは、形の違いとは数えない（許可かどうかは permDenied で見る）
	junk := filepath.Join(t.TempDir(), "warp.sqlite")
	os.WriteFile(junk, []byte("not a database, just some text that is long enough to have a header"), 0o644)
	if _, err := query(junk); err == nil || errors.Is(err, errFormat) {
		t.Errorf("err %v, want another error", err)
	}
	if permDenied(junk) || permDenied(filepath.Join(t.TempDir(), "nofile")) {
		t.Error("readable or missing file reported as no permission")
	}
	if os.Getuid() != 0 && runtime.GOOS != "windows" {
		os.Chmod(junk, 0)
		defer os.Chmod(junk, 0o644)
		if !permDenied(junk) {
			t.Error("want no permission for an unreadable file")
		}
	}
}

// 許可が無いと warp.sqlite が見つかりもしない。Warp の置き場所を開けなければ知らせる。セッションが無くなれば消す
func TestBlockedHiddenFile(t *testing.T) {
	r, _, queries, _ := fakeReader(t)
	r.dbs = func() []string { return nil }
	r.shut = func() bool { return true }
	r.Lookup([]int{1})
	if !r.Blocked() || *queries != 0 {
		t.Errorf("Blocked %v queries %d, want true 0", r.Blocked(), *queries)
	}
	r.Lookup(nil)
	if r.Blocked() {
		t.Error("want not blocked after every session closed")
	}
	r.shut = func() bool { return false }
	r.Lookup([]int{1})
	if r.Blocked() {
		t.Error("want not blocked when Warp's folder is simply not there")
	}
}

func TestContainerShut(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("root は読めてしまう・Windows は chmod で読めなくならない")
	}
	home := t.TempDir()
	as := filepath.Join(home, "Library", "Group Containers", "ABC.dev.warp", "Library", "Application Support")
	if err := os.MkdirAll(as, 0o755); err != nil {
		t.Fatal(err)
	}
	r := New(home)
	if r.containerShut() {
		t.Error("readable folder reported as shut")
	}
	os.Chmod(as, 0)
	defer os.Chmod(as, 0o755)
	if !r.containerShut() {
		t.Error("want shut when the folder can't be opened")
	}
}

// 古い置き場所の warp.sqlite だけ読めても、Group Container を開けなければ知らせる。読めたとは言わない
func TestBlockedOldFileReadable(t *testing.T) {
	r, _, _, _ := fakeReader(t)
	r.shut = func() bool { return true }
	r.Lookup([]int{1})
	if !r.Blocked() || r.Readable() {
		t.Errorf("Blocked %v Readable %v, want true false", r.Blocked(), r.Readable())
	}
}

// 許可の確かめが返らない（macOS が聞いている）ときは、待たずに許可が無いと数える
func TestPermCheckDoesNotHang(t *testing.T) {
	r, _, _, _ := fakeReader(t)
	hang := make(chan struct{})
	defer close(hang)
	r.query = func(string) ([]paneRow, error) { return nil, errors.New("signal: killed") }
	r.perm = func(string) bool { <-hang; return false }
	begin := time.Now()
	r.Lookup([]int{1})
	if d := time.Since(begin); d > 3*checkWait {
		t.Fatalf("took %v", d)
	}
	if !r.Blocked() {
		t.Error("want blocked while macOS is asking")
	}
}

// セッションが全部閉じたあとに終わった、前の読み直しの結果は使わない
func TestStaleLookupAfterClose(t *testing.T) {
	r, _, _, _ := fakeReader(t)
	r.sync = false
	release := make(chan struct{})
	r.query = func(string) ([]paneRow, error) { <-release; return nil, os.ErrPermission }
	r.Lookup([]int{1}) // 裏で読み直しが止まっている
	r.Lookup(nil)      // 最後のセッションが閉じた
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r.pub.Lock()
		busy := r.busy
		r.pub.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r.Blocked() {
		t.Error("want not blocked after every session closed")
	}
}

// Warp の置き場所を探すところで止まっても（macOS が許可を聞いている）、待たずに許可が無いと数える
func TestSearchDoesNotHang(t *testing.T) {
	r, _, _, _ := fakeReader(t)
	hang := make(chan struct{})
	defer close(hang)
	r.dbs = func() []string { <-hang; return nil }
	begin := time.Now()
	r.Lookup([]int{1})
	if d := time.Since(begin); d > 3*checkWait {
		t.Fatalf("took %v", d)
	}
	if !r.Blocked() || r.Readable() {
		t.Errorf("Blocked %v Readable %v, want true false", r.Blocked(), r.Readable())
	}
}

// 確かめが返らないあいだ、読み直しのたびに止まった goroutine が増えない
func TestStuckChecksDoNotPileUp(t *testing.T) {
	for _, where := range []string{"search", "perm", "shut"} {
		t.Run(where, func(t *testing.T) {
			r, _, _, _ := fakeReader(t)
			r.sync = false
			hang := make(chan struct{})
			defer close(hang)
			var calls atomic.Int32
			stuck := func() { calls.Add(1); <-hang }
			switch where {
			case "search":
				r.dbs = func() []string { stuck(); return nil }
			case "perm":
				r.query = func(string) ([]paneRow, error) { return nil, errors.New("signal: killed") }
				r.perm = func(string) bool { stuck(); return false }
				r.now = func() time.Time { return time.Now().Add(time.Hour * time.Duration(calls.Load()+1)) } // 毎回読み直す
			case "shut":
				r.shut = func() bool { stuck(); return false }
			}
			for i := 0; i < 4; i++ {
				r.Lookup([]int{1})
				deadline := time.Now().Add(3 * checkWait)
				for time.Now().Before(deadline) {
					r.pub.Lock()
					busy := r.busy
					r.pub.Unlock()
					if !busy {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("started %d stuck checks, want 1", n)
			}
			if !r.Blocked() {
				t.Error("want blocked while the check is stuck")
			}
		})
	}
}

// 前に読めていれば、探すのが遅いだけ（スリープ明け・重いディスク）では知らせない
func TestSlowSearchAfterReadIsNotBlocked(t *testing.T) {
	r, _, _, _ := fakeReader(t)
	r.Lookup([]int{1})
	hang := make(chan struct{})
	defer close(hang)
	r.dbs = func() []string { <-hang; return nil }
	if got := r.Lookup([]int{1}); got[1].Tab == "" {
		t.Errorf("want the last tabs, got %v", got)
	}
	if r.Blocked() || !r.Readable() {
		t.Errorf("Blocked %v Readable %v, want false true", r.Blocked(), r.Readable())
	}
}
