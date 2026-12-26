package ledger

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFactsAreKeptOnceInOrder(t *testing.T) {
	t.Parallel()
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := Matter{Repo: "o/r", Number: 7}
	var wg sync.WaitGroup
	for range 4 {
		for _, id := range []string{"a/../b", "c_d", "e"} {
			wg.Go(func() {
				if _, err := l.Add(m, Fact{ID: id, Kind: "comment", By: "x", Text: "words of " + id + "\n\nmore"}); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	entries, err := l.Entries(m)
	if err != nil || len(entries) != 3 {
		t.Fatalf("%v %v", entries, err)
	}
	for i, e := range entries {
		f, err := l.Read(m, e)
		if err != nil || f.Text != "words of "+f.ID+"\n\nmore" || f.Kind != "comment" || f.By != "x" {
			t.Fatalf("%+v %v", f, err)
		}
		if i > 0 && !e.Seen.After(entries[i-1].Seen) {
			t.Fatal("not in order")
		}
	}
	for _, bad := range []Fact{{ID: "", Kind: "x"}, {ID: "x", Kind: "a_b"}, {ID: "x", Kind: "../x"}} {
		if _, err := l.Add(m, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if ms, err := l.Matters("O/R"); err != nil || len(ms) != 2 || ms[1] != m {
		t.Fatal(ms, err)
	}
}

func TestTheClockMayMoveBack(t *testing.T) {
	t.Parallel()
	l, _ := Open(t.TempDir())
	m := Matter{Repo: "o/r"}
	future := time.Now().UTC().Add(time.Hour)
	path := filepath.Join(l.matterDir(m), future.Format(nameTime)+"_comment_old.md")
	if err := l.writeFile(path, []byte("{}\nx\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(m, Fact{ID: "new", Kind: "comment"}); err != nil {
		t.Fatal(err)
	}
	if es, _ := l.Entries(m); len(es) != 2 || es[1].ID != "new" {
		t.Fatalf("%+v", es)
	}
}

func TestAHalfWrittenFactNeverExisted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l, _ := Open(dir)
	if err := os.WriteFile(filepath.Join(dir, ".new-1"), []byte("{\"sou"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".new-*")); len(left) != 0 {
		t.Fatal(left)
	}
	l.Write = func(string, []byte) error { return errors.New("disk full") }
	if isNew, err := l.Add(Matter{Repo: "o/r"}, Fact{ID: "x", Kind: "comment"}); err == nil {
		t.Fatal("lost a write silently", isNew)
	}
}

func TestSecretsStayOut(t *testing.T) {
	t.Parallel()
	key := "-----BEGIN RSA " + "PRIVATE KEY-----\nMIIabc+/=\n-----END RSA " + "PRIVATE KEY-----"
	raw, _ := json.Marshal(map[string]string{"a": "gh" + "p_" + strings.Repeat("a", 36) + " ok", "b": key + "\n", "c": "-----BEGIN " + "PRIVATE KEY-----\nMII", "d": "kept"})
	out := HideSecrets(string(raw))
	var back map[string]string
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	if strings.Contains(out, "MII") || strings.Contains(out, "aaaa") || back["d"] != "kept" || !strings.HasSuffix(back["a"], " ok") {
		t.Fatal(out)
	}
	jwt := "ey" + "JhbGciOiJIUzI1NiJ9.ey" + "JzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJlLXNpZw"
	for _, secret := range []string{jwt, "gh" + "s_12345_" + jwt} {
		if out := HideSecrets("before\n" + secret + " after"); out != "before\n[secret removed] after" {
			t.Errorf("%q", out)
		}
		// A step of the model has its request's fields as JSON in JSON, and in it a new line is a letter.
		for in, once := secret, 0; once < 3; once++ {
			raw, _ := json.Marshal("<x>\n" + in)
			if in = string(raw); strings.Contains(HideSecrets(in), "ey"+"J") {
				t.Errorf("%s", HideSecrets(in))
			}
		}
	}
	if out := HideSecrets(key + "\nafter: words"); strings.Contains(out, "MII") {
		t.Fatal(out)
	}
}
