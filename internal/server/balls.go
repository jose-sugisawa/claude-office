package server

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/jose-sugisawa/claude-office/internal/ball"
)

// handleBalls はボールの API を mux に足す。
//
//	GET  /api/balls          ボール・印・計測（直近7日）
//	POST /api/balls          一覧を丸ごと置き換える（ボスが curl で）  本文: [Ball]
//	POST /api/balls/mark     印を付ける・外す（画面から。ページからは by: "page"、ボスがチャットで聞いた分は by: "chat"）  本文: {id, mark, note, by}
//	                         ページを開いた記録は {mark: "open"}（id は空。ボールの印にはしない）
//	POST /api/balls/relayed  ボスが読んだ印  本文: {marks: [{id, at}]}（at は GET で読んだ印の at）
//
// 書き換えは、ほかのサイトのページから送られたものを断る（sameOrigin）。
func handleBalls(mux *http.ServeMux, cfg Config) {
	store := ball.NewStore(cfg.Balls)
	post := func(path string, max int64, f func(*http.Request) error) {
		mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !sameOrigin(r, cfg.Addr) {
				http.Error(rw, "このページからの POST だけ受け付けます", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(rw, r.Body, max)
			if err := f(r); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			rw.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("/api/balls", func(rw http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodPost:
		default:
			rw.Header().Set("Allow", "GET, HEAD, POST")
			http.Error(rw, "GET か POST だけです", http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodPost {
			if !sameOrigin(r, cfg.Addr) {
				http.Error(rw, "このページからの POST だけ受け付けます", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(rw, r.Body, 1<<20)
			var in []ball.Ball
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			if in == nil { // null で全部消えないように。空にするときは [] を送る
				http.Error(rw, "本文はボールの配列です（全部消すなら [] を送ってください）", http.StatusBadRequest)
				return
			}
			if err := store.Put(in); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		f, err := store.Load()
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(rw, struct {
			Balls []ball.Ball          `json:"balls"`
			Marks map[string]ball.Mark `json:"marks"`
			Stats ball.Stats           `json:"stats"`
		}{f.Balls, f.Marks, store.Stats(f)})
	})
	post("/api/balls/mark", 16<<10, func(r *http.Request) error {
		var in struct{ ID, Mark, Note, By string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return err
		}
		if in.Mark == ball.Open && in.ID == "" {
			return store.Opened()
		}
		return store.SetMark(in.ID, in.Mark, in.Note, in.By)
	})
	post("/api/balls/relayed", 64<<10, func(r *http.Request) error {
		var in struct{ Marks []ball.Read }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return err
		}
		return store.MarkRelayed(in.Marks)
	})
}

// demoBalls は -demo で見せるボール。あなた5つ（手作業3つ・段なし1つ・済んだ1つ）・係2つ・外1つ。
func demoBalls() []ball.Ball {
	day := func(n int) string { return time.Now().AddDate(0, 0, -n).Format("2006-01-02") }
	return []ball.Ball{
		{ID: "app-paging", Title: "ページ送りの PR を出す", Holder: ball.You, Session: "app@review", Urgent: true, Created: day(3),
			Progress: "実装とテストまで。CI は通った", Why: "マージしてよいかの返事待ち", Next: "返事が来たら出す",
			Step: 4, Steps: 5, StepLabel: "レビュー",
			Links: []ball.Link{{Label: "PR #42", URL: "https://github.com/example/app/pull/42"}}},
		{ID: "blog-read", Title: "blog の下書きを読む", Holder: ball.You, Session: "blog@draft", Created: day(1),
			Progress: "見出し3まで書けた", Why: "読んで直す所をメモする", Next: "係が続きを書く", Step: 3, Steps: 5, StepLabel: "読む"},
		{ID: "shop-photos", Title: "shop の写真を差し替える", Holder: ball.You, Island: "shop", Created: day(0),
			Progress: "撮り直しは済んだ", Why: "管理画面で差し替える（手作業）", Next: "済んだを押す", Step: 2, Steps: 3, StepLabel: "差し替え",
			Copy: "https://example.com/admin/products"},
		{ID: "domain", Title: "ドメインの更新の手続き", Holder: ball.You, Created: day(5),
			Why: "期限が来週", Next: "登録の会社の画面で更新を押す", Copy: "https://example.com/domains"},
		{ID: "app-api", Title: "ページ送りの API", Holder: ball.Crew, Session: "app@api", Created: day(0),
			Progress: "一覧の API まで", Why: "テストが通るところまで進めている", Next: "詳細の API", Step: 2, Steps: 4, StepLabel: "一覧"},
		{ID: "blog-images", Title: "blog の画像の権利を確かめる", Holder: ball.Crew, Session: "blog@draft", Created: day(2),
			Progress: "出どころを調べている", Next: "ボスが次の見回りで聞く", Step: 2, Steps: 4, StepLabel: "出どころ"},
		{ID: "app-docs-review", Title: "README の英訳を見てもらう", Holder: ball.Outside, Session: "app@docs", Created: day(2),
			Progress: "英訳を送った", Why: "見てくれる人の返事待ち", Next: "返事が来たら直す", Step: 2, Steps: 3, StepLabel: "見てもらう"},
		{ID: "shop-banner", Title: "shop のバナーを差し替える", Holder: ball.You, Island: "shop", Created: day(1), Step: 3, Steps: 3},
	}
}
