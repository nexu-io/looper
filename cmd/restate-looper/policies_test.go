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
		for _, name := range []string{"charter.md", "review.md", "settle.md"} {
			write(folder+name, "text")
		}
	}
	if all, err := reviewPolicies(dir); err != nil || len(all) != 1 || all[0].Dir != dir {
		t.Fatal(all, err)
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
	for _, bad := range []string{"a", "a 25 now", "a many", "a -5", "a 60\na 60", "missing 25"} {
		write("trials", bad)
		if all, err := reviewPolicies(dir); err == nil {
			t.Errorf("%q gave %v", bad, all)
		}
	}
}
