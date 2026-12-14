package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jose-sugisawa/claude-office/internal/review"
)

// keepDecided は、画面に返す「ボスが代わりに決めた」記録の数（新しい順）。
const keepDecided = 200

// decided は「ボスが決めた一覧」の1行。戻した記録があれば Reverted と、その記録の id・伝えたか。
type decided struct {
	review.Record
	Reverted bool   `json:"reverted,omitempty"`
	RevertID string `json:"revert_id,omitempty"`
	Relayed  bool   `json:"relayed,omitempty"`
}

// handleReviews は、ボスのレビューの記録（係の段）の API を mux に足す。
//
//	GET  /api/reviews          係ごとの段（roles）・段の条件（steps）・ボスが代わりに決めた一覧（decided、新しい順）
//	POST /api/reviews          レビューを足す・置き換える（ボスが curl で）  本文: [Record]
//	POST /api/reviews/revert   ボスが代わりに決めたことを戻す（画面から）  本文: {ref}
//	POST /api/reviews/relayed  ボスが「戻す」を係に伝え終えた印  本文: {ids: [revert の id]}
//
// 書き換えは、ほかのサイトのページから送られたものを断る（sameOrigin）。
func handleReviews(mux *http.ServeMux, cfg Config) {
	store := review.NewStore(cfg.Reviews)
	post := func(path string, max int64, f func(*http.Request) (any, error)) {
		mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !sameOrigin(r, cfg.Addr) {
				http.Error(rw, "このページからの POST だけ受け付けます", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(rw, r.Body, max)
			v, err := f(r)
			if err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			if v == nil {
				rw.WriteHeader(http.StatusNoContent)
				return
			}
			writeJSON(rw, v)
		})
	}
	mux.HandleFunc("/api/reviews", func(rw http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		case http.MethodPost:
			if !sameOrigin(r, cfg.Addr) {
				http.Error(rw, "このページからの POST だけ受け付けます", http.StatusForbidden)
				return
			}
			var in []review.Record
			if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 1<<20)).Decode(&in); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			if err := store.Put(in); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			rw.WriteHeader(http.StatusNoContent)
			return
		default:
			rw.Header().Set("Allow", "GET, HEAD, POST")
			http.Error(rw, "GET か POST だけです", http.StatusMethodNotAllowed)
			return
		}
		f, err := store.Load()
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(rw, struct {
			Roles   map[string]review.Status `json:"roles"`
			Steps   []review.Step            `json:"steps"`
			Window  int                      `json:"window"`
			Decided []decided                `json:"decided"`
		}{review.Levels(f), review.Steps, review.Window, decidedList(f)})
	})
	post("/api/reviews/revert", 16<<10, func(r *http.Request) (any, error) {
		var in struct{ Ref string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		return store.Revert(in.Ref)
	})
	post("/api/reviews/relayed", 64<<10, func(r *http.Request) (any, error) {
		var in struct{ IDs []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		return nil, store.MarkRelayed(in.IDs)
	})
}

// decidedList は、ボスが代わりに決めたレビューを新しい順に返す（戻したものには印）。
func decidedList(f review.File) []decided {
	rev := map[string]review.Record{}
	for _, r := range f.Reviews {
		if r.Kind == review.KindRevert {
			rev[r.Ref] = r
		}
	}
	out := []decided{}
	for _, r := range f.Reviews {
		if r.Kind == review.KindRevert || !r.DecidedByBoss {
			continue
		}
		d := decided{Record: r}
		if v, ok := rev[r.ID]; ok {
			d.Reverted, d.RevertID, d.Relayed = true, v.ID, v.Relayed
		}
		out = append(out, d)
	}
	at := func(d decided) time.Time { t, _ := time.Parse(time.RFC3339, d.At); return t } // 時差の違う文字列のままでは時刻の順にならない
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]).After(at(out[j])) })
	if len(out) > keepDecided {
		out = out[:keepDecided]
	}
	return out
}

// demoReviews は -demo で見せるレビューの記録。アプリ開発の島に4つの段がそろう（docs 名人・review 親方・api 職人・ios 見習い）。
// blog は親方だったが、ボスが代わりに決めたことを1つ戻されて職人にいる。今日ボスが代わりに決めたものが3つ。
func demoReviews(now time.Time) []review.Record {
	var out []review.Record
	add := func(role string, n int, start time.Time, fixEvery int) {
		for i := 0; i < n; i++ {
			res := review.OK
			if fixEvery > 0 && i%fixEvery == fixEvery-1 {
				res = review.Fix
			}
			at := start.Add(time.Duration(i) * 97 * time.Minute)
			out = append(out, review.Record{ID: strings.ReplaceAll(role, "@", ".") + "-" + strconv.Itoa(i), At: at.Format(time.RFC3339), Role: role, Result: res})
		}
	}
	days := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	add("app@docs", 64, days(30), 0)
	add("app@review", 36, days(20), 12)
	add("app@api", 14, days(12), 7)
	add("app@ios", 5, days(4), 3)
	add("blog@draft", 34, days(25), 0)
	add("research@market", 8, days(6), 4)
	boss := func(id, role, title, basis, undo string, like int, ago time.Duration) review.Record {
		return review.Record{ID: id, At: now.Add(-ago).Format(time.RFC3339), Role: role, Result: review.OK, Title: title,
			DecidedByBoss: true, Likelihood: like, Basis: basis, Undo: undo}
	}
	out = append(out,
		boss("blog-spacing", "blog@draft", "見出しの字間を .08em にそろえる", "前に同じ字間で決めた", "字間を .06em に戻す", 90, 50*time.Minute),
		boss("app-empty", "app@review", "空の一覧の文を「まだありません」に", "ほかの画面と同じ言い方", "文を元に戻す", 85, 2*time.Hour),
		boss("docs-links", "app@docs", "README のリンクを相対パスにそろえる", "前に同じ書き方で決めた", "絶対パスに戻す", 75, 3*time.Hour),
		boss("blog-button", "blog@draft", "保存ボタンを右に寄せる", "ほかの画面と同じ並び", "左に戻す", 80, 50*time.Hour),
	)
	return out
}
