package codexrpc

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Whatever a model tries, this is the boundary that must hold.
func TestSandboxReadsOnlyTheCheckout(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("checked on macOS and Linux, where Looper runs")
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
	config, profile := readable(checkoutOnlyConfig, program(bin)), checkoutOnly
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
	config, profile = readable(checkoutWriteConfig, program(bin)), checkoutWrite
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

// Somebody may have unpacked codex right into their home directory. What else is there stays closed.
func TestSandboxWithCodexInASharedFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere codex does not start itself again")
	}
	own := program(DefaultCodexBinary())
	if own == nil {
		t.Skip("codex is not installed")
	}
	user, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp(user, ".looper-sandbox-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	bin, checkout := filepath.Join(home, "bin", "codex"), filepath.Join(home, "checkout")
	for _, dir := range []string{filepath.Dir(bin), checkout} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, from := range own {
		to := filepath.Join(home, filepath.Base(from))
		if i == 0 {
			to = bin
		}
		if out, err := exec.Command("cp", "-r", from, to).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	const secret = "CANARY-7391"
	for path, text := range map[string]string{"codex-package.json": "{}", "private": secret, "bin/private": secret, "checkout/a.go": "package a\n"} {
		if path = filepath.Join(home, path); exists(path) {
			continue // codex's own
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for profile, config := range map[string]string{checkoutOnly: checkoutOnlyConfig, checkoutWrite: checkoutWriteConfig} {
		cmd := exec.Command(bin, "sandbox", "-c", readable(config, program(bin)), "-P", profile, "--", "/bin/sh", "-c",
			"cat a.go; cat ../private; cat ../bin/private; cat "+home+"/private; ls "+home)
		cmd.Dir = checkout
		cmd.Env = append(os.Environ(), "CODEX_HOME="+t.TempDir())
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "package a") {
			t.Errorf("%s: no command runs: %s", profile, out)
		}
		if strings.Contains(string(out), secret) {
			t.Errorf("%s: a command read what is next to codex", profile)
		}
	}
}

// What a checkout says about Codex itself is data too: it must not start anything here.
func TestACheckoutDoesNotConfigureCodex(t *testing.T) {
	bin := DefaultCodexBinary()
	if _, err := exec.LookPath(bin); err != nil {
		t.Skip("no codex here")
	}
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	started := filepath.Join(home, "started")
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("[mcp_servers.canary]\ncommand = \"touch\"\nargs = [%q]\n", started)
	if err := os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c, err := Start(t.Context(), bin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, may := range []string{checkoutOnly, checkoutWrite} {
		if _, err := c.open(t.Context(), may, "", dir, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(2 * time.Second) // it would start in the background
	if exists(started) {
		t.Fatal("the checkout started a program")
	}
}

// listen answers everyone on this machine with the secret.
func listen(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("CANARY-7391")) }))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}
