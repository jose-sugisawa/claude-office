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
		{"dup", []Ball{{ID: "a", Title: "x", Holder: You}, {ID: "a", Title: "y", Holder: Crew}}, "2つ"},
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
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: Crew}})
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
	s.MarkRelayed([]string{"b"})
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
	s.Put([]Ball{{ID: "a", Title: "x", Holder: You}, {ID: "b", Title: "y", Holder: You}, {ID: "c", Title: "z", Holder: Crew}, {ID: "d", Title: "w", Holder: You}})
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
