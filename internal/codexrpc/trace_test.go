package codexrpc

import (
	"compress/gzip"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every draft and command can be read afterwards, and nothing about the answer depends on that.
func TestAReviewLeavesATrace(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	review := func(path string) string {
		drafts := 0
		_, c := newCodex(t, func(x *codex, thread, prompt string) {
			drafts++
			does := func(thread, command, output string) {
				x.note("item/completed", thread, map[string]any{"item": map[string]any{"type": "commandExecution", "command": command, "aggregatedOutput": output}})
			}
			x.note("item/completed", thread, map[string]any{"item": map[string]any{"type": "userMessage", "content": prompt}})
			does(thread, "cat a.go", "key\n"+token)
			x.note("item/started", thread, map[string]any{"item": map[string]any{"type": "subAgentActivity", "agentThreadId": "agent"}})
			does("agent", "cat b.go", "")
			does("somebody-else", "cat c.go", "")
			x.note("item/agentMessage/delta", thread, map[string]any{"delta": "bit by bit"})
			x.says(thread, `{"verdict":"comment","summary":"draft `+strings.Repeat("I", drafts)+`","findings":[{"title":"x"}]}`)
			x.ends(thread, "completed", "")
		})
		defer c.Close()
		o, _, err := c.Review(Traced(t.Context(), path), ReviewRequest{Repo: "o/r", WorktreePath: "/w"}, "../../policies", "")
		if err != nil {
			t.Fatal(err)
		}
		return o.Summary
	}

	path := filepath.Join(t.TempDir(), "traces", "1.jsonl.gz")
	for range 2 { // sessions about the same thing share a file
		if got := review(path); got != "draft II" {
			t.Error(got)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info, _ := f.Stat(); info.Mode().Perm() != 0o600 {
		t.Error(info.Mode())
	}
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	for text, times := range map[string]int{
		`"method":"thread/start"`: 2, "developerInstructions": 2, "cat a.go": 4, "cat b.go": 4, `draft I\"`: 2, `draft II\"`: 2, "[secret removed]": 4,
		"cat c.go": 0, "bit by bit": 0, token: 0,
	} {
		if got := strings.Count(string(raw), text); got != times {
			t.Errorf("%q is there %d times, not %d", text, got, times)
		}
	}

	if got := review("/dev/null/no/such/folder"); got != "draft II" {
		t.Error(got)
	}

	// What is left of a disk belongs to the ledger, or the answer could not be saved.
	defer func(was uint64) { keepFree = was }(keepFree)
	keepFree = math.MaxUint64
	path = filepath.Join(t.TempDir(), "traces", "1.jsonl.gz")
	if got := review(path); got != "draft II" {
		t.Error(got)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Error("a trace was begun on a disk that is nearly full", err)
	}
}

// Others can fill the disk while a session works. Its trace takes no more
// space from then on, not even to end, and stays readable up to the last turn that ended.
func TestATraceEndsWhenTheDiskFillsUp(t *testing.T) {
	defer func(was uint64) { keepFree = was }(keepFree)
	path := filepath.Join(t.TempDir(), "1.jsonl.gz")
	tr := openTrace(Traced(t.Context(), path))
	tr.add(message{Method: "turn/completed"})
	tr.add(message{Method: "in memory"})
	before, _ := os.Stat(path)
	keepFree = math.MaxUint64
	tr.close()
	if after, _ := os.Stat(path); before.Size() == 0 || after.Size() != before.Size() {
		t.Errorf("it had %d bytes and then %d", before.Size(), after.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := io.ReadAll(z); err != io.ErrUnexpectedEOF || string(raw) != `{"method":"turn/completed"}`+"\n" {
		t.Errorf("%s %v", raw, err)
	}
}

// A disk that is full ends the trace, not the review.
func TestAFullDiskEndsOnlyTheTrace(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("no /dev/full")
	}
	x, c := newCodex(t, func(x *codex, thread, _ string) {
		x.says(thread, `{"summary":"fine"}`)
		x.ends(thread, "completed", "")
	})
	defer c.Close()
	var got struct{ Summary string }
	if _, err := c.Ask(Traced(t.Context(), "/dev/full"), Question{}, &got); err != nil || got.Summary != "fine" {
		t.Error(got, err, x.seen)
	}
}
