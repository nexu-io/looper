package main

import (
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The script sees the change, whatever characters it has.
func TestAScriptRunsWithTheChange(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	const text = "a 'quote', $HOME and\nCHANGE\n"
	diff := "diff --git a/x b/x\nnew file mode 100644\n--- /dev/null\n+++ b/x\n@@ -0,0 +1,2 @@\n+" + strings.Replace(strings.TrimSuffix(text, "\n"), "\n", "\n+", 1) + "\n"
	for change, want := range map[string]string{"": "none\n", diff: text} {
		script, err := withChange(change, "cat x 2>/dev/null || echo none")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", script)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("%q %v", out, err)
		}
		_ = os.Remove(filepath.Join(dir, "x"))
	}
	noise := make([]byte, 100_000)
	for i := range noise {
		noise[i] = byte(rand.Intn(256))
	}
	if _, err := withChange(string(noise), ""); err == nil {
		t.Error("GitHub would refuse this")
	}
}
