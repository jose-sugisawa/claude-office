package server

import "testing"

// ほかの機械からも開けるときと見本では、ホームのパスを出さない
func TestWarpFixInfo(t *testing.T) {
	if v := warpFixInfo(Config{AllowRemote: true}); v.Exe != "" || v.Restart != "" {
		t.Errorf("allow-remote: %+v", v)
	}
	if v := warpFixInfo(Config{Demo: true}); v.Exe != "" {
		t.Errorf("demo: %+v", v)
	}
	if v := warpFixInfo(Config{}); v.Exe == "" {
		t.Error("want the running program's path")
	}
}
