package codexrpc

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOnlyCodexItselfBecomesReadable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere codex does not start itself again")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(path string) string {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, npm := range []string{"beside/@openai/", "inside/@openai/codex/node_modules/@openai/"} {
		top := filepath.Dir(npm)
		if npm[0] == 'i' {
			top = "inside/@openai"
		}
		launcher := put(top + "/codex/bin/codex.js")
		native := put(npm + "codex-linux-x64/vendor/x/bin/codex")
		pkg := filepath.Dir(put(npm + "codex-linux-x64/vendor/x/codex-package.json"))
		link := filepath.Join(root, filepath.Dir(top), "codex")
		if err := os.Symlink(launcher, link); err != nil {
			t.Fatal(err)
		}
		for _, bin := range []string{link, native} {
			if got := program(bin); got != pkg {
				t.Errorf("%s: %q instead of %q", bin, got, pkg)
			}
		}
	}
	// Alone in somebody's folder, the folder stays closed.
	if alone := put("home/bin/codex"); program(alone) != alone {
		t.Errorf("%q instead of %q", program(alone), alone)
	}
	if got := program(filepath.Join(root, "none")); got != "" {
		t.Errorf("%q for no program", got)
	}
}
