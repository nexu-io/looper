package codexrpc

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestOnlyCodexItselfBecomesReadable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere codex does not start itself again")
	}
	arch, other := [2]string{"x64", "x86_64"}, [2]string{"arm64", "aarch64"}
	if runtime.GOARCH == "arm64" {
		arch, other = other, arch
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(root, "a [b] *") // all of it is allowed in a path, and none of it is a pattern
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
	// unpack puts codex's own package into a folder that has something else in it too.
	unpack := func(dir string) []string {
		put(dir + "/private")
		put(dir + "/bin/private")
		own := []string{put(dir + "/bin/codex"), put(dir + "/codex-package.json")}
		for _, sub := range []string{"codex-resources", "codex-path"} {
			own = append(own, filepath.Dir(put(dir+"/"+sub+"/tool")))
		}
		return own
	}
	check := func(bin string, want []string) {
		t.Helper()
		if got := program(bin); !slices.Equal(got, want) {
			t.Errorf("%s: %q instead of %q", bin, got, want)
		}
	}
	for name, at := range map[string]string{
		"beside": "beside/@openai/codex-linux-",
		"inside": "inside/@openai/codex/node_modules/@openai/codex-linux-",
		"itself": "itself/@openai/codex",
	} {
		launcher := put(name + "/@openai/codex/bin/codex.js")
		if name != "itself" { // npm can be told to install the packages of several platforms
			unpack(at + other[0] + "/vendor/" + other[1] + "-unknown-linux-musl")
			at += arch[0]
		}
		own := unpack(at + "/vendor/" + arch[1] + "-unknown-linux-musl")
		link := filepath.Join(root, name, "codex")
		if err := os.Symlink(launcher, link); err != nil {
			t.Fatal(err)
		}
		check(link, own)
		check(own[0], own)
	}
	own := unpack("home")
	check(own[0], own)
	alone := put("alone/bin/codex")
	check(alone, []string{alone})
	check(filepath.Join(root, "none"), nil)
}
