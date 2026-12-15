// Package update は、新しい版が出たかを GitHub のリリースに確かめ、頼まれたら入れ替える。
//
// 確かめるのはリリースの版（0.5.0 の形）で動いているときだけ。黙って入れ替えることはせず、
// 画面の［更新する］か claude-office update で頼まれたときだけ入れ替える。
// 入れ替えは checksums.txt と突き合わせてから、別の名前で置いて名前を付け替える
// （動いている実行ファイルに上から書くと、macOS が次の起動を止めるため）。前の版は .bak に残す。
package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Repo はリリースを取る GitHub のリポジトリ。
const Repo = "jose-sugisawa/claude-office"

// NoCheckEnv が空でなければ、新しい版を確かめない（GitHub に問い合わせない）。
const NoCheckEnv = "CLAUDE_OFFICE_NO_UPDATE_CHECK"

// Every は、確かめる間あい。Timeout は1回の問い合わせの上限。
const (
	Every   = 24 * time.Hour
	Timeout = 10 * time.Second
)

// maxDownload は、ダウンロードする包みの大きさの上限。
const maxDownload = 64 << 20

var releaseRe = regexp.MustCompile(`^(\d{1,4})\.(\d{1,4})\.(\d{1,4})$`)

// IsRelease は、v がリリースの版（0.5.0 の形。v は付けない）かを返す。dev や仮の版では確かめない。
func IsRelease(v string) bool { return releaseRe.MatchString(v) }

// Newer は、a が b より新しいリリースの版かを返す。どちらかがリリースの形でなければ false。
func Newer(a, b string) bool {
	pa, pb := releaseRe.FindStringSubmatch(a), releaseRe.FindStringSubmatch(b)
	if pa == nil || pb == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// Release は、GitHub の最新のリリース。
type Release struct {
	Version string `json:"version"` // v を外した版（0.5.0）
	URL     string `json:"url"`     // リリースのページ（変わったこと）
}

// Source は、リリースを取りに行く先。テストでは手元のサーバーに向ける。
type Source struct {
	API      string // 最新のリリースを返す URL
	Download string // 包みの置き場所。<Download>/v<版>/<包みの名前>
	Client   *http.Client
}

// GitHub は本物の取りに行く先。
func GitHub() Source {
	return Source{
		API:      "https://api.github.com/repos/" + Repo + "/releases/latest",
		Download: "https://github.com/" + Repo + "/releases/download",
		Client:   &http.Client{Timeout: 2 * time.Minute},
	}
}

func (s Source) get(ctx context.Context, url, ua string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua) // 送るのは版だけ
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp, nil
}

// Latest は、最新のリリースを問い合わせる。
func (s Source) Latest(ctx context.Context, current string) (Release, error) {
	resp, err := s.get(ctx, s.API, "claude-office/"+current)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	var r struct {
		Tag        string `json:"tag_name"`
		URL        string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return Release{}, err
	}
	v := strings.TrimPrefix(r.Tag, "v")
	if r.Draft || r.Prerelease || !IsRelease(v) {
		return Release{}, fmt.Errorf("最新のリリースの版が読めません: %q", r.Tag)
	}
	if !strings.HasPrefix(r.URL, "https://github.com/") {
		r.URL = "https://github.com/" + Repo + "/releases/tag/v" + v
	}
	return Release{Version: v, URL: r.URL}, nil
}

// Checker は、裏で新しい版を確かめ続け、見つけた版を覚えておく。
type Checker struct {
	Current string
	Source  Source

	mu     sync.Mutex
	latest Release
}

// Enabled は、この版・この環境で確かめるかを返す。
func Enabled(current string) bool {
	return IsRelease(current) && os.Getenv(NoCheckEnv) == ""
}

// Run は、すぐに1回、そのあと Every ごとに確かめる。ctx が終わるまで戻らない。失敗は黙って次を待つ。
func (c *Checker) Run(ctx context.Context) {
	for {
		c.CheckOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(Every):
		}
	}
}

// CheckOnce は1回だけ確かめる（Timeout で打ち切る）。
func (c *Checker) CheckOnce(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	r, err := c.Source.Latest(ctx, c.Current)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.latest = r
	c.mu.Unlock()
}

