package infrastructure

import (
	"strings"
	"testing"
)

func TestOSAScriptArgsKeepTextOutOfScript(t *testing.T) {
	title := `X-Extract`
	message := `Failed: https://x.com/a" & do shell script "touch /tmp/pwned`
	args := osascriptArgs(title, message)
	for i := 0; i+1 < len(args); i += 2 {
		if args[i] == "-e" && strings.Contains(args[i+1], "do shell script") {
			t.Fatalf("message leaked into script source: %q", args[i+1])
		}
	}
	if got := args[len(args)-2:]; got[0] != title || got[1] != message {
		t.Fatalf("argv = %q", got)
	}
}

func TestTruncateStringPreservesUTF8Runes(t *testing.T) {
	got := truncateString("你好世界测试标题", 4)
	if got != "你好世界..." {
		t.Fatalf("got %q, want %q", got, "你好世界...")
	}
}
