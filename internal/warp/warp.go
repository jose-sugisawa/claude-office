// Package warp は、Claude Code のセッションが Warp のどのタブにいるかを読む。
//
// Warp は、開いているタブとペインを手元の warp.sqlite に保存している。各ペインのシェルには
// WARP_TERMINAL_SESSION_UUID が入るので、セッションのプロセスの環境変数からペインをたどれる。
// sqlite のドライバーは使わず（標準ライブラリだけにするため）、OS に入っている sqlite3 コマンドで読む。
// Warp を使っていない・sqlite3 が無い・Warp の保存の形が変わったときは何も返さない（名前で島を決める今の形に戻る）。
package warp

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Pane は、1つのセッションがいる Warp のタブ。
type Pane struct {
	Tab     string `json:"tab"`               // タブを見分ける印（窓の番号:タブの番号。Warp が保存し直すと変わることがある）
	Title   string `json:"title,omitempty"`   // タブに自分で付けた名前
	Color   string `json:"color,omitempty"`   // タブ色の名前（red・green・yellow・blue・magenta・cyan）
	Focused bool   `json:"focused,omitempty"` // タブの中で今選ばれているペインか
}

// Reader は、プロセスの番号からタブを引く。環境変数は変わらないのでプロセスごとに覚え、
// warp.sqlite は更新時刻と大きさが変わったときだけ読み直す。
type Reader struct {
	home string

	// テストで差し替える
	dbs   func() []string                      // warp.sqlite の候補
	shut  func() bool                          // Warp の置き場所を開けない（macOS の許可が無いと、warp.sqlite が見えもしない）
	perm  func(path string) bool               // sqlite3 が読めなかったファイルを、許可が無くて開けないか
	envOf func(pids []int) map[int]string      // プロセス → WARP_TERMINAL_SESSION_UUID（Warp の外なら ""）
	query func(path string) ([]paneRow, error) // warp.sqlite のペインの一覧

	now  func() time.Time
	sync bool // テスト用：裏で読まず、その場で読む
	logf func(format string, args ...any)

	// pub は画面に返す結果。読み直しは裏で1つずつ（Warp のファイルや ps が待たせても、画面の読み込みは止めない）
	pub     sync.Mutex
	last    map[int]Pane
	busy    bool
	blocked bool // Warp を使っているのに warp.sqlite を開けない（macOS の許可が無いなど）
	read    bool // 今の読み直しで warp.sqlite を読めた（知らせを閉じたことを忘れてよい）
	gen     int  // セッションが無くなるたびに進める（その前に始まった読み直しの結果は使わない）

	mu    sync.Mutex // 読み直しの中身（uuids・dbc・panes）
	uuids map[int]string
	dbc   map[string]*dbCache // warp.sqlite のパス → 読み取り結果
	panes map[string]Pane     // uuid（小文字の16進）→ タブ（全部のファイルをまとめたもの）
	deny  bool                // 読み直しで分かった blocked（pub に写す）
	// 探す・ファイルを開く・置き場所を開くの確かめ。前の回が返っていなければ新しく始めない（止まった goroutine を溜めない）
	searchG, permG, shutG guard
	ok                    bool // 読み直しで、読めたファイルがある（pub に写す）
}