// Newer は、今の版より新しいリリースを見つけていればそれを返す。
func (c *Checker) Newer() (Release, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if Newer(c.latest.Version, c.Current) {
		return c.latest, true
	}
	return Release{}, false
}

// AssetName は、この OS・チップ用の包みの名前（release.yml が作る名前）。
func AssetName(goos, goarch string) string {
	if goos == "windows" {
		return "claude-office_" + goos + "_" + goarch + ".zip"
	}
	return "claude-office_" + goos + "_" + goarch + ".tar.gz"
}

func exeName(goos string) string {
	if goos == "windows" {
		return "claude-office.exe"
	}
	return "claude-office"
}

// Apply は、版 version の包みを取り、checksums.txt と突き合わせてから exe と入れ替える。
// 前の exe は exe+".bak" に残す。失敗したら exe はそのまま。
func Apply(ctx context.Context, s Source, version, exe string) error {
	return apply(ctx, s, version, exe, runtime.GOOS, runtime.GOARCH)
}

func apply(ctx context.Context, s Source, version, exe, goos, goarch string) error {
	if !IsRelease(version) {
		return fmt.Errorf("版の形が違います: %q", version)
	}
	asset := AssetName(goos, goarch)
	base := s.Download + "/v" + version + "/"
	ua := "claude-office-update/" + version

	sums, err := s.fetch(ctx, base+"checksums.txt", ua, 1<<20)
	if err != nil {
		return fmt.Errorf("checksums.txt を取れません: %w", err)
	}
	want, err := sumOf(sums, asset)
	if err != nil {
		return err
	}
	pkg, err := s.fetch(ctx, base+asset, ua, maxDownload)
	if err != nil {
		return fmt.Errorf("%s を取れません: %w", asset, err)
	}
	got := sha256.Sum256(pkg)
	if hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("%s が checksums.txt と合いません（壊れたか、書き換えられています）。入れ替えませんでした", asset)
	}
	bin, err := extract(pkg, exeName(goos), goos == "windows")
	if err != nil {
		return err
	}
	return replace(exe, bin)
}

func (s Source) fetch(ctx context.Context, url, ua string, max int64) ([]byte, error) {
	resp, err := s.get(ctx, url, ua)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errors.New("大きすぎます")
	}
	return b, nil
}

// sumOf は、checksums.txt（sha256sum の出力）から name の行のハッシュを返す。
func sumOf(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			if _, err := hex.DecodeString(f[0]); err == nil {
				return strings.ToLower(f[0]), nil
			}
		}
	}
	return "", fmt.Errorf("checksums.txt に %s の行がありません", name)
}

// extract は、包み（tar.gz か zip）から、いちばん上に置かれた name を取り出す。
func extract(pkg []byte, name string, isZip bool) ([]byte, error) {
	clean := func(p string) string { return strings.TrimPrefix(filepath.ToSlash(p), "./") }
	if isZip {
		zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if clean(f.Name) == name {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return readMax(rc)
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(pkg))
		if err != nil {
			return nil, err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if h.Typeflag == tar.TypeReg && clean(h.Name) == name {
				return readMax(tr)
			}
		}
	}
	return nil, fmt.Errorf("包みの中に %s がありません", name)
}

func readMax(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxDownload || len(b) == 0 {
		return nil, errors.New("実行ファイルの大きさがおかしいので、入れ替えませんでした")
	}
	return b, nil
}

// replace は、bin を exe の隣に別の名前で書いてから、名前を付け替えて入れ替える。前の exe は .bak に残す。
// 動いている exe そのものには書かない（macOS は、中身の変わった実行ファイルを次の起動で止める）。
func replace(exe string, bin []byte) error {
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".claude-office-new-*")
	if err != nil {
		return fmt.Errorf("%s に書けません: %w", dir, err)
	}
	defer os.Remove(tmp.Name()) // 付け替えたあとは無いので何もしない
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	bak := exe + ".bak"
	os.Remove(bak)
	if err := os.Rename(exe, bak); err != nil {
		return fmt.Errorf("前の版を %s に残せません: %w", bak, err)
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		os.Rename(bak, exe) // 前の版に戻す
		return fmt.Errorf("入れ替えられませんでした: %w", err)
	}
	return nil
}
