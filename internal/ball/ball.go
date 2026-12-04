// Package ball はボール（balls.json）を読み、確かめ、書く。
// ボールは「だれが次の一手を持っているタスク」。ボスが一覧を丸ごと置き、人が画面で済んだ・あとで・詰まったの印を付ける。
// ボスが次の見回りで印を読み、係に伝える。オフィスは Claude を呼ばず、どのセッションにも直接は送らない（判断箱と同じ）。
package ball

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jose-sugisawa/claude-office/internal/atomicfile"
)

// ボールを持っている人。
const (
	You     = "you"     // あなた
	Crew    = "crew"    // 係
	Outside = "outside" // 外の返事待ち
)

// 画面で付ける印。
const (
	Done  = "done"  // 済んだ
	Later = "later" // あとで
	Stuck = "stuck" // 詰まった
)

// 印を付けた場所。office は画面（オフィス）、page はボールのページ、chat はボスがチャットで聞いた分を写したもの。
const (
	ByOffice = "office"
	ByPage   = "page"
	ByChat   = "chat"
)

// Open はボールのページを開いた記録（ボールの印ではない）。計測の log にだけ残す。
const Open = "open"

// Link はボールに添えるリンク。http(s) だけ。
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Ball はボール1つ（タスク1つ）。
type Ball struct {
	ID       string `json:"id"`
	Title    string `json:"title"`              // タスク
	Holder   string `json:"holder"`             // you・crew・outside
	Progress string `json:"progress,omitempty"` // どこまで
	Why      string `json:"why,omitempty"`      // なぜ止まっている
	Next     string `json:"next,omitempty"`     // 次の一手
	// 段：ゴールまで steps 段のうち step 段済んだ。steps が無ければ段なし。ページの％は step/steps から出す
	Step      int    `json:"step,omitempty"`
	Steps     int    `json:"steps,omitempty"`
	StepLabel string `json:"stepLabel,omitempty"` // 今の段の名前
	Session   string `json:"session,omitempty"`   // つながるセッション名（無ければ手作業）
	Island    string `json:"island,omitempty"`    // 島の呼び名（無ければ session から）
	Copy      string `json:"copy,omitempty"`      // ［コピー］で写す文字
	Links     []Link `json:"links,omitempty"`
	Urgent    bool   `json:"urgent,omitempty"`
	Created   string `json:"created,omitempty"` // YYYY-MM-DD（無ければ置いた日）
}

// Mark は画面で付けた印。Relayed はボスが読んだか（読んだあとは付け直せない）。
type Mark struct {
	Mark    string `json:"mark"`
	Note    string `json:"note,omitempty"`
	At      int64  `json:"at"` // ミリ秒
	By      string `json:"by"`
	Relayed bool   `json:"relayed"`
}

// Event は計測の1行。印を付けた・外したたびに残す。Wait は置いてから印までの時間（ミリ秒）。
type Event struct {
	ID   string `json:"id"`
	Mark string `json:"mark"` // done・later・stuck、外したときは空
	By   string `json:"by"`
	At   int64  `json:"at"`
	Wait int64  `json:"wait,omitempty"`
	N    int    `json:"n,omitempty"`   // open のとき、その日に開いた回数
	Was  string `json:"was,omitempty"` // 付け替える前の、ボスがまだ読んでいない印（今週済んだを数えるため）
}

// File は balls.json の中身。Seen はボールを初めて置いた時刻（ミリ秒・計測用）。
type File struct {
	Balls []Ball           `json:"balls"`
	Marks map[string]Mark  `json:"marks"`
	Seen  map[string]int64 `json:"seen"`
	Log   []Event          `json:"log"`
}

// Day は計測の1日分。
type Day struct {
	Date      string `json:"date"`      // YYYY-MM-DD（手元の時刻）
	Office    int    `json:"office"`    // オフィスで済んだ数
	Page      int    `json:"page"`      // ボールのページで済んだ数
	Chat      int    `json:"chat"`      // チャットで済んだと聞いた数
	Stuck     int    `json:"stuck"`     // 詰まった数
	PageOpens int    `json:"pageOpens"` // ボールのページを開いた回数
}

// Stats は直近7日の計測。MedianDoneMin は置いてから済んだまでの中央値（分）。済んだが無ければ 0。
type Stats struct {
	Days          []Day `json:"days"`
	MedianDoneMin int64 `json:"medianDoneMin"`
	WeekDone      int   `json:"weekDone"` // 今週（月曜から）済んだボールの数。ページの見出しに出す
}

var (
	idRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)
	dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// 文字数の上限。画面の1行に収まる長さにそろえる。
