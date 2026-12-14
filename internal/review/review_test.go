package review

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 14, 9, 0, 0, 0, time.FixedZone("JST", 9*3600))

func newStore(t *testing.T) *Store {
	s := NewStore(filepath.Join(t.TempDir(), "reviews.json"))
	at := t0.Add(24 * time.Hour)
	s.now = func() time.Time { at = at.Add(time.Minute); return at }
	return s
}

// reviews は role のレビューを n 件、古い順に作る。fixAt に入った番号（0 から）は直しを返したもの。
func reviews(role string, from, n int, fixAt ...int) []Record {
	fix := map[int]bool{}
	for _, i := range fixAt {
		fix[i] = true
	}
	out := make([]Record, n)
	for i := range out {
		res := OK
		if fix[i] {
			res = Fix
		}
		out[i] = Record{ID: fmt.Sprintf("%s-%d", role, from+i), At: t0.Add(time.Duration(from+i) * time.Minute).Format(time.RFC3339), Role: role, Result: res}
	}
	return out
}

func TestLevelsClimbOneStepPerReview(t *testing.T) {
	cases := []struct {
		n     int
		fix   []int
		level int
	}{
		{9, nil, 0},
		{10, nil, 1},
		{29, nil, 1},
		{30, nil, 2},
		{60, nil, 3},
		{10, []int{0, 1, 2, 3}, 0}, // 6/10 = 60% は 70% に届かない
		{10, []int{0, 1, 2}, 1},    // 7/10 = 70%
	}
	for _, c := range cases {
		got := Levels(File{Reviews: reviews("app@review", 0, c.n, c.fix...)})["app@review"]
		if got.Level != c.level {
			t.Errorf("%d 件・直し %v：段 %d、want %d（%+v）", c.n, c.fix, got.Level, c.level, got)
		}
	}
}

func TestLevelsWindowIsLast20(t *testing.T) {
	// 最初の 10 件が直し。直近 20 件の割合で見るので、職人に上がるのは 24 件目（直近 20 件のうち 14 件 = 70%）
	for n, want := range map[int]int{23: 0, 24: 1, 29: 1} {
		if s := Levels(File{Reviews: reviews("blog", 0, n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9)})["blog"]; s.Level != want {
			t.Errorf("%d 件：段 %d、want %d（%+v）", n, s.Level, want, s)
		}
	}
	// 30 件目：直近 20 件は全部 OK なので親方へ
	s := Levels(File{Reviews: reviews("blog", 0, 30, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9)})["blog"]
	if s.Window != 20 || s.OK != 20 || s.Reviews != 30 || s.Level != 2 {
		t.Fatalf("30 件: %+v", s)
	}
}

func TestRevertDropsOneAndBlocksWhileInWindow(t *testing.T) {
	s := newStore(t)
	rs := reviews("blog", 0, 30)
	rs[29].DecidedByBoss, rs[29].Title, rs[29].Likelihood = true, "見出しの字間", 90
	if err := s.Put(rs); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	if got := Levels(f)["blog"].Level; got != 2 {
		t.Fatalf("戻す前の段 %d、want 2", got)
	}
	if err := s.Put(rs[:1]); err != nil { // 置き換えても数は変わらない
		t.Fatal(err)
	}
	if _, err := s.Revert("blog-0"); err == nil {
		t.Error("ボスが決めていないものは戻せないはず")
	}
	rv, err := s.Revert("blog-29")
	if err != nil {
		t.Fatal(err)
	}
	if rv.Role != "blog" || rv.Ref != "blog-29" || rv.Kind != KindRevert {
		t.Errorf("戻すの記録が違う: %+v", rv)
	}
	if _, err := s.Revert("blog-29"); err == nil {
		t.Error("2回は戻せないはず")
	}
	f, _ = s.Load()
	st := Levels(f)["blog"]
	if st.Level != 1 || st.Reverted != 1 || st.ClearIn != 20 {
		t.Fatalf("戻した後: %+v", st)
	}
	// 戻された件が直近 20 件にいる間は上がらない。抜けたら上がる
	more := reviews("blog", 3000, 19) // 戻した時刻（1日後）より後
	if err := s.Put(more); err != nil {
		t.Fatal(err)
	}
	f, _ = s.Load()
	if st := Levels(f)["blog"]; st.Level != 1 || st.ClearIn != 1 {
		t.Fatalf("19 件足した後: %+v", st)
	}
	if err := s.Put(reviews("blog", 4000, 1)); err != nil {
		t.Fatal(err)
	}
	f, _ = s.Load()
	if st := Levels(f)["blog"]; st.Level != 2 || st.Reverted != 0 {
		t.Fatalf("抜けた後: %+v", st)
	}
	// 伝え終えた印
	if err := s.MarkRelayed([]string{rv.ID}); err != nil {
		t.Fatal(err)
	}
	f, _ = s.Load()
	if !f.Reviews[len(f.Reviews)-21].Relayed { // revert は 30 件の後、20 件の前
		t.Errorf("伝えた印が付いていない: %+v", f.Reviews[30])
	}
}

func TestRevertNeverBelowApprentice(t *testing.T) {
	rs := reviews("shop", 0, 3)
	rs[2].DecidedByBoss = true
	f := File{Reviews: append(rs, Record{ID: "revert:shop-2", At: t0.Add(time.Hour).Format(time.RFC3339), Role: "shop", Kind: KindRevert, Ref: "shop-2"})}
	if st := Levels(f)["shop"]; st.Level != 0 {
		t.Errorf("見習いより下がった: %+v", st)
	}
}

