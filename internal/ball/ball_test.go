package ball

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newStore(t *testing.T, now *time.Time) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "balls.json"))
	s.now = func() time.Time { return *now }
	return s
}

// relay は、ボスが今の印を読んだことにする。
func relay(s *Store, id string) {
	f, _ := s.Load()
	s.MarkRelayed([]Read{{ID: id, At: f.Marks[id].At}})
}

func TestPutCheck(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	bad := []struct {
		name string
		in   []Ball
		want string
	}{
		{"id", []Ball{{ID: "a b", Title: "x", Holder: You}}, "id"},
		{"title", []Ball{{ID: "a", Holder: You}}, "title"},
		{"holder", []Ball{{ID: "a", Title: "x", Holder: "boss"}}, "holder"},
		{"long", []Ball{{ID: "a", Title: strings.Repeat("あ", 81), Holder: You}}, "80"},
		{"link", []Ball{{ID: "a", Title: "x", Holder: You, Links: []Link{{Label: "x", URL: "javascript:alert(1)"}}}}, "http"},
		{"date", []Ball{{ID: "a", Title: "x", Holder: You, Created: "12/03"}}, "YYYY"},
		{"dup", []Ball{{ID: "a", Title: "x", Holder: You}, {ID: "a", Title: "y", Holder: You}}, "2つ"},
		{"newline", []Ball{{ID: "a", Title: "x\ny", Holder: You}}, "1行"},
		{"no-such-date", []Ball{{ID: "a", Title: "x", Holder: You, Created: "2026-02-31"}}, "YYYY"},
		{"crew-no-session", []Ball{{ID: "a", Title: "x", Holder: Crew}}, "session"},
	}
	for _, c := range bad {
		if err := s.Put(c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if err := s.Put([]Ball{{ID: "a", Title: " ページ送りの PR を出す ", Holder: You}}); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	if f.Balls[0].Title != "ページ送りの PR を出す" || f.Balls[0].Created != "2026-12-03" {
		t.Errorf("空白を落として置いた日を入れる: %+v", f.Balls[0])
	}
}

func TestLoadOrder(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{
		{ID: "new", Title: "x", Holder: You, Created: "2026-12-03"},
		{ID: "old", Title: "x", Holder: You, Created: "2026-12-01"},
		{ID: "urgent", Title: "x", Holder: You, Created: "2026-12-03", Urgent: true},
	})
	f, _ := s.Load()
	got := []string{f.Balls[0].ID, f.Balls[1].ID, f.Balls[2].ID}
	if strings.Join(got, ",") != "urgent,old,new" {
		t.Errorf("並び: %v", got)
	}
}

func TestMarks(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: Crew, Session: "app@api"}})
	if err := s.SetMark("zzz", Done, "", ""); err == nil {
		t.Error("無いボールに印が付いた")
	}
	if err := s.SetMark("a", "drop", "", ""); err == nil {
		t.Error("知らない印が付いた")
	}
	now = now.Add(30 * time.Minute)
	if err := s.SetMark("a", Done, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMark("b", Stuck, " CI が赤のまま ", ""); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	if f.Marks["a"].Mark != Done || f.Marks["a"].By != ByOffice || f.Marks["b"].Note != "CI が赤のまま" {
		t.Errorf("印: %+v", f.Marks)
	}
	if f.Log[0].Wait != 30*60*1000 {
		t.Errorf("置いてからの時間: %d", f.Log[0].Wait)
	}
	// 取り消す
	if err := s.SetMark("a", "", "", ""); err != nil {
		t.Fatal(err)
	}
	f, _ = s.Load()
	if _, ok := f.Marks["a"]; ok {
		t.Error("取り消しても印が残る")
	}
	// ボスが読んだら付け直せない
	relay(s, "b")
	if err := s.SetMark("b", Done, "", ""); err == nil {
		t.Error("読んだ印を付け直せた")
	}
	// 置き換え：一覧から外れても、読んでいない印は残し、読んだ印は消す
	s.SetMark("a", Later, "", "")
	if err := s.Put([]Ball{{ID: "c", Title: "z", Holder: You}}); err != nil {
		t.Fatal(err)
	}
	f, _ = s.Load()
	if _, ok := f.Marks["a"]; !ok {
		t.Error("読んでいない印が消えた")
	}
	if _, ok := f.Marks["b"]; ok {
		t.Error("読んだ印が残った")
	}
	if len(f.Balls) != 1 || f.Balls[0].ID != "c" {
		t.Errorf("置き換えになっていない: %+v", f.Balls)
	}
}

func TestStats(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: You}, {ID: "c", Title: "z", Holder: Crew, Session: "app@api"}, {ID: "d", Title: "w", Holder: You}})
	now = now.Add(10 * time.Minute)
	s.SetMark("a", Done, "", "")     // 画面で済んだ
	s.SetMark("b", Done, "", ByChat) // チャットで聞いた
	s.SetMark("c", Stuck, "", "")    // 詰まった
	s.SetMark("d", Done, "", "")     // 済んだ → 取り消し（数えない）
	s.SetMark("d", "", "", "")
	f, _ := s.Load()
	st := s.Stats(f)
	if len(st.Days) != 7 || st.Days[6].Date != "2026-12-03" {
		t.Fatalf("日: %+v", st.Days)
	}
	if d := st.Days[6]; d.Office != 1 || d.Chat != 1 || d.Stuck != 1 {
		t.Errorf("今日: %+v", d)
	}
	if st.MedianDoneMin != 10 {
		t.Errorf("中央値: %d", st.MedianDoneMin)
	}
}

