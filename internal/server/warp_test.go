package server

import (
	"runtime"
	"testing"
)

// ほかの機械からも開けるときと見本では、ホームのパスを出さない
func TestWarpFixInfo(t *testing.T) {
	if v := warpFixInfo(Config{AllowRemote: true}); v.Exe != "" || v.Restart != "" {
		t.Errorf("allow-remote: %+v", v)
	}
	if v := warpFixInfo(Config{Demo: true}); v.Exe != "" {
		t.Errorf("demo: %+v", v)
	}
	t.Setenv("XPC_SERVICE_NAME", "dev.claude-office")
	if runtime.GOOS == "darwin" {
		if v := warpFixInfo(Config{}); v.Exe == "" || v.Restart == "" || v.Terminal {
			t.Errorf("launchd: %+v", v)
		}
	}
	t.Setenv("XPC_SERVICE_NAME", "")
	t.Setenv("TERM_PROGRAM", "Apple_Terminal")
	if v := warpFixInfo(Config{}); v.Exe != "" || v.Restart != "" || !v.Terminal {
		t.Errorf("terminal: %+v", v)
	}
	t.Setenv("TERM_PROGRAM", "")
	if v := warpFixInfo(Config{}); v.Exe != "" || v.Restart != "" || v.Terminal {
		t.Errorf("unknown: %+v", v)
	}
}