// New は、ホームディレクトリの下の Warp を読む Reader を作る。
func New(home string) *Reader {
	r := &Reader{home: home, envOf: envOf, query: query, now: time.Now, logf: log.Printf, uuids: map[int]string{}}
	r.dbs = r.candidates
	r.shut = r.containerShut
	r.perm = permDenied
	return r
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// waitFor は、裏の読み直しを待つ長さ。これより長くかかれば前の結果を返し、読めたら次の読み込みで使う。
// （macOS がほかのアプリのデータへのアクセスを聞いているあいだ、ファイルの読み取りが止まることがあるため）
const waitFor = 300 * time.Millisecond

// Lookup は、Warp の中で動いているプロセスのタブを返す。分からないプロセスは入れない。
func (r *Reader) Lookup(pids []int) map[int]Pane {
	if r == nil {
		return nil
	}
	if len(pids) == 0 {
		r.pub.Lock()
		r.blocked, r.read = false, false // セッションが無ければ知らせない（Warp のセッションが全部閉じたときに消す）
		r.gen++
		r.pub.Unlock()
		return nil
	}
	if r.sync {
		res := r.lookup(pids)
		r.pub.Lock()
		r.publish(res)
		r.pub.Unlock()
		return res
	}
	r.pub.Lock()
	start := !r.busy
	r.busy = true
	gen := r.gen
	r.pub.Unlock()
	if start {
		done := make(chan struct{})
		go func() {
			res := r.lookup(pids)
			r.pub.Lock()
			if r.gen == gen {
				r.publish(res)
			}
			r.busy = false
			r.pub.Unlock()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(waitFor):
		}
	}
	r.pub.Lock()
	defer r.pub.Unlock()
	var out map[int]Pane
	for _, p := range pids {
		if pn, ok := r.last[p]; ok {
			if out == nil {
				out = map[int]Pane{}
			}
			out[p] = pn
		}
	}
	return out
}

// publish は読み直しの結果を画面向けに写す。読めない・読めるようになったときは、ログに1行だけ書く（pub を持って呼ぶ）。
func (r *Reader) publish(res map[int]Pane) {
	r.last = res
	r.mu.Lock()
	deny, ok := r.deny, r.ok
	r.mu.Unlock()
	r.read = ok
	if deny != r.blocked && r.logf != nil {
		if deny {
			r.logf("Warp のタブを読めません（macOS の「ほかのアプリのデータ」の許可が無いなど）。名前で島を決めます")
		} else {
			r.logf("Warp のタブを読めるようになりました")
		}
	}
	r.blocked = deny
}

// Blocked は、Warp の中のセッションがあるのに warp.sqlite を開けず、タブで島を決められないときに true。
// （中身の形が変わった・sqlite3 が無いときは false。許可で直るときだけ知らせるため）
func (r *Reader) Blocked() bool {
	if r == nil {
		return false
	}
	r.pub.Lock()
	defer r.pub.Unlock()
	return r.blocked
}

// Readable は、最後の読み直しで warp.sqlite を読めたときに true（立ち上げたばかりで、まだ読んでいなければ false）。
func (r *Reader) Readable() bool {
	if r == nil {
		return false
	}
	r.pub.Lock()
	defer r.pub.Unlock()
	return r.read
}

// lookup は、その場で ps と warp.sqlite を読んで引く。
func (r *Reader) lookup(pids []int) map[int]Pane {
	r.mu.Lock()
	defer r.mu.Unlock()

	alive := make(map[int]bool, len(pids))
	var unknown []int
	for _, p := range pids {
		alive[p] = true
		if _, ok := r.uuids[p]; !ok {
			unknown = append(unknown, p)
		}
	}
	if len(unknown) > 0 {
		for p, u := range r.envOf(unknown) {
			r.uuids[p] = u
		}
	}
	for p := range r.uuids {
		if !alive[p] {
			delete(r.uuids, p) // 閉じたプロセス（同じ番号が別のプロセスに使われたときに古い値を使わないように）
		}
	}

	anyWarp := false
	for _, p := range pids {
		if r.uuids[p] != "" {
			anyWarp = true
			break
		}
	}
	if !anyWarp {
		r.deny, r.ok = false, false
		return nil
	}
	r.reload()

	out := map[int]Pane{}
	for _, p := range pids {
		if pn, ok := r.panes[r.uuids[p]]; ok && r.uuids[p] != "" {
			out[p] = pn
		}
	}
	return out
}

// retryAfter は、読めなかったファイルを、変わっていなくても読み直すまでの間。
// （許可の確認中に時間切れになり、あとで許可したときにも戻るように。読み込みのたびに sqlite3 を起動し続けないように）
const retryAfter = time.Minute

// dbCache は warp.sqlite 1つ分の読み取り結果。
type dbCache struct {
	stamp    string
	panes    map[string]Pane
	failedAt time.Time // 最後に読めなかった時刻（読めたらゼロ）
	denied   bool      // 最後の読み取りで、ファイルを開けなかった（許可が無い・許可の確認で時間切れ）
}

// reload は、warp.sqlite（Stable と Preview の両方を開いていれば全部）のうち変わったものだけ読み直す。
// 読めなかったファイルは前の結果を使い、ほかのファイルはそのまま読む。
func (r *Reader) reload() {
	// 探す・大きさを見るのも、macOS が許可を聞いているあいだは止まるので、待つのは checkWait まで。
	// 待ちきれなければ許可が無いと数え、前に読めたタブはそのまま使う
	type found struct{ paths, stamps []string }
	ch := make(chan found, 1)
	if !r.searchG.do(func() {
		p, s := stamps(r.dbs())
		ch <- found{p, s}
	}) {
		// 前に読めたファイルがあれば、スリープ明けなどで遅いだけかもしれないので、前の判断のまま
		for _, c := range r.dbc {
			if c.panes != nil {
				return
			}
		}
		r.deny, r.ok = true, false
		return
	}
	f := <-ch
	paths, stamps := f.paths, f.stamps
	if r.dbc == nil {
		r.dbc = map[string]*dbCache{}
	}
	keep := map[string]bool{}
	for i, path := range paths {
		keep[path] = true
		c := r.dbc[path]
		if c == nil {
			c = &dbCache{}
			r.dbc[path] = c
		}
		if c.stamp == stamps[i] && (c.failedAt.IsZero() || r.now().Sub(c.failedAt) < retryAfter) {
			continue
		}
		c.stamp = stamps[i]
		rows, err := r.query(path)
		if err != nil {
			c.failedAt = r.now()
			// 許可が無いかは、自分でファイルを開いて確かめる（sqlite3 の「開けない」「時間切れ」は、ほかのわけでも出るため）
			c.denied = !errors.Is(err, errFormat) && !errors.Is(err, exec.ErrNotFound) && r.perm != nil && r.permG.check(func() bool { return r.perm(path) })
			continue
		}
		c.failedAt = time.Time{}
		c.denied = false
		c.panes = map[string]Pane{}
		for _, row := range rows {
			u := strings.ToLower(row.UUID)
			if !uuidRe.MatchString(u) {
				continue
			}
			c.panes[u] = Pane{
				Tab:     fmt.Sprintf("%08x:%d:%d", fnv32(path), row.Window, row.Tab), // Stable と Preview を分ける（ファイルが増えても変わらない印）
				Title:   oneLine(row.Title),
				Color:   colorName(row.Color),
				Focused: row.Focused != 0,
			}
		}
	}
	for path := range r.dbc {
		if !keep[path] {
			delete(r.dbc, path)
		}
	}
	// 一度も読めていないファイルが開けないときだけ知らせる（前に読めていれば、その結果で座っている）
	// Group Container を開けないのに、そこのファイルを1つも読めていなければ知らせる
	// （前の置き場所に古い warp.sqlite が残っていて、それだけ読めるときも）
	shut := r.shut != nil && r.shutG.check(r.shut)
	r.deny, r.ok = false, false
	inGroup := false
	for _, path := range paths {
		c := r.dbc[path]
		if c.denied && c.panes == nil {
			r.deny = true
		}
		if c.failedAt.IsZero() && c.panes != nil {
			r.ok = true
			if strings.Contains(path, string(filepath.Separator)+"Group Containers"+string(filepath.Separator)) {
				inGroup = true
			}
		}
	}
	if shut && !inGroup {
		r.deny = true
	}
	r.ok = r.ok && !r.deny // 読めないものが残っていれば「読めた」とは言わない（閉じた知らせを忘れない）
	r.panes = map[string]Pane{}
	for _, path := range paths {
		for u, pn := range r.dbc[path].panes {
			r.panes[u] = pn
		}
	}
}

// containerShut は、macOS で Warp の Group Container があるのに、中を開けないときに true。
// （許可が無いと、中の warp.sqlite は探しても見つからず、sqlite3 も呼ばれないため、ここで見る）
func (r *Reader) containerShut() bool {
	dirs, _ := filepath.Glob(filepath.Join(r.home, "Library", "Group Containers", "*.dev.warp"))
	for _, d := range dirs {
		if _, err := os.ReadDir(filepath.Join(d, "Library", "Application Support")); errors.Is(err, fs.ErrPermission) {
			return true
		}
	}
	return false
}

// candidates は、warp.sqlite がありそうな場所（macOS・Linux。Stable と Preview）。
func (r *Reader) candidates() []string {
	var out []string
	for _, g := range []string{
		filepath.Join(r.home, "Library", "Group Containers", "*.dev.warp", "Library", "Application Support", "dev.warp.Warp-*", "warp.sqlite"),
		filepath.Join(r.home, "Library", "Application Support", "dev.warp.Warp-*", "warp.sqlite"),
		filepath.Join(stateHome(r.home), "warp-terminal*", "warp.sqlite"),
	} {
		m, _ := filepath.Glob(g)
		out = append(out, m...)
	}
	return out
}

func fnv32(s string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return h.Sum32()
}

func stateHome(home string) string {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return d
	}
	return filepath.Join(home, ".local", "state")
}