func TestPutKeepsCreatedAndClearsReadMarks(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: You}})
	s.SetMark("a", Stuck, "CI が赤", "")
	relay(s, "a")
	s.SetMark("b", Later, "", "")
	// 2日後、ボスが created なしで一覧を置き直す（a は why を書き直して残す）
	now = now.AddDate(0, 0, 2)
	if err := s.Put([]Ball{{ID: "a", Title: "x", Holder: You, Why: "直し方が分かった"}, {ID: "b", Title: "y", Holder: You}, {ID: "c", Title: "z", Holder: You}}); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	got := map[string]string{}
	for _, b := range f.Balls {
		got[b.ID] = b.Created
	}
	if got["a"] != "2026-12-01" || got["c"] != "2026-12-03" {
		t.Errorf("置いた日: %v", got)
	}
	if _, ok := f.Marks["a"]; ok {
		t.Error("ボスが読んだ印が、置き直したあとも残る")
	}
	if f.Marks["b"].Mark != Later {
		t.Error("まだ読んでいない印が消えた")
	}
	if err := s.SetMark("a", Done, "", ""); err != nil {
		t.Errorf("置き直したあとに済んだを付けられない: %v", err)
	}
}

func TestStatsStuckByLastMark(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: You}})
	s.SetMark("a", Stuck, "", "")
	s.SetMark("a", "", "", "")
	s.SetMark("a", Stuck, "", "")
	s.SetMark("b", Stuck, "", "")
	s.SetMark("b", "", "", "")
	f, _ := s.Load()
	if d := s.Stats(f).Days[6]; d.Stuck != 1 {
		t.Errorf("詰まった: %d（最後の印で数えて1）", d.Stuck)
	}
}

func TestRelayedOnlyTheMarkTheBossRead(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}})
	s.SetMark("a", Later, "", "")
	f, _ := s.Load()
	read := f.Marks["a"].At // ボスが GET で「あとで」を読む
	now = now.Add(time.Minute)
	s.SetMark("a", "", "", "")
	s.SetMark("a", Stuck, "CI が赤", "") // そのあと人が付け直す
	s.MarkRelayed([]Read{{ID: "a", At: read}})
	f, _ = s.Load()
	if f.Marks["a"].Relayed {
		t.Error("ボスが読んでいない「詰まった」に読んだ印が付いた")
	}
}

func TestStatsUndoNextDay(t *testing.T) {
	now := time.Date(2026, 12, 2, 23, 59, 0, 0, time.Local)
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}})
	s.SetMark("a", Done, "", "")
	now = now.Add(2 * time.Minute)
	s.SetMark("a", "", "", "")
	f, _ := s.Load()
	for _, d := range s.Stats(f).Days {
		if d.Office != 0 {
			t.Errorf("次の日に取り消した済んだが %s に残る", d.Date)
		}
	}
}

func TestLinkLabelSpaces(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	if err := s.Put([]Ball{{ID: "a", Title: "x", Holder: You, Links: []Link{{Label: "  ", URL: "https://example.com"}}}}); err == nil {
		t.Error("空白だけの label が通った")
	}
}

