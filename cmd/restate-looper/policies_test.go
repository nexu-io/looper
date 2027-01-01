package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReviewPolicies(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, folder := range []string{"", "a/"} {
		for _, name := range []string{"charter.md", "review.md", "settle.md", "run.md"} {
			write(folder+name, "text")
		}
	}
	if all, err := reviewPolicies(dir); err != nil || len(all) != 1 || all[0].Dir != dir {
		t.Fatal(all, err)
	}
	before, err := policyHash(dir)
	if err != nil || before != "5bd892302e4f7226" { // another one would have every open pull request reviewed again
		t.Fatal(before, err)
	}
	write("plugins", elsewhere+"\n")
	if all, err := reviewPolicies(dir); err != nil || all[0].Hash == before || len(all[0].Plugins) != 1 {
		t.Fatal(all, err)
	}
	for _, bad := range []string{"elsewhere-0", elsewhere + "\n" + elsewhere} {
		write("plugins", bad)
		if all, err := reviewPolicies(dir); err == nil {
			t.Errorf("%q gave %v", bad, all)
		}
	}
	if err := os.Remove(filepath.Join(dir, "plugins")); err != nil {
		t.Fatal(err)
	}
	write("trials", "\na 25\n")
	all, err := reviewPolicies(dir)
	if err != nil || len(all) != 2 || all[1].Share != 25 || all[1].Dir != filepath.Join(dir, "a") || all[1].Hash != all[0].Hash {
		t.Fatal(all, err)
	}
	write("a/settle.md", "other")
	if all, err = reviewPolicies(dir); err != nil || all[1].Hash == all[0].Hash {
		t.Fatal(all, err)
	}
	for _, name := range []string{"charter.md", "review.md", "settle.md", "run.md"} {
		write("b/"+name, "third")
		if name != "run.md" {
			write("norun/"+name, "fourth")
		}
	}
	for _, bad := range []string{"a", "a 25 now", "a many", "a -5", "a 60\nb 60", "a 1\nb 9223372036854775807", "a 25\na 0", "missing 25", "norun 25"} {
		write("trials", bad)
		if all, err := reviewPolicies(dir); err == nil {
			t.Errorf("%q gave %v", bad, all)
		}
	}
}
