// Package review は、ボスのレビューの記録（reviews.json）を読み、確かめ、書く。
// ボスが係の出したものをレビューするたびに1件書き、オフィスはそれを読んで係の段（見習い・職人・親方・名人）を出す。
// オフィスが書くのは、ボスが代わりに決めたことを人が「戻す」で取り消した1行だけ。ボスがそれを読んで係に伝える。
// オフィスは Claude を呼ばず、どのセッションにも直接は送らない（判断箱と同じ）。
package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jose-sugisawa/claude-office/internal/atomicfile"
)

// 記録の種類。
const (
	KindReview = "review" // ボスのレビュー
	KindRevert = "revert" // 人が画面で「戻す」を押した（ref に元のレビューの id）
)

// レビューの結果。
const (
	OK  = "ok"  // 直しなしで通った（一発で通った）
	Fix = "fix" // 直しを返した
)

// Record は reviews.json の1行。
type Record struct {
	ID     string `json:"id"`
	At     string `json:"at"`   // RFC 3339
	Role   string `json:"role"` // 係のセッション名（app@review など）
	Kind   string `json:"kind"`
	Result string `json:"result,omitempty"` // review のときだけ
	Title  string `json:"title,omitempty"`
	// ボスが人の代わりに決めたもの。likelihood・basis・undo はそのときだけ
	DecidedByBoss bool   `json:"decided_by_boss,omitempty"`
	Likelihood    int    `json:"likelihood,omitempty"` // 人が OK と言う見込み（%）
	Basis         string `json:"basis,omitempty"`      // 見込みの根拠
	Undo          string `json:"undo,omitempty"`       // 戻すときにすること
	Ref           string `json:"ref,omitempty"`        // revert のとき、元のレビューの id
	Relayed       bool   `json:"relayed,omitempty"`    // revert のとき、ボスが係に伝えたか
}

// File は reviews.json の中身。
type File struct {
	Reviews []Record `json:"reviews"`
}

// Step は段の上がる条件。Likelihood は、ボスが人の代わりに決めてよい見込みの下限（見習いは 0 = 決めない）。
// オフィスが判断するのではなく、ボスの決まりの説明として画面と README に出す。
type Step struct {
	Reviews    int `json:"reviews"`    // これまでのレビューの数
	Pct        int `json:"pct"`        // 直近 Window 件で一発で通った割合（%）
	Likelihood int `json:"likelihood"` // ボスが代わりに決めてよい見込み（%）
}

// Steps は4つの段（見習い・職人・親方・名人）。条件は固定（設定は増やさない）。
var Steps = []Step{
	{0, 0, 0},
	{10, 70, 80},
	{30, 80, 70},
	{60, 90, 60},
}

// Window は、割合と「戻された」を数える直近のレビューの数。
const Window = 20

// Status は係1人の今の段と、次の段までの数。
type Status struct {
	Level    int `json:"level"`    // 0 見習い・1 職人・2 親方・3 名人
	Reviews  int `json:"reviews"`  // これまでのレビューの数
	Window   int `json:"window"`   // 直近の何件で見たか（Window 件未満なら全部）
	OK       int `json:"ok"`       // そのうち一発で通った数
	Reverted int `json:"reverted"` // そのうち戻された数
	ClearIn  int `json:"clear_in"` // 戻された件が直近から抜けるまで、あと何件のレビューか（0 なら無い）
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)

// 文字数の上限（貼り付けすぎでファイルが大きくならないように）。
const (
	maxRole  = 80
	maxTitle = 200
	maxText  = 400
)

// Store は reviews.json を1つのプロセスの中で順番に読み書きする。
type Store struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}

// NewStore は path の記録を開く（ファイルが無ければ空として読む）。
func NewStore(path string) *Store { return &Store{path: path, now: time.Now} }

// Load は記録を読む。
func (s *Store) Load() (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read()
}

// Put はレビューを足すか、同じ id のレビューを置き換える（ボスが書く）。revert はここでは受けない。
func (s *Store) Put(in []Record) error {
	for i := range in {
		if err := clean(&in[i]); err != nil {
			return fmt.Errorf("%d 番目の記録：%w", i+1, err)
		}
	}
	return s.update(func(f *File) error {
		at := map[string]int{}
		reverted := map[string]bool{}
		for i, r := range f.Reviews {
			at[r.ID] = i
			if r.Kind == KindRevert {
				reverted[r.Ref] = true
			}
		}
		for _, r := range in {
			i, ok := at[r.ID]
			switch {
			case ok && f.Reviews[i].Kind != KindReview:
				return fmt.Errorf("%s：その id は「戻す」の記録です", r.ID)
			case ok && reverted[r.ID]: // 戻したあとに中身（係など）を変えると、戻すが別の係に効いてしまう
				return fmt.Errorf("%s：もう戻されたレビューは置き換えられません", r.ID)
			case ok:
				f.Reviews[i] = r
			default:
				at[r.ID] = len(f.Reviews)
				f.Reviews = append(f.Reviews, r)
			}
		}
		return nil
	})
}

