// Package session は、手元で動いている Claude Code のセッションを ~/.claude から読み、画面に出す1人ずつにする。
package session

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jose-sugisawa/claude-office/internal/boss"
	"github.com/jose-sugisawa/claude-office/internal/claudehome"
	"github.com/jose-sugisawa/claude-office/internal/warp"
)

// Member は画面に出す1人（1つの Claude セッション）。
type Member struct {
	Key     string          `json:"key"`            // sessionId
	Name    string          `json:"name"`           // claude -n で付けた係名（なければ Claude Code が付けた名前）
	Status  string          `json:"status"`         // busy / idle / waiting（許可などの確認待ち）は Claude Code が書いたまま
	Since   int64           `json:"since"`          // 今の状態になった時刻（ミリ秒）
	Line    string          `json:"line"`           // 最後の返事の1行目
	Excerpt string          `json:"excerpt"`        // 最後の返事の頭の数行（カードに出す）
	Dir     string          `json:"dir"`            // 作業ディレクトリの名前
	Cwd     string          `json:"cwd"`            // 作業ディレクトリ（ホームは ~）
	Named   bool            `json:"named"`          // claude -n や /rename で名前を付けたか（false は自動の名前）
	Waiting string          `json:"waiting"`        // status が waiting のとき、何を待っているか（permission など）
	Ctx     *claudehome.Ctx `json:"ctx"`            // コンテキストの使用率（ステータスラインが書いたもの。まだ無ければ null）
	Asked   *boss.Ask       `json:"asked"`          // いちばん新しい指示がボスから届いたものなら、その指示（人が次に指示したら null）
	Warp    *warp.Pane      `json:"warp,omitempty"` // Warp の中で動いていれば、いるタブ（同じタブの人を同じ島に座らせる）
}

func (w *Watcher) ctxOf(sessionID string) *claudehome.Ctx {
	path, ok := claudehome.CtxPath(claudehome.Office(w.root), sessionID)
	if !ok {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var c claudehome.Ctx
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	return &c
}

// sessionFile は ~/.claude/sessions/<pid>.json のうち使うところ。
type sessionFile struct {
	PID             int    `json:"pid"`
	SessionID       string `json:"sessionId"`
	Name            string `json:"name"`
	NameSource      string `json:"nameSource"`
	WaitingFor      string `json:"waitingFor"`
	Status          string `json:"status"`
	Cwd             string `json:"cwd"`
	StartedAt       int64  `json:"startedAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	StatusUpdatedAt int64  `json:"statusUpdatedAt"`
}

type logCache struct {
	path    string
	size    int64
	line    string
	excerpt string
	asked   *boss.Ask
}

// Watcher は呼ばれるたびに sessions を読み直す。閉じた人は次に読んだときから出さない（退出させる手間をなくすため）。
type Watcher struct {
	root string // ~/.claude

	mu   sync.Mutex
	logs map[string]logCache // sessionId ごとの会話ログの読み取り結果
	warp *warp.Reader        // nil なら Warp のタブを見ない
}

// userHome は Warp を探すホーム。CLAUDE_CONFIG_DIR で ~/.claude を動かしていても本当のホームを見る
func userHome(root string) string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return filepath.Dir(root)
}

// NewWatcher は root（~/.claude）を読む Watcher を作る。
func NewWatcher(root string) *Watcher {
	return &Watcher{root: root, logs: map[string]logCache{}, warp: warp.New(userHome(root))}
}

// WarpBlocked は、Warp の中のセッションがあるのに、Warp のタブを読めない（macOS の許可が無いなど）ときに true。
// 知らせの文は macOS の許可の直し方なので、macOS のときだけ。
func (w *Watcher) WarpBlocked() bool {
	return w != nil && runtime.GOOS == "darwin" && w.warp.Blocked()
}

// WarpReadable は、最後の読み直しで Warp のタブを読めたときに true。
func (w *Watcher) WarpReadable() bool {
	return w != nil && w.warp.Readable()
}

// Snapshot は、動いている人を名前の順に返す。
func (w *Watcher) Snapshot() []Member {
	out, pids := w.read()
	// Warp のタブは ps と sqlite3 を待つことがあるので、ログの読み取りのロックの外で引く（Reader は自分でロックする）
	if tabs := w.warp.Lookup(pids); len(tabs) > 0 {
		for i := range out {
			if p, ok := tabs[pids[i]]; ok {
				out[i].Warp = &p
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// read は、動いている人と、それぞれのプロセスの番号を返す（並びは決めない）。
func (w *Watcher) read() ([]Member, []int) {
	w.mu.Lock()
	defer w.mu.Unlock()

	files, _ := filepath.Glob(filepath.Join(w.root, "sessions", "*.json"))
	var out []Member
	var pids []int
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var s sessionFile
		if json.Unmarshal(b, &s) != nil || s.SessionID == "" || !processAlive(s.PID) {
			continue
		}
		log := w.lastReplyOf(s.SessionID)
		m := Member{
			Key:     s.SessionID,
			Name:    s.Name,
			Status:  s.Status,
			Since:   firstNonZero(s.StatusUpdatedAt, s.UpdatedAt, s.StartedAt),
			Line:    log.line,
			Excerpt: log.excerpt,
			Dir:     filepath.Base(s.Cwd),
			Cwd:     tildePath(s.Cwd, filepath.Dir(w.root)),
			Named:   s.NameSource == "user",
			Waiting: s.WaitingFor,
			Ctx:     w.ctxOf(s.SessionID),
			Asked:   log.asked,
		}
		if m.Name == "" {
			m.Name = m.Dir
		}
		out = append(out, m)
		pids = append(pids, s.PID)
	}
	return out, pids
}

// lastReplyOf は会話ログの末尾から、最後の返事の1行目と頭の数行、いちばん新しい指示がボスからかを返す。
// ファイルの大きさが変わらなければ前の結果を使う。
func (w *Watcher) lastReplyOf(sessionID string) logCache {
	c := w.logs[sessionID]
	if c.path == "" {
		if !claudehome.ValidSessionID(sessionID) { // ファイル名と Glob に使うので、* や ../ を含む ID は読まない
			return c
		}
		found, _ := filepath.Glob(filepath.Join(w.root, "projects", "*", sessionID+".jsonl"))
		if len(found) == 0 {
			return c
		}
		c.path = found[0]
	}
	st, err := os.Stat(c.path)
	if err != nil || st.Size() == c.size {
		return c
	}
	f, err := os.Open(c.path)
	if err != nil {
		return c
	}
	defer f.Close()
	const tail = 512 << 10
	if st.Size() > tail {
		f.Seek(st.Size()-tail, io.SeekStart)
	}
	data, _ := io.ReadAll(f)
	text := lastReply(data)
	c.size, c.line, c.excerpt, c.asked = st.Size(), firstLine(text), excerpt(text), lastAsk(data)
	w.logs[sessionID] = c
	return c
}

// lastAsk は会話ログの末尾から、いちばん新しい指示（人の発言として記録されたもの）を探し、
// それがボスから届いたメッセージならその指示を返す。人が打った指示やほかのセッションからなら nil。
// ツールの結果・スラッシュコマンド・裏の作業の知らせは指示ではないので飛ばす。
func lastAsk(data []byte) *boss.Ask {
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"type":"user"`)) {
			continue
		}
		var e struct {
			Type             string    `json:"type"`
			IsSidechain      bool      `json:"isSidechain"`
			IsMeta           bool      `json:"isMeta"`
			IsCompactSummary bool      `json:"isCompactSummary"`
			Timestamp        time.Time `json:"timestamp"`
			Message          struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &e) != nil || e.Type != "user" || e.IsSidechain || e.IsMeta || e.IsCompactSummary {
			continue
		}
		text, ok := promptText(e.Message.Content)
		if !ok {
			continue
		}
		if line, ok := boss.Parse(text); ok {
			return &boss.Ask{At: e.Timestamp.UnixMilli(), Line: line}
		}
		return nil
	}
	return nil
}