func TestSteps(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	s := newStore(t, &now)
	bad := []struct {
		name string
		in   Ball
		want string
	}{
		{"step-only", Ball{ID: "a", Title: "x", Holder: You, Step: 2}, "steps"},
		{"label-only", Ball{ID: "a", Title: "x", Holder: You, StepLabel: "レビュー"}, "steps"},
		{"over", Ball{ID: "a", Title: "x", Holder: You, Step: 6, Steps: 5}, "step は"},
		{"minus", Ball{ID: "a", Title: "x", Holder: You, Step: -1, Steps: 5}, "step は"},
		{"many", Ball{ID: "a", Title: "x", Holder: You, Steps: 21}, "steps は"},
		{"label-long", Ball{ID: "a", Title: "x", Holder: You, Steps: 3, StepLabel: strings.Repeat("あ", 21)}, "stepLabel"},
		{"next-newline", Ball{ID: "a", Title: "x", Holder: You, Next: "a\nb"}, "1行"},
		{"next-long", Ball{ID: "a", Title: "x", Holder: You, Next: strings.Repeat("あ", 81)}, "80"},
	}
	for _, c := range bad {
		if err := s.Put([]Ball{c.in}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	ok := []Ball{
		{ID: "a", Title: "x", Holder: You, Step: 4, Steps: 5, StepLabel: " レビュー ", Next: " 返事が来たら出す "},
		{ID: "b", Title: "y", Holder: You, Steps: 3}, // step を省けば 0 段目
		{ID: "c", Title: "z", Holder: You},           // 段なし
	}
	if err := s.Put(ok); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	if f.Balls[0].StepLabel != "レビュー" || f.Balls[0].Next != "返事が来たら出す" || f.Balls[1].Step != 0 || f.Balls[2].Steps != 0 {
		t.Errorf("段と次の一手: %+v", f.Balls)
	}
}

func TestOpenedAndWeekDone(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local) // 金曜。今週は 11/30（月）から
	s := newStore(t, &now)
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: You}, {ID: "c", Title: "z", Holder: You}})
	now = time.Date(2026, 11, 29, 20, 0, 0, 0, time.Local) // 先週の日曜
	s.SetMark("c", Done, "", ByOffice)
	now = time.Date(2026, 12, 4, 9, 0, 0, 0, time.Local)
	s.SetMark("a", Done, "", ByPage)
	s.SetMark("b", Done, "", ByChat)
	s.SetMark("b", "", "", ByOffice) // 取り消した
	for i := 0; i < 3; i++ {
		if err := s.Opened(); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := s.Load()
	opens := 0
	for _, e := range f.Log {
		if e.Mark == Open {
			opens++
		}
	}
	if opens != 1 {
		t.Errorf("同じ日に開いた記録は1行: %d", opens)
	}
	if _, ok := f.Marks[""]; ok {
		t.Error("開いた記録が印になった")
	}
	st := s.Stats(f)
	d := st.Days[len(st.Days)-1]
	if d.PageOpens != 3 || d.Page != 1 || d.Office != 0 || d.Chat != 0 {
		t.Errorf("今日の計測: %+v", d)
	}
	if st.WeekDone != 1 {
		t.Errorf("今週済んだ（先週と取り消しは数えない）: %d", st.WeekDone)
	}
	// 同じ id をボスが置き直して別の印を付けても、前に済んだ分は減らさない
	relay(s, "a")
	s.Put([]Ball{{ID: "a", Title: "来週の分", Holder: You}})
	s.SetMark("a", Later, "", ByOffice)
	f, _ = s.Load()
	if n := s.Stats(f).WeekDone; n != 1 {
		t.Errorf("置き直したあとの今週済んだ: %d", n)
	}
	// 画面とチャットで同じ済んだを重ねても1件。取り消したら0件
	s.Put([]Ball{{ID: "a", Title: "来週の分", Holder: You}, {ID: "d", Title: "w", Holder: You}})
	f, _ = s.Load()
	base := s.Stats(f).WeekDone
	s.SetMark("d", Done, "", ByOffice)
	s.SetMark("d", Done, "", ByChat)
	f, _ = s.Load()
	if n := s.Stats(f).WeekDone; n != base+1 {
		t.Errorf("重ねた済んだ: %d（前 %d）", n, base)
	}
	s.SetMark("d", "", "", ByOffice)
	f, _ = s.Load()
	if n := s.Stats(f).WeekDone; n != base {
		t.Errorf("取り消したあと: %d（前 %d）", n, base)
	}
	// 済んだを詰まったに付け替えたら引く
	s.SetMark("d", Done, "", ByOffice)
	s.SetMark("d", Stuck, "", ByChat)
	f, _ = s.Load()
	if n := s.Stats(f).WeekDone; n != base {
		t.Errorf("詰まったに付け替えたあと: %d（前 %d）", n, base)
	}
	// ボスが読んで置き直したボールに、もう一度済んだを付けたら数える
	s.SetMark("d", "", "", ByOffice)
	s.SetMark("d", Done, "", ByOffice)
	relay(s, "d")
	s.Put([]Ball{{ID: "d", Title: "w", Holder: You}})
	s.SetMark("d", Done, "", ByOffice)
	f, _ = s.Load()
	if n := s.Stats(f).WeekDone; n != base+2 {
		t.Errorf("置き直して2回目の済んだ: %d（前 %d）", n, base)
	}
	now = time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)
	s.Opened()
	f, _ = s.Load()
	st = s.Stats(f)
	if st.Days[len(st.Days)-1].PageOpens != 1 || st.Days[len(st.Days)-2].PageOpens != 3 {
		t.Errorf("日が変われば別の行: %+v", st.Days)
	}
}

func TestTrimLogKeepsRecentDays(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	var log []Event
	old := now.AddDate(0, 0, -20).UnixMilli()
	for i := 0; i < 300; i++ {
		log = append(log, Event{ID: "o", Mark: Done, At: old})
	}
	for i := 0; i < 400; i++ {
		log = append(log, Event{ID: "n", Mark: Done, At: now.UnixMilli()})
	}
	got := trimLog(log, now.UnixMilli())
	if len(got) != keepLog || got[len(got)-1].ID != "n" {
		t.Errorf("古い行から切る: %d", len(got))
	}
	for i := 0; i < 200; i++ {
		log = append(log, Event{ID: "n", Mark: Done, At: now.UnixMilli()})
	}
	got = trimLog(log, now.UnixMilli())
	if len(got) != 600 || got[0].ID != "n" {
		t.Errorf("直近8日の行は切らない: %d %s", len(got), got[0].ID)
	}
}
