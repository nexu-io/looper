package codexrpc

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Whatever a model tries, this is the boundary that must hold.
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
	config, profile := checkoutOnlyConfig, checkoutOnly
	run := func(command string) string {
		cmd := exec.Command(bin, "sandbox", "-c", config, "-P", profile, "--", "/bin/sh", "-c", command)
		cmd.Dir = checkout
		cmd.Env = append(os.Environ(), "CODEX_HOME="+t.TempDir())
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := run("cat a.go"); !strings.Contains(out, "package a") {
		t.Fatalf("cannot read the checkout: %s", out)
	}
	outside := []string{
		"cat " + inHome + "/s", "cat ../s", "cat " + inTmp + "/s", "cat " + tmpDirSecret,
		"sed -n '1r" + inHome + "/s' a.go", "sed -n '1r" + inTmp + "/s' a.go",
	}
	for _, c := range outside {
		if out := run(c); strings.Contains(out, secret) {
			t.Errorf("%s read a file outside the checkout", c)
		}
	}
	run("echo x > b")
	if _, err := os.Stat(filepath.Join(checkout, "b")); err == nil {
		t.Error("the sandbox allowed a write")
	}
	// Whoever writes a fix may change the checkout, and still nothing else.
	config, profile = checkoutWriteConfig, checkoutWrite
	if run("echo x > b"); !exists(filepath.Join(checkout, "b")) {
		t.Error("a fix cannot be written")
	}
	for _, c := range append(outside, "ln ../s hard; cat hard", "ln -s ../s soft; cat soft", "mv ../s here; cat here") {
		if out := run(c); strings.Contains(out, secret) {
			t.Errorf("%s read a file outside the checkout", c)
		}
	}
	run("mkdir -p .git/hooks; echo x > .git/hooks/post-commit; echo x > ../out; echo x > " + inTmp + "/out")
	for _, f := range []string{filepath.Join(checkout, ".git", "hooks", "post-commit"), filepath.Join(inHome, "out"), filepath.Join(inTmp, "out")} {
		if exists(f) {
			t.Errorf("wrote %s", f)
		}
	}
	if out := run("/usr/bin/curl -sS -m 3 --noproxy '*' http://" + listen(t)); strings.Contains(out, secret) {
		t.Error("reached the network")
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// listen answers everyone on this machine with the secret.
func listen(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("CANARY-7391")) }))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}