// promptText は user の行が指示ならその文を返す（ツールの結果・スラッシュコマンド・裏の作業の知らせは ok=false）。
func promptText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blocks) != nil {
			return "", false
		}
		for _, b := range blocks {
			if b.Type == "tool_result" {
				return "", false
			}
			if b.Type == "text" && s == "" {
				s = b.Text
			}
		}
	}
	t := strings.TrimSpace(s)
	for _, p := range []string{"<command-", "<local-command-", "<task-notification", "<system-reminder", "<bash-", "[Request interrupted"} {
		if strings.HasPrefix(t, p) {
			return "", false
		}
	}
	return s, t != ""
}

// lastReply は会話ログ（JSON Lines）の末尾から、Claude の最後の文章の返事を探して返す。
func lastReply(data []byte) string {
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &e) != nil || e.Type != "assistant" || e.IsSidechain {
			continue
		}
		if t := textOf(e.Message.Content); firstLine(t) != "" {
			return t
		}
	}
	return ""
}

func textOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// cleanLine は1行から Markdown の飾り（太字・コード・見出し・箇条書き）を外す。
func cleanLine(l string) string {
	l = strings.NewReplacer("**", "", "`", "").Replace(l)
	l = strings.TrimSpace(l)
	if h := strings.TrimLeft(l, "#"); h != l && strings.HasPrefix(h, " ") { // 見出しの # だけ外す（#259 は残す）
		l = h
	}
	l = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(l), "- "), "* ")
	return strings.TrimSpace(l)
}

// firstLine は通知（claude-notify.sh）と同じく、飾りを外した最初の行を60文字までにする。
func firstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if l = cleanLine(l); l != "" {
			return cut(l, 60)
		}
	}
	return ""
}

// excerpt はカードに出す頭の数行（空行とコードの囲みを除いて8行・400文字まで）。
func excerpt(text string) string {
	var out []string
	n := 0
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			continue
		}
		if l = cleanLine(l); l == "" {
			continue
		}
		l = cut(l, 400-n)
		out = append(out, l)
		n += utf8.RuneCountInString(l)
		if len(out) == 8 || n >= 400 {
			break
		}
	}
	return strings.Join(out, "\n")
}

func cut(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}

func tildePath(p, home string) string {
	if home != "" && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func firstNonZero(vs ...int64) int64 {
	for _, v := range vs {
		if v != 0 {
			return v
		}
	}
	return 0
}