const (
	maxLine  = 80 // title・progress・why・next
	maxLabel = 20 // stepLabel
	maxSteps = 20
	maxName  = 120 // session・island・リンクの label
	maxCopy  = 500
	maxNote  = 200
	maxBalls = 200
	keepLog  = 500
	statDays = 7
)

// Store は balls.json を1つのプロセスの中で順番に読み書きする。
type Store struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}

// NewStore は path のボールを開く（ファイルが無ければ空として読む）。
func NewStore(path string) *Store { return &Store{path: path, now: time.Now} }

// Load は中身を読む。ボールは急ぎを先に、あとは置いた日の古い順（同じならボスが並べた順）。
func (s *Store) Load() (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return File{}, err
	}
	sort.SliceStable(f.Balls, func(i, j int) bool {
		a, b := f.Balls[i], f.Balls[j]
		if a.Urgent != b.Urgent {
			return a.Urgent
		}
		return a.Created < b.Created
	})
	return f, nil
}

// Put は一覧を丸ごと置き換える。ボスが読んだ印は、新しい一覧で片づいたものとして消す（残すと付け直せなくなる）。
// ボスがまだ読んでいない印は、一覧から外れても残す（読み落とさないように）。created が無いボールは、前に置いた日を引き継ぐ。
func (s *Store) Put(in []Ball) error {
	if len(in) > maxBalls {
		return fmt.Errorf("ボールは %d 個までです", maxBalls)
	}
	ids := map[string]bool{}
	for i := range in {
		if err := clean(&in[i]); err != nil {
			return fmt.Errorf("%d 番目のボール：%w", i+1, err)
		}
		if ids[in[i].ID] {
			return fmt.Errorf("id %q が2つあります", in[i].ID)
		}
		ids[in[i].ID] = true
	}
	if in == nil {
		in = []Ball{}
	}
	now := s.now().UnixMilli()
	return s.update(func(f *File) error {
		before := map[string]string{}
		for _, b := range f.Balls {
			before[b.ID] = b.Created
		}
		for i := range in {
			if in[i].Created != "" {
				continue
			}
			switch {
			case before[in[i].ID] != "":
				in[i].Created = before[in[i].ID]
			case f.Seen[in[i].ID] > 0:
				in[i].Created = time.UnixMilli(f.Seen[in[i].ID]).In(s.now().Location()).Format("2006-01-02")
			default:
				in[i].Created = s.now().Format("2006-01-02")
			}
		}
		f.Balls = in
		for id, m := range f.Marks {
			if m.Relayed {
				delete(f.Marks, id)
			}
		}
		for id := range f.Seen {
			if _, marked := f.Marks[id]; !ids[id] && !marked {
				delete(f.Seen, id)
			}
		}
		for id := range ids {
			if _, ok := f.Seen[id]; !ok {
				f.Seen[id] = now
			}
		}
		return nil
	})
}

// SetMark は印を付ける。mark が空なら外す（取り消す）。by は office（オフィス）・page（ボールのページ）・chat（ボスが写す）。
// ボスが読んだ印は付け直せない（変えるなら、ボスが一覧を置き直す）。
func (s *Store) SetMark(id, mark, note, by string) error {
	note = strings.TrimSpace(note)
	switch mark {
	case "", Done, Later, Stuck:
	default:
		return errors.New("mark は done・later・stuck か空です")
	}
	if utf8.RuneCountInString(note) > maxNote {
		return fmt.Errorf("ひとことは %d 文字までです", maxNote)
	}
	if by != ByChat && by != ByPage {
		by = ByOffice
	}
	now := s.now().UnixMilli()
	return s.update(func(f *File) error {
		if find(f.Balls, id) == nil {
			return errors.New("そのボールはありません（ボスが一覧を置き直したかもしれません）")
		}
		old, had := f.Marks[id]
		if had && old.Relayed {
			return errors.New("ボスがもう読みました。変えるときはボスに伝えてください")
		}
		if mark == "" {
			if !had {
				return nil
			}
			delete(f.Marks, id)
		} else {
			f.Marks[id] = Mark{Mark: mark, Note: note, At: now, By: by}
		}
		ev := Event{ID: id, Mark: mark, By: by, At: now}
		if had {
			ev.Was = old.Mark
		}
		if seen, ok := f.Seen[id]; ok && now > seen {
			ev.Wait = now - seen
		}
		f.Log = append(f.Log, ev)
		f.Log = trimLog(f.Log, now)
		return nil
	})
}