// stamps は、あるファイルを並びをそろえて返し、ファイルごとに更新時刻と大きさ（-wal も含めた印）を付ける。
func stamps(paths []string) ([]string, []string) {
	sort.Strings(paths)
	var out, st []string
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		s := fmt.Sprintf("%d|%d", fi.ModTime().UnixNano(), fi.Size())
		if wi, err := os.Stat(p + "-wal"); err == nil {
			s += fmt.Sprintf("|%d|%d", wi.ModTime().UnixNano(), wi.Size())
		}
		out, st = append(out, p), append(st, s)
	}
	return out, st
}

// paneRow は warp.sqlite の1行。
type paneRow struct {
	UUID    string
	Window  int64
	Tab     int64
	Title   string
	Color   string
	Focused int
}

// 文字は16進で出す（区切りや改行が入っていても行が崩れないように。-json は sqlite3 3.33 からなので使わない）
const paneSQL = `select lower(hex(t.uuid)), b.window_id, n.tab_id,
 hex(ifnull(b.custom_title,'')), hex(ifnull(b.color,'')), ifnull(l.is_focused,0)
 from terminal_panes t join pane_nodes n on n.id = t.id join tabs b on b.id = n.tab_id
 join pane_leaves l on l.pane_node_id = t.id;`

// checkWait は、許可の確かめ（ファイル・フォルダーを開く）を待つ長さ。ふつうはすぐ返る。
// 返らないのは macOS が許可を聞いているあいだなので、許可が無いと数える（読み直しを止めないように）
const checkWait = time.Second

