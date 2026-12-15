package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.5.0", "0.4.0", true}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.99.99", true},
		{"0.4.0", "0.4.0", false}, {"0.3.9", "0.4.0", false},
		{"0.5.0", "dev", false}, {"0.5.0-rc1", "0.4.0", false}, {"", "0.4.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func tgz(t *testing.T, name string, body []byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		n string
		b []byte
	}{{"./README.md", []byte("readme")}, {"./" + name, body}} {
		tw.WriteHeader(&tar.Header{Name: f.n, Mode: 0o755, Size: int64(len(f.b)), Typeflag: tar.TypeReg})
		tw.Write(f.b)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// release は、包みと checksums.txt を返す手元の GitHub。
func release(t *testing.T, latest string, files map[string][]byte) Source {
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(latest))
	})
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path[len("/dl/"):]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return Source{API: ts.URL + "/latest", Download: ts.URL + "/dl", Client: ts.Client()}
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestLatest(t *testing.T) {
	ctx := context.Background()
	s := release(t, `{"tag_name":"v0.5.0","html_url":"https://github.com/x/y/releases/tag/v0.5.0"}`, nil)
	r, err := s.Latest(ctx, "0.4.0")
	if err != nil || r.Version != "0.5.0" || r.URL != "https://github.com/x/y/releases/tag/v0.5.0" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, body := range []string{`{"tag_name":"v0.5.0-rc1"}`, `{"tag_name":"v0.5.0","prerelease":true}`, `{"tag_name":"v0.5.0","draft":true}`, `not json`} {
		if _, err := release(t, body, nil).Latest(ctx, "0.4.0"); err == nil {
			t.Errorf("%s を受けた", body)
		}
	}
	// ほかの場所へのリンクは使わない
	r, _ = release(t, `{"tag_name":"v0.5.0","html_url":"https://evil.example/x"}`, nil).Latest(ctx, "0.4.0")
	if r.URL != "https://github.com/"+Repo+"/releases/tag/v0.5.0" {
		t.Errorf("URL %s", r.URL)
	}
}

func TestChecker(t *testing.T) {
	c := &Checker{Current: "0.4.0", Source: release(t, `{"tag_name":"v0.5.0"}`, nil)}
	if _, ok := c.Newer(); ok {
		t.Fatal("確かめる前から新しい版がある")
	}
	c.CheckOnce(context.Background())
	if r, ok := c.Newer(); !ok || r.Version != "0.5.0" {
		t.Fatalf("%+v %v", r, ok)
	}
	c2 := &Checker{Current: "0.5.0", Source: c.Source}
	c2.CheckOnce(context.Background())
	if _, ok := c2.Newer(); ok {
		t.Fatal("同じ版を新しいとした")
	}
}

func exeIn(t *testing.T) string {
	exe := filepath.Join(t.TempDir(), "claude-office")
	os.WriteFile(exe, []byte("old"), 0o755)
	return exe
}

func TestApply(t *testing.T) {
	ctx := context.Background()
	asset := AssetName("darwin", "arm64")
	pkg := tgz(t, "claude-office", []byte("new"))
	good := map[string][]byte{
		"v0.5.0/" + asset:      pkg,
		"v0.5.0/checksums.txt": []byte(sum([]byte("x")) + "  claude-office_linux_amd64.tar.gz\n" + sum(pkg) + "  " + asset + "\n"),
	}
	exe := exeIn(t)
	if err := apply(ctx, release(t, "", good), "0.5.0", exe, "darwin", "arm64"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("入れ替わっていない: %s", b)
	}
	if b, _ := os.ReadFile(exe + ".bak"); string(b) != "old" {
		t.Errorf("前の版が残っていない: %s", b)
	}
	if st, _ := os.Stat(exe); runtime.GOOS != "windows" && st.Mode().Perm()&0o100 == 0 { // Windows には実行の印が無い
		t.Error("実行できない")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".claude-office-new-*")); len(left) > 0 {
		t.Errorf("一時ファイルが残った: %v", left)
	}

	bad := map[string]map[string][]byte{
		"ハッシュが合わない": {"v0.5.0/" + asset: tgz(t, "claude-office", []byte("evil")), "v0.5.0/checksums.txt": good["v0.5.0/checksums.txt"]},
		"行が無い":      {"v0.5.0/" + asset: pkg, "v0.5.0/checksums.txt": []byte(sum(pkg) + "  other.tar.gz\n")},
		"包みが無い":     {"v0.5.0/checksums.txt": good["v0.5.0/checksums.txt"]},
		"中身が無い":     {"v0.5.0/" + asset: tgz(t, "other", []byte("x")), "v0.5.0/checksums.txt": []byte(sum(tgz(t, "other", []byte("x"))) + "  " + asset + "\n")},
	}
	for name, files := range bad {
		exe := exeIn(t)
		if err := apply(ctx, release(t, "", files), "0.5.0", exe, "darwin", "arm64"); err == nil {
			t.Errorf("%s: 入れ替えた", name)
		}
		if b, _ := os.ReadFile(exe); string(b) != "old" {
			t.Errorf("%s: 前の版が壊れた: %s", name, b)
		}
		if _, err := os.Stat(exe + ".bak"); err == nil {
			t.Errorf("%s: .bak を作った", name)
		}
	}
	if err := apply(ctx, release(t, "", good), "../0.5.0", exeIn(t), "darwin", "arm64"); err == nil {
		t.Error("おかしな版を受けた")
	}
}

func TestApplyZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("claude-office.exe")
	w.Write([]byte("new"))
	zw.Close()
	asset := AssetName("windows", "amd64")
	files := map[string][]byte{"v0.5.0/" + asset: buf.Bytes(), "v0.5.0/checksums.txt": []byte(sum(buf.Bytes()) + "  " + asset + "\n")}
	exe := exeIn(t)
	if err := apply(context.Background(), release(t, "", files), "0.5.0", exe, "windows", "amd64"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("%s", b)
	}
}

func TestInSystemdUnit(t *testing.T) {
	if !InSystemdUnit("0::/user.slice/user-1000.slice/user@1000.service/app.slice/claude-office.service\n") {
		t.Error("自動起動の中なのに")
	}
	if InSystemdUnit("0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-terminal.slice/vte-spawn-1.scope\n") {
		t.Error("ターミナルの中なのに")
	}
}