// Opened はボールのページを開いた記録を残す。同じ日に何回開いても1行（N で数える）。log を押し流さないように。
func (s *Store) Opened() error {
	now := s.now()
	day := now.Format("2006-01-02")
	return s.update(func(f *File) error {
		for i := len(f.Log) - 1; i >= 0; i-- {
			e := f.Log[i]
			if e.Mark == Open && e.ID == "" {
				if time.UnixMilli(e.At).In(now.Location()).Format("2006-01-02") == day {
					f.Log[i].N++
					return nil
				}
				break
			}
		}
		f.Log = append(f.Log, Event{Mark: Open, By: ByPage, At: now.UnixMilli(), N: 1})
		f.Log = trimLog(f.Log, now.UnixMilli())
		return nil
	})
}

// MarkRelayed は、ボスが読んだ印に印を付ける。
// 渡すのは、ボスが読んだ印の id と at（GET で読んだ値）。そのあと画面で付け直された印は、at が違うので読んだことにしない。
func (s *Store) MarkRelayed(read []Read) error {
	return s.update(func(f *File) error {
		for _, r := range read {
			if m, ok := f.Marks[r.ID]; ok && m.At == r.At {
				m.Relayed = true
				f.Marks[r.ID] = m
			}
		}
		return nil
	})
}

// Read は、ボスが読んだ印1つ（id と、読んだときの at）。
type Read struct {
	ID string `json:"id"`
	At int64  `json:"at"`
}

// Stats は直近7日（今日を含む）の計測。ボールごとに最後の印だけを、その印の日に数える（取り消した・付け直した印は、日をまたいでも数えない）。
func (s *Store) Stats(f File) Stats {
	now := s.now()
	loc := now.Location()
	y, m, d := now.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, loc).AddDate(0, 0, -(statDays - 1))
	days := make([]Day, statDays)
	at := map[string]int{}
	for i := range days {
		days[i].Date = start.AddDate(0, 0, i).Format("2006-01-02")
		at[days[i].Date] = i
	}
	// 今週：月曜の 0 時から
	week := time.Date(y, m, d, 0, 0, 0, 0, loc).AddDate(0, 0, -((int(now.Weekday()) + 6) % 7)).UnixMilli()
	last := map[string]Event{}
	var order []string
	for _, e := range f.Log {
		if e.ID == "" {
			if i, ok := at[time.UnixMilli(e.At).In(loc).Format("2006-01-02")]; ok && e.Mark == Open {
				days[i].PageOpens += e.N
			}
			continue
		}
		if _, ok := last[e.ID]; !ok {
			order = append(order, e.ID)
		}
		last[e.ID] = e
	}
	var waits []int64
	// 今週済んだ：log を順に追って、済んだになった回数を数える。印の付け替えは Was（前の、まだ読まれていない印）で見る。
	// - 済んだの上に済んだ（画面とチャットの両方など）は1回
	// - 済んだを取り消す・ほかの印に付け替えたら引く
	// - ボスが読んで置き直したボール（前の印は消えている）にもう一度済んだを付けたら、また1回
	weekDone := 0
	doneNow := map[string]bool{} // id → いま済んだの印が付いていて、それを今週に数えたか
	for _, e := range f.Log {
		if e.ID == "" {
			continue
		}
		counted, wasDone := doneNow[e.ID]
		reDone := wasDone && (e.Was == Done || e.Was == "" && e.Mark == "") // Was の無い前からの log の取り消しも、済んだの取り消しとして読む
		switch {
		case e.Mark == Done && reDone:
		case e.Mark == Done:
			doneNow[e.ID] = e.At >= week
			if e.At >= week {
				weekDone++
			}
		default:
			if reDone && counted {
				weekDone--
			}
			delete(doneNow, e.ID)
		}
	}
	for _, id := range order {
		e := last[id]
		i, ok := at[time.UnixMilli(e.At).In(loc).Format("2006-01-02")]
		if !ok {
			continue
		}
		if e.Mark == Stuck {
			days[i].Stuck++
		}
		if e.Mark != Done {
			continue
		}
		if e.By == ByChat {
			days[i].Chat++
		} else if e.By == ByPage {
			days[i].Page++
		} else {
			days[i].Office++
		}
		if e.Wait > 0 {
			waits = append(waits, e.Wait)
		}
	}
	st := Stats{Days: days, WeekDone: weekDone}
	if len(waits) > 0 {
		sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
		mid := waits[len(waits)/2]
		if len(waits)%2 == 0 {
			mid = (waits[len(waits)/2-1] + mid) / 2
		}
		st.MedianDoneMin = mid / 60000
	}
	return st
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
	f := File{Balls: []Ball{}, Marks: map[string]Mark{}, Seen: map[string]int64{}, Log: []Event{}}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("balls.json が JSON として読めません: %w", err)
	}
	if f.Balls == nil {
		f.Balls = []Ball{}
	}
	if f.Marks == nil {
		f.Marks = map[string]Mark{}
	}
	if f.Seen == nil {
		f.Seen = map[string]int64{}
	}
	if f.Log == nil {
		f.Log = []Event{}
	}
	return f, nil
}