// Revert は、ボスが代わりに決めたレビュー ref を人が戻したことを書く（画面から）。
// 戻せるのはボスが代わりに決めたものだけで、1件につき1回。
func (s *Store) Revert(ref string) (Record, error) {
	var out Record
	err := s.update(func(f *File) error {
		var src *Record
		for i := range f.Reviews {
			r := &f.Reviews[i]
			if r.Kind == KindRevert && r.Ref == ref {
				return errors.New("もう戻してあります")
			}
			if r.Kind == KindReview && r.ID == ref {
				src = r
			}
		}
		if src == nil {
			return errors.New("その記録はありません")
		}
		if !src.DecidedByBoss {
			return errors.New("ボスが代わりに決めたものだけ戻せます")
		}
		out = Record{ID: revertID(ref), At: s.now().Format(time.RFC3339), Role: src.Role, Kind: KindRevert, Ref: ref, Title: src.Title}
		f.Reviews = append(f.Reviews, out)
		return nil
	})
	return out, err
}

// revertID は「戻す」の記録の id。切ると別のレビューと重なるので切らない（80 文字の決まりはボスが書く id だけ）。
func revertID(ref string) string { return "revert:" + ref }

// MarkRelayed は、ボスが係に伝え終えた「戻す」に印を付ける（ids は revert の記録の id）。
func (s *Store) MarkRelayed(ids []string) error {
	done := map[string]bool{}
	for _, id := range ids {
		done[id] = true
	}
	return s.update(func(f *File) error {
		for i := range f.Reviews {
			if f.Reviews[i].Kind == KindRevert && done[f.Reviews[i].ID] {
				f.Reviews[i].Relayed = true
			}
		}
		return nil
	})
}

func (s *Store) update(fn func(*File) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	if err := fn(&f); err != nil {
		return err
	}
	out, _ := json.MarshalIndent(f, "", " ")
	return atomicfile.Write(s.path, append(out, '\n'))
}

func (s *Store) read() (File, error) {
	var f File
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("reviews.json が JSON として読めません: %w", err)
	}
	for i := range f.Reviews { // 手で書いた記録で kind が無ければレビューとして読む
		if f.Reviews[i].Kind == "" {
			f.Reviews[i].Kind = KindReview
		}
	}
	return f, nil
}

// clean はボスが書くレビューを確かめ、空白を落とす。
func clean(r *Record) error {
	r.ID, r.Role, r.Title = strings.TrimSpace(r.ID), strings.TrimSpace(r.Role), strings.TrimSpace(r.Title)
	r.Basis, r.Undo = strings.TrimSpace(r.Basis), strings.TrimSpace(r.Undo)
	if !idRe.MatchString(r.ID) {
		return fmt.Errorf("id %q は英数字と . _ : - の80文字までにしてください", r.ID)
	}
	if strings.HasPrefix(r.ID, "revert:") {
		return fmt.Errorf("%s：revert: で始まる id はオフィスが使います", r.ID)
	}
	if r.Kind == "" {
		r.Kind = KindReview
	}
	if r.Kind != KindReview {
		return fmt.Errorf("%s：kind は review です（revert は画面の「戻す」だけが書きます）", r.ID)
	}
	if r.Result != OK && r.Result != Fix {
		return fmt.Errorf("%s：result は ok か fix です", r.ID)
	}
	if r.Role == "" || utf8.RuneCountInString(r.Role) > maxRole {
		return fmt.Errorf("%s：role は1〜%d文字です", r.ID, maxRole)
	}
	t, err := time.Parse(time.RFC3339, r.At)
	if err != nil {
		return fmt.Errorf("%s：at は 2026-12-14T10:42:00+09:00 の形です", r.ID)
	}
	r.At = t.Format(time.RFC3339)
	if utf8.RuneCountInString(r.Title) > maxTitle || utf8.RuneCountInString(r.Basis) > maxText || utf8.RuneCountInString(r.Undo) > maxText {
		return fmt.Errorf("%s：title は %d 文字、basis と undo は %d 文字までです", r.ID, maxTitle, maxText)
	}
	if r.DecidedByBoss && r.Title == "" {
		return fmt.Errorf("%s：ボスが代わりに決めたものには title が要ります（一覧に出すため）", r.ID)
	}
	if r.Likelihood < 0 || r.Likelihood > 100 {
		return fmt.Errorf("%s：likelihood は 0〜100 です", r.ID)
	}
	if r.DecidedByBoss && r.Likelihood < 1 {
		return fmt.Errorf("%s：ボスが代わりに決めたものには likelihood（1〜100）が要ります", r.ID)
	}
	if r.DecidedByBoss && r.Result != OK {
		return fmt.Errorf("%s：ボスが代わりに決めたものは result: ok です（直しを返したものは決めていないため）", r.ID)
	}
	if !r.DecidedByBoss {
		r.Likelihood, r.Basis, r.Undo = 0, "", ""
	}
	r.Ref, r.Relayed = "", false
	return nil
}

