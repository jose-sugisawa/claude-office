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