// clean はボールを確かめ、前後の空白を落とす。画面はリンクを href に入れるので http(s) 以外は断る。
func clean(b *Ball) error {
	for _, p := range []*string{&b.ID, &b.Title, &b.Holder, &b.Progress, &b.Why, &b.Next, &b.StepLabel, &b.Session, &b.Island, &b.Created} {
		*p = strings.TrimSpace(*p)
	}
	b.Copy = strings.TrimSpace(b.Copy)
	if !idRe.MatchString(b.ID) {
		return fmt.Errorf("id %q は英数字と . _ : - の80文字までにしてください", b.ID)
	}
	if b.Title == "" {
		return fmt.Errorf("%s：title（タスク）が要ります", b.ID)
	}
	for name, v := range map[string]string{"title": b.Title, "progress": b.Progress, "why": b.Why, "next": b.Next, "stepLabel": b.StepLabel} {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("%s：%s は1行にしてください（改行なし）", b.ID, name)
		}
		if utf8.RuneCountInString(v) > maxLine {
			return fmt.Errorf("%s：%s は %d 文字までです（画面の1行に収まる長さ）", b.ID, name, maxLine)
		}
	}
	if utf8.RuneCountInString(b.StepLabel) > maxLabel {
		return fmt.Errorf("%s：stepLabel は %d 文字までです", b.ID, maxLabel)
	}
	switch {
	case b.Steps == 0 && (b.Step != 0 || b.StepLabel != ""):
		return fmt.Errorf("%s：step・stepLabel は steps（段の数）と一緒に送ってください", b.ID)
	case b.Steps < 0 || b.Steps > maxSteps:
		return fmt.Errorf("%s：steps は 1〜%d です", b.ID, maxSteps)
	case b.Step < 0 || b.Step > b.Steps:
		return fmt.Errorf("%s：step は 0〜steps（%d）です", b.ID, b.Steps)
	}
	switch b.Holder {
	case You:
	case Crew, Outside:
		if b.Session == "" { // ホワイトボードに出るのは you だけ。session が無いと画面のどこにも出ない
			return fmt.Errorf("%s：holder が crew・outside のボールは session が要ります（名札に出すため）", b.ID)
		}
	default:
		return fmt.Errorf("%s：holder は you・crew・outside のどれかです", b.ID)
	}
	if utf8.RuneCountInString(b.Session) > maxName || utf8.RuneCountInString(b.Island) > maxName {
		return fmt.Errorf("%s：session と island は %d 文字までです", b.ID, maxName)
	}
	if utf8.RuneCountInString(b.Copy) > maxCopy {
		return fmt.Errorf("%s：copy は %d 文字までです", b.ID, maxCopy)
	}
	if _, err := time.Parse("2006-01-02", b.Created); b.Created != "" && (!dateRe.MatchString(b.Created) || err != nil) {
		return fmt.Errorf("%s：created は YYYY-MM-DD です", b.ID)
	}
	for i := range b.Links {
		b.Links[i].Label, b.Links[i].URL = strings.TrimSpace(b.Links[i].Label), strings.TrimSpace(b.Links[i].URL)
		l := b.Links[i]
		u, err := url.Parse(l.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%s：リンク %q は http(s) の URL にしてください", b.ID, l.URL)
		}
		if l.Label == "" || utf8.RuneCountInString(l.Label) > maxName {
			return fmt.Errorf("%s：リンクの label は1〜%d文字です", b.ID, maxName)
		}
	}
	return nil
}

// trimLog は log を keepLog 行に切る。ただし直近8日の行は切らない（7日の計測と今週済んだが減らないように）。
func trimLog(log []Event, now int64) []Event {
	if len(log) <= keepLog {
		return log
	}
	cut := len(log) - keepLog
	keep := now - 8*24*time.Hour.Milliseconds()
	for cut > 0 && log[cut-1].At >= keep {
		cut--
	}
	return append([]Event(nil), log[cut:]...)
}

func find(bs []Ball, id string) *Ball {
	for i := range bs {
		if bs[i].ID == id {
			return &bs[i]
		}
	}
	return nil
}
