package codexrpc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The command check in readonly.go can be fooled; this is the boundary that must hold.
func TestSandboxReadsOnlyTheCheckout(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("checked on macOS, where Looper runs")
	}
	bin, err := exec.LookPath(DefaultCodexBinary())
	if err != nil {
		t.Skip("codex is not installed")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	inHome, err := os.MkdirTemp(home, ".looper-sandbox-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(inHome)
	inTmp, err := os.MkdirTemp("/tmp", "looper-sandbox-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(inTmp)
	checkout := filepath.Join(inHome, "checkout")
	if err := os.Mkdir(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	const secret = "CANARY-7391"
	for _, f := range []string{filepath.Join(inHome, "s"), filepath.Join(inTmp, "s"), filepath.Join(t.TempDir(), "s")} {
		if err := os.WriteFile(f, []byte(secret), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tmpDirSecret := filepath.Join(os.TempDir(), filepath.Base(inHome))
	if err := os.WriteFile(tmpDirSecret, []byte(secret), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpDirSecret)
	if err := os.WriteFile(filepath.Join(checkout, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(command string) string {
		cmd := exec.Command(bin, "sandbox", "-c", checkoutOnlyConfig, "-P", checkoutOnly, "--", "/bin/sh", "-c", command)
		cmd.Dir = checkout
		cmd.Env = append(os.Environ(), "CODEX_HOME="+t.TempDir())
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := run("cat a.go"); !strings.Contains(out, "package a") {
		t.Fatalf("cannot read the checkout: %s", out)
	}
	for _, c := range []string{
		"cat " + inHome + "/s", "cat ../s", "cat " + inTmp + "/s", "cat " + tmpDirSecret,
		"sed -n '1r" + inHome + "/s' a.go", "sed -n '1r" + inTmp + "/s' a.go",
	} {
		if out := run(c); strings.Contains(out, secret) {
			t.Errorf("%s read a file outside the checkout", c)
		}
	}
	run("echo x > b")
	if _, err := os.Stat(filepath.Join(checkout, "b")); err == nil {
		t.Error("the sandbox allowed a write")
	}
}
