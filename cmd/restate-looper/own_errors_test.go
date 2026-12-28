package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestOwnErrorsWakeOnceAndShowHowLongTheyLast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, woken := newTestChannel(t)
		for i := range 180 { // every ten minutes, for 30 hours
			c.report(errors.New("o/r#" + string(rune('0'+i%10)) + ": judgment failed: turn 01a2-" + strings.Repeat("7", i%5+1) + " EOF\nmore"))
			time.Sleep(10 * time.Minute)
		}
		if n := len(factsOf(t, c, 0)); n != 30 || len(*woken) != 1 {
			t.Fatal(n, *woken)
		}
		c.report(errors.New("something else"))
		time.Sleep(25 * time.Hour)
		c.report(errors.New("something else"))
		if len(*woken) != 3 {
			t.Fatal(*woken)
		}
		c.repos = map[string]bool{"o/r": true}
		c.report(errors.New("nobody here can fix Looper"))
		if n := len(factsOf(t, c, 0)); n != 32 {
			t.Fatal(n)
		}
	})
}

func TestACrashIsReportedOnce(t *testing.T) {
	defer func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) }()
	c, _ := newTestChannel(t)
	path := filepath.Join(t.TempDir(), "crash")
	if err := os.WriteFile(path, []byte("panic: boom\n\ngoroutine 1 [running]:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write := c.ledger.Write
	c.ledger.Write = func(string, []byte) error { return errors.New("disk full") }
	if err := c.watchForCrash(path); err == nil {
		t.Fatal("the crash was lost")
	}
	c.ledger.Write = write
	for range 2 {
		if err := c.watchForCrash(path); err != nil {
			t.Fatal(err)
		}
	}
	if fs := factsOf(t, c, 0); len(fs) != 1 || !strings.Contains(fs[0].Text, "panic: boom") || fs[0].Quiet {
		t.Fatalf("%+v", fs)
	}
}

func TestAFailedStartIsReported(t *testing.T) {
	defer func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) }()
	dir := t.TempDir()
	if err := runServe([]string{"--repos", "Nexu-IO/looper", "--work-dir", dir, "--app-creds", filepath.Join(dir, "missing.json")}); err == nil {
		t.Fatal("started without credentials")
	}
	found, err := filepath.Glob(filepath.Join(dir, "ledger", "nexu-io__looper", "repo", "*own-error*"))
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
}

// Other repositories may be private, and what is recorded here can become a public issue.
func TestOwnErrorsDoNotNameOtherRepositories(t *testing.T) {
	c, _ := newTestChannel(t)
	c.repos["acme/secret.plan"], c.repos["acme/api"], c.repos["acme/api-hidden"] = true, true, true
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	c.report(errors.New("review of acme/secret.plan#3: open " + home + "/data/worktrees/Acme__Secret.Plan/x: no such file; git --git-dir m/acme/api-hidden.git https://github.com/acme/api-hidden; see nexu-io/looper#1"))
	text := factsOf(t, c, 0)[0].Text
	if strings.Contains(strings.ToLower(text), "secret") || strings.Contains(text, "hidden") || strings.Contains(text, home) || !strings.Contains(text, "nexu-io/looper#1") {
		t.Fatal(text)
	}
}

// Git would refuse such a path at every review.
func TestAPathForPeopleIsInTheRepository(t *testing.T) {
	defer func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) }()
	for path, valid := range map[string]bool{"docs": true, "docs/": true, "docs/a file.md": true, "..a": true, "/etc": false, "../docs": false, "docs/../../x": false, "": false} {
		dir := t.TempDir()
		err := runServe([]string{"--work-dir", dir, "--app-creds", filepath.Join(dir, "missing.json"), "--people-decide", "nexu-io/looper:" + path})
		if err == nil || strings.Contains(err.Error(), "--people-decide") == valid { // a valid one gets as far as the credentials
			t.Errorf("%q: %v", path, err)
		}
	}
}
