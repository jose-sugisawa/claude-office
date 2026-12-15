package autostart

import (
	"testing"
)

func TestSystemdQuote(t *testing.T) {
	if got := systemdQuote(`/home/a b/100%/$x/claude-office`); got != `"/home/a b/100%%/$$x/claude-office"` {
		t.Errorf("got %s", got)
	}
}

func TestExeIn(t *testing.T) {
	for _, c := range []struct{ goos, body, want string }{
		{"darwin", "<key>ProgramArguments</key>\n  <array><string>/Users/a b/&amp;bin/claude-office</string><string>serve</string>", "/Users/a b/&bin/claude-office"},
		{"linux", "[Service]\nExecStart=" + systemdQuote("/home/a/50%$x/claude-office") + " serve -addr 127.0.0.1:7777\n", "/home/a/50%$x/claude-office"},
		{"windows", "CreateObject(\"WScript.Shell\").Run \"\"\"C:\\a \"\"q\"\"\\claude-office.exe\"\" serve -addr 127.0.0.1:7777\", 0, False\r\n", `C:\a "q"\claude-office.exe`},
	} {
		if got, ok := exeIn(c.goos, c.body); !ok || got != c.want {
			t.Errorf("%s: %q %v", c.goos, got, ok)
		}
	}
	if _, ok := exeIn("linux", "nothing"); ok {
		t.Error("無いのに読めた")
	}
}
