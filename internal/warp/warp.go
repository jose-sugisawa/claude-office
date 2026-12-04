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
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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
	envOf func(pids []int) map[int]string      // プロセス → WARP_TERMINAL_SESSION_UUID（Warp の外なら ""）
	query func(path string) ([]paneRow, error) // warp.sqlite のペインの一覧

	mu    sync.Mutex
	uuids map[int]string
	stamp string
	panes map[string]Pane // uuid（小文字の16進）→ タブ
}

// New は、ホームディレクトリの下の Warp を読む Reader を作る。
func New(home string) *Reader {
	r := &Reader{home: home, envOf: envOf, query: query, uuids: map[int]string{}}
	r.dbs = r.candidates
	return r
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Lookup は、Warp の中で動いているプロセスのタブを返す。分からないプロセスは入れない。
func (r *Reader) Lookup(pids []int) map[int]Pane {
	if r == nil || len(pids) == 0 {
		return nil
	}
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

// reload は、いちばん新しい warp.sqlite が変わっていれば読み直す。
func (r *Reader) reload() {
	path, stamp := newest(r.dbs())
	if path == "" {
		r.panes, r.stamp = nil, ""
		return
	}
	if stamp == r.stamp {
		return
	}
	rows, err := r.query(path)
	if err != nil {
		// 書き込みの途中などで読めなかったときは、前の結果のまま次に読み直す
		return
	}
	panes := make(map[string]Pane, len(rows))
	for _, row := range rows {
		u := strings.ToLower(row.UUID)
		if !uuidRe.MatchString(u) {
			continue
		}
		panes[u] = Pane{
			Tab:     fmt.Sprintf("%d:%d", row.Window, row.Tab),
			Title:   oneLine(row.Title),
			Color:   colorName(row.Color),
			Focused: row.Focused != 0,
		}
	}
	r.panes, r.stamp = panes, stamp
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

func stateHome(home string) string {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return d
	}
	return filepath.Join(home, ".local", "state")
}

// newest は、更新がいちばん新しいファイルと、その更新時刻・大きさ（-wal も含めた印）を返す。
func newest(paths []string) (string, string) {
	best, bestAt, stamp := "", time.Time{}, ""
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		at, s := fi.ModTime(), fmt.Sprintf("%s|%d|%d", p, fi.ModTime().UnixNano(), fi.Size())
		if wi, err := os.Stat(p + "-wal"); err == nil {
			if wi.ModTime().After(at) {
				at = wi.ModTime()
			}
			s += fmt.Sprintf("|%d|%d", wi.ModTime().UnixNano(), wi.Size())
		}
		if best == "" || at.After(bestAt) {
			best, bestAt, stamp = p, at, s
		}
	}
	return best, stamp
}

// paneRow は sqlite3 -json の1行。
type paneRow struct {
	UUID    string `json:"uuid"`
	Window  int64  `json:"win"`
	Tab     int64  `json:"tab"`
	Title   string `json:"title"`
	Color   string `json:"color"`
	Focused int    `json:"focused"`
}

const paneSQL = `select lower(hex(t.uuid)) as uuid, b.window_id as win, n.tab_id as tab,
 ifnull(b.custom_title,'') as title, ifnull(b.color,'') as color, l.is_focused as focused
 from terminal_panes t join pane_nodes n on n.id = t.id join tabs b on b.id = n.tab_id
 join pane_leaves l on l.pane_node_id = t.id;`

func query(path string) ([]paneRow, error) {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// 読むだけで開く。Warp が書いている途中なら少し待つ
	out, err := exec.CommandContext(ctx, bin, "-readonly", "-json", "-cmd", ".timeout 500", path, paneSQL).Output()
	if err != nil {
		return nil, err
	}
	return parseRows(out)
}

func parseRows(b []byte) ([]paneRow, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, nil // 行が無いと sqlite3 は何も出さない
	}
	var rows []paneRow
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, err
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
		u := ""
		for _, w := range f[1:] {
			if v, ok := strings.CutPrefix(w, "WARP_TERMINAL_SESSION_UUID="); ok {
				if v = strings.ToLower(v); uuidRe.MatchString(v) {
					u = v
				}
			}
		}
		res[pid] = u
	}
	return res
}