// guard は、1つの確かめを同時に1つだけ走らせる。
type guard struct{ running atomic.Bool }

// do は f を始め、checkWait までに終われば true。前の回がまだ返っていない・待ちきれなかったときは false（f は始めないか、裏で続く）。
func (g *guard) do(f func()) bool {
	if !g.running.CompareAndSwap(false, true) {
		return false
	}
	done := make(chan struct{})
	go func() {
		defer g.running.Store(false)
		f()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(checkWait):
		return false
	}
}

// check は f の答えを返す。待ちきれなければ true（macOS が許可を聞いているあいだなので、許可が無いと数える）。
func (g *guard) check(f func() bool) bool {
	var v atomic.Bool
	if !g.do(func() { v.Store(f()) }) {
		return true
	}
	return v.Load()
}

// permDenied は、ファイルを開くと「許可が無い」で断られるときに true。
func permDenied(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	f.Close()
	return false
}

// errFormat は、warp.sqlite は開けたが、中身が思っている形ではないとき（Warp の保存の形が変わった）。
var errFormat = errors.New("warp.sqlite の形が思っているものと違います")

func query(path string) ([]paneRow, error) {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// 読むだけで開く。Warp が書いている途中なら少し待つ
	out, err := exec.CommandContext(ctx, bin, "-readonly", "-batch", "-noheader", "-list", "-separator", "|", "-cmd", ".timeout 500", path, paneSQL).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ctx.Err() == nil {
			msg := bytes.TrimSpace(ee.Stderr)
			if bytes.Contains(msg, []byte("no such table")) || bytes.Contains(msg, []byte("no such column")) {
				return nil, fmt.Errorf("%w: %s", errFormat, msg)
			}
			return nil, fmt.Errorf("%v: %s", err, msg)
		}
		return nil, err
	}
	rows, err := parseRows(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	return rows, nil
}

func parseRows(b []byte) ([]paneRow, error) {
	var rows []paneRow
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Split(line, "|")
		if len(f) != 6 {
			return nil, fmt.Errorf("warp.sqlite: 思っていない行 %q", line)
		}
		var row paneRow
		var err error
		row.UUID = f[0]
		if row.Window, err = strconv.ParseInt(f[1], 10, 64); err != nil {
			return nil, err
		}
		if row.Tab, err = strconv.ParseInt(f[2], 10, 64); err != nil {
			return nil, err
		}
		for i, dst := range []*string{&row.Title, &row.Color} {
			t, err := hex.DecodeString(f[3+i])
			if err != nil {
				return nil, err
			}
			*dst = string(t)
		}
		if row.Focused, err = strconv.Atoi(f[5]); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

var colorRe = regexp.MustCompile(`(?m)^\s*Color:\s*([A-Za-z]+)\s*$`)

// colorName は、Warp がタブ色を書いた形（"---\nColor: magenta\n"）から色の名前を取り出す。知らない色は空。
func colorName(s string) string {
	m := colorRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	switch c := strings.ToLower(m[1]); c {
	case "red", "green", "yellow", "blue", "magenta", "cyan":
		return c
	}
	return ""
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

// parseEnv は `ps eww -o pid=,command=` の出力から、プロセスごとの WARP_TERMINAL_SESSION_UUID を取り出す。
// 出力に出てきたのに値が無いプロセスは ""（Warp の外）にする。
func parseEnv(out []byte) map[int]string {
	res := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(f[0], "%d", &pid); err != nil || pid <= 0 {
			continue
		}
		u, mux := "", false
		for _, w := range f[1:] {
			if v, ok := strings.CutPrefix(w, "WARP_TERMINAL_SESSION_UUID="); ok {
				if v = strings.ToLower(v); uuidRe.MatchString(v) {
					u = v
				}
			}
			// tmux・screen・zellij の中は、始めたペインの値を引き継いだまま別のタブや端末から開き直せるので、Warp のタブを当てにしない
			if strings.HasPrefix(w, "TMUX=") || strings.HasPrefix(w, "STY=") || strings.HasPrefix(w, "ZELLIJ=") {
				mux = true
			}
		}
		if mux {
			u = ""
		}
		res[pid] = u
	}
	return res
}
