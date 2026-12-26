package codexrpc

import "testing"

func TestReadsOnlyInside(t *testing.T) {
	t.Parallel()
	read := []commandAction{{Type: "read", Path: "a.go"}}
	search := []commandAction{{Type: "search"}}
	for _, tc := range []struct {
		cmd     string
		actions []commandAction
		want    bool
	}{
		{"/bin/zsh -lc 'sed -n 1,20p a.go'", read, true},
		{`/bin/zsh -lc "rg -n 'foo|bar' internal && cat a.go"`, append(search, read...), true},
		{"cat /w/a.go", []commandAction{{Type: "read", Path: "/w/a.go"}}, true},
		{"cat /etc/passwd", []commandAction{{Type: "read", Path: "/etc/passwd"}}, false},
		{"cat a.go /etc/passwd", read, false},
		{"cat ../secret", read, false},
		{"cat ~/.ssh/id", read, false},
		{"cat $HOME/key", read, false},
		{"cat a.go > b.go", read, false},
		{"rg --pre ./evil x", search, false},
		{"find . -exec ./evil", []commandAction{{Type: "listFiles"}}, false},
		{"go test ./...", []commandAction{{Type: "unknown"}}, false},
		{"cat a.go", nil, false},
	} {
		if got := readsOnlyInside("/w", "/w", tc.cmd, tc.actions); got != tc.want {
			t.Errorf("%q = %v, want %v", tc.cmd, got, tc.want)
		}
	}
	if readsOnlyInside("", "", "cat a.go", read) || readsOnlyInside("/w", "/other", "cat a.go", read) {
		t.Error("must refuse without a root or outside it")
	}
}
