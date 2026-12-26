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
	} {
		if got := readsOnlyInside("/w", "/w", tc.cmd, tc.actions); got != tc.want {
			t.Errorf("%q = %v, want %v", tc.cmd, got, tc.want)
		}
	}
	if readsOnlyInside("", "", "cat a.go", read) || readsOnlyInside("/w", "/other", "cat a.go", read) {
		t.Error("must refuse without a root or outside it")
	}
}

func TestOnlyReaders(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]bool{
		`/bin/zsh -lc 'cat 712/*'`:                                                                  true,
		`/bin/zsh -lc 'cat 6/a_b.md 6/c.d.md'`:                                                      true,
		`/bin/zsh -lc 'ls 599; rg "599" index.md | head; tail -n 32 index.md'`:                      true,
		`/bin/zsh -lc "rg -i -l 'worktree teardown|#512\\b|^x\$' . | cut -d/ -f2 | sort | uniq -c"`: true,
		`/bin/zsh -lc 'ls 685; rg '"'"'^#?685'"'"' index.md && sed -n 1,20p 685/x.md'`:              true,
		`/bin/bash -lc 'cat /w/a.go || wc -l ./*.go'`:                                               true,
		"cat a.go": true,

		`/bin/zsh -lc 'cat 640/$f'`:                       false,
		`/bin/zsh -lc 'tail -100 6/$(ls 6 | tail -1)'`:    false,
		"/bin/zsh -lc 'cat `ls`'":                         false,
		`/bin/zsh -lc 'cat "$(env)"'`:                     false,
		`/bin/zsh -lc "cat \"\$HOME/x\""`:                 false,
		`/bin/zsh -lc 'env'`:                              false,
		`/bin/zsh -lc 'cat a; env'`:                       false,
		"/bin/zsh -lc 'cat a\nenv'":                       false,
		`/bin/zsh -lc 'cat a & env'`:                      false,
		`/bin/zsh -lc 'cat a |& env'`:                     false,
		`/bin/zsh -lc 'cat <(env)'`:                       false,
		`/bin/zsh -lc 'cat a > b'`:                        false,
		`/bin/zsh -lc 'ls x*(e:env:)'`:                    false,
		`/bin/zsh -lc 'cat ../x'`:                         false,
		`/bin/zsh -lc 'cat a/../../x'`:                    false,
		`/bin/zsh -lc 'cat /etc/passwd'`:                  false,
		`/bin/zsh -lc 'cat /w/../etc/passwd'`:             false,
		`/bin/zsh -lc 'cat ~/x'`:                          false,
		`/bin/zsh -lc 'rg --pre=./evil x'`:                false,
		`/bin/zsh -lc 'rg "--pre" evil x'`:                false,
		`/bin/zsh -lc 'rg x *'`:                           false, // a file can be named --pre=./evil
		`/bin/zsh -lc "rg x ''*"`:                         false,
		`/bin/zsh -lc 'rg -f/etc/passwd x'`:               false,
		`/bin/zsh -lc 'rg -L x'`:                          false,
		`/bin/zsh -lc 'sort --compress-program=./evil a'`: false,
		`/bin/zsh -lc 'sort -uo b a'`:                     false,
		`/bin/zsh -lc 'tail -f a'`:                        false,
		`/bin/zsh -lc 'sed -n "1e env" a'`:                false,
		`/bin/zsh -lc 'sed -i s/a/b/ a'`:                  false,
		`/bin/zsh -lc 'FOO=1 cat a'`:                      false,
		`/bin/zsh -lc 'c\at a'`:                           false,
		`/bin/zsh -lc 'cat a' env`:                        false,
		`/bin/zsh -lc 'cat a'; env`:                       false,
		`/bin/zsh -lc 'cat "a'`:                           false,
		`/bin/zsh -lc 'xargs cat'`:                        false,
		"":                                                false,
	} {
		if got := onlyReaders("/w", cmd); got != want {
			t.Errorf("%s = %v, want %v", cmd, got, want)
		}
	}
}