// RoleKey は係の名前を比べる形（前後の空白を落とし、小文字）。画面のセッション名もこの形で突き合わせる。
func RoleKey(role string) string { return strings.ToLower(strings.TrimSpace(role)) }

// Levels は記録を古い順に読み直して、係ごとの段を決める（段は保存しない。同じ記録からはいつでも同じ段になる）。
//   - レビュー1件ごとに、次の段の条件（件数・直近の一発で通った割合・直近に戻された 0 件）を見て、満たせば1段だけ上げる
//   - 「戻す」が来たら1段下げる（見習いより下はない）。戻された件は直近に残るので、その間は上がらない
//   - 何もしない日が続いても下がらない
//
// ボス（boss・boss@…）は段を持たない。
func Levels(f File) map[string]Status {
	type ev struct {
		t   time.Time
		i   int
		rec Record
	}
	evs := make([]ev, 0, len(f.Reviews))
	reviewAt := map[string]time.Time{}
	for _, r := range f.Reviews {
		if t, err := time.Parse(time.RFC3339, r.At); err == nil && r.Kind != KindRevert {
			if _, dup := reviewAt[r.ID]; !dup {
				reviewAt[r.ID] = t
			}
		}
	}
	for i, r := range f.Reviews {
		t, err := time.Parse(time.RFC3339, r.At)
		if err != nil {
			continue
		}
		// 戻すは元のレビューより後に効かせる（ボスが先の時刻を書いても、戻すが先に並んで消えないように）
		if rt, ok := reviewAt[r.Ref]; r.Kind == KindRevert && ok && !t.After(rt) {
			t = rt.Add(time.Nanosecond)
		}
		evs = append(evs, ev{t, i, r})
	}
	sort.SliceStable(evs, func(a, b int) bool { return evs[a].t.Before(evs[b].t) })

	type state struct {
		level int
		list  []string // レビューの id（古い順）
		ok    []bool
	}
	roles := map[string]*state{}
	roleOf := map[string]string{} // レビューの id → 係
	reverted := map[string]bool{}
	get := func(k string) *state {
		if roles[k] == nil {
			roles[k] = &state{}
		}
		return roles[k]
	}
	for _, e := range evs {
		switch e.rec.Kind {
		case KindReview, "": // 手で書いた記録で kind が無ければレビューとして読む
			k := RoleKey(e.rec.Role)
			if isBoss(k) {
				continue
			}
			if _, dup := roleOf[e.rec.ID]; dup {
				continue
			}
			roleOf[e.rec.ID] = k
			st := get(k)
			st.list = append(st.list, e.rec.ID)
			st.ok = append(st.ok, e.rec.Result == OK)
			if st.level+1 < len(Steps) && meets(stat(st.list, st.ok, reverted), Steps[st.level+1]) {
				st.level++
			}
		case KindRevert:
			k, ok := roleOf[e.rec.Ref]
			if !ok || reverted[e.rec.Ref] {
				continue
			}
			reverted[e.rec.Ref] = true
			if st := get(k); st.level > 0 {
				st.level--
			}
		}
	}
	out := make(map[string]Status, len(roles))
	for k, st := range roles {
		s := stat(st.list, st.ok, reverted)
		s.Level = st.level
		out[k] = s
	}
	return out
}

// stat は、ある時点の件数と直近 Window 件の数を数える。
func stat(list []string, ok []bool, reverted map[string]bool) Status {
	s := Status{Reviews: len(list)}
	from := max(0, len(list)-Window)
	s.Window = len(list) - from
	for i := from; i < len(list); i++ {
		if ok[i] {
			s.OK++
		}
		if reverted[list[i]] {
			s.Reverted++
			s.ClearIn = i + Window + 1 - len(list) // この件が直近から抜けるまでのレビューの数（新しい方の件で上書き）
		}
	}
	return s
}

func meets(s Status, st Step) bool {
	return s.Reviews >= st.Reviews && s.Reverted == 0 && s.Window > 0 && s.OK*100 >= st.Pct*s.Window
}

// isBoss はボスのセッション名か（画面の isBoss とそろえる：boss・boss@…・boss-… など、boss の後ろに英数字が続かない名前）。
func isBoss(k string) bool {
	if !strings.HasPrefix(k, "boss") {
		return false
	}
	rest := k[len("boss"):]
	if rest == "" {
		return true
	}
	c := rest[0]
	return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9')
}