func TestLevelsReadInTimeOrder(t *testing.T) {
	// ファイルの順ではなく時刻の順に読む。戻すが先に書かれていても、元のレビューの後に効く
	rs := reviews("docs", 0, 10)
	rs[9].DecidedByBoss = true
	rv := Record{ID: "revert:docs-9", At: t0.Add(time.Hour).Format(time.RFC3339), Role: "docs", Kind: KindRevert, Ref: "docs-9"}
	f := File{Reviews: append([]Record{rv}, rs...)}
	if st := Levels(f)["docs"]; st.Level != 0 || st.Reverted != 1 {
		t.Errorf("時刻の順に読んでいない: %+v", st)
	}
}

func TestRoleCaseAndBoss(t *testing.T) {
	rs := reviews("App@Review", 0, 10)
	rs = append(rs, reviews("boss", 50, 10)...)
	rs = append(rs, reviews("boss@main", 70, 10)...)
	rs = append(rs, reviews("bossy", 90, 10)...)
	got := Levels(File{Reviews: rs})
	if got["app@review"].Level != 1 {
		t.Errorf("大文字小文字をそろえていない: %+v", got)
	}
	if _, ok := got["boss"]; ok {
		t.Error("ボスは段を持たない")
	}
	if _, ok := got["boss@main"]; ok {
		t.Error("boss@ も段を持たない")
	}
	if got["bossy"].Level != 1 {
		t.Error("bossy はボスではない")
	}
}

func TestPutRejects(t *testing.T) {
	s := newStore(t)
	good := Record{ID: "r1", At: t0.Format(time.RFC3339), Role: "app", Result: OK}
	bad := []func(*Record){
		func(r *Record) { r.ID = "../x" },
		func(r *Record) { r.ID = "revert:r1" },
		func(r *Record) { r.Kind = KindRevert },
		func(r *Record) { r.Result = "great" },
		func(r *Record) { r.Role = "" },
		func(r *Record) { r.At = "12/14 10:42" },
		func(r *Record) { r.DecidedByBoss = true },               // title が無い
		func(r *Record) { r.DecidedByBoss, r.Title = true, "x" }, // likelihood が無い
		func(r *Record) { r.DecidedByBoss, r.Title, r.Result = true, "x", Fix },
		func(r *Record) { r.Likelihood = 120 },
	}
	for i, f := range bad {
		r := good
		f(&r)
		if err := s.Put([]Record{r}); err == nil {
			t.Errorf("%d 番目は断るはず: %+v", i, r)
		}
	}
	if err := s.Put([]Record{good}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revert("r1"); err == nil {
		t.Error("ボスが決めていないものは戻せないはず")
	}
	if _, err := s.Revert("nope"); err == nil {
		t.Error("無い記録は戻せないはず")
	}
	if err := s.Put([]Record{{ID: "r1", At: t0.Format(time.RFC3339), Role: "app", Result: Fix, Likelihood: 50, Basis: "b"}}); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Load()
	if f.Reviews[0].Likelihood != 0 || f.Reviews[0].Basis != "" {
		t.Errorf("ボスが決めていないものの見込みは落とすはず: %+v", f.Reviews[0])
	}
}

func TestReviewFixes(t *testing.T) {
	// 戻すの時刻がレビューより前でも、レビューの後に効く
	rs := reviews("app", 0, 10)
	rs[9].DecidedByBoss = true
	rs[9].At = t0.Add(48 * time.Hour).Format(time.RFC3339)
	rv := Record{ID: "revert:app-9", At: t0.Add(time.Hour).Format(time.RFC3339), Role: "app", Kind: KindRevert, Ref: "app-9"}
	if st := Levels(File{Reviews: append(rs, rv)})["app"]; st.Level != 0 || st.Reverted != 1 {
		t.Errorf("先の時刻のレビューを戻しても下がらない: %+v", st)
	}
	// 長い id どうしの戻すが重ならない
	s := newStore(t)
	long := func(c string) Record {
		id := c + "1234567890123456789012345678901234567890123456789012345678901234567890123456789"[:79]
		return Record{ID: id, At: t0.Format(time.RFC3339), Role: "app", Result: OK, DecidedByBoss: true, Title: "t", Likelihood: 80}
	}
	a, b := long("a"), long("a")
	b.ID = b.ID[:78] + "x"
	if err := s.Put([]Record{a, b}); err != nil {
		t.Fatal(err)
	}
	ra, err1 := s.Revert(a.ID)
	rb, err2 := s.Revert(b.ID)
	if err1 != nil || err2 != nil || ra.ID == rb.ID {
		t.Errorf("戻すの id が重なる: %q %q %v %v", ra.ID, rb.ID, err1, err2)
	}
	// 戻したレビューは置き換えられない
	a.Role = "blog"
	if err := s.Put([]Record{a}); err == nil {
		t.Error("戻したレビューを置き換えられた")
	}
}

func TestKindMissingIsReview(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.path, []byte(`{"reviews":[{"id":"x","at":"2026-12-14T10:00:00+09:00","role":"app","result":"ok","decided_by_boss":true,"title":"t"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revert("x"); err != nil {
		t.Errorf("kind の無い記録を戻せない: %v", err)
	}
}
