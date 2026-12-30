package codexrpc

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The real codex, without asking the model anything.
func TestRealCodex(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c, err := Start(ctx, DefaultCodexBinary())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Version, PinnedCodexVersion) {
		t.Errorf("%q is not the version this was checked with", c.Version)
	}
	dir, _ := os.Getwd() // the permission profile denies temporary directories
	s, err := c.open(ctx, checkoutWrite, "Only a test.", dir, "", func(context.Context, string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.call(ctx, "thread/unsubscribe", map[string]any{"threadId": s.id}, nil); err != nil {
		t.Error(err)
	}
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	select {
	case <-c.Gone():
	case <-ctx.Done():
		t.Error("nobody would notice that it ended")
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

// Whatever codex does with its input and output, closing it ends in time.
func TestCloseEndsCodex(t *testing.T) {
	t.Parallel()
	for name, then := range map[string]string{
		"ends by itself": "cat >/dev/null", "stays": "sleep 60", "stays without output": "exec >&-; sleep 60", "ignores being told to stop": "exec >&-; trap '' TERM; sleep 60 & wait; sleep 60",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bin := filepath.Join(t.TempDir(), "codex")
			// Another test that starts a program just now would keep the file open for writing, and
			// Linux then refuses to run it.
			syscall.ForkLock.RLock()
			err := os.WriteFile(bin, []byte("#!/bin/sh\nread x\necho '{\"id\":1,\"result\":{}}'\n"+then+"\n"), 0o755)
			syscall.ForkLock.RUnlock()
			if err != nil {
				t.Fatal(err)
			}
			c, err := Start(t.Context(), bin)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if err := c.Close(); err != nil || time.Since(start) > 9*time.Second {
				t.Error(err, time.Since(start))
			}
			if syscall.Kill(c.cmd.Process.Pid, 0) == nil {
				t.Error("it is still there")
			}
		})
	}
}

// An answer counts even if codex stops right after it.
func TestLastWordsCount(t *testing.T) {
	t.Parallel()
	for range 200 {
		c := &Client{gone: make(chan struct{}), why: errors.New("stopped")}
		said := make(chan int, 1)
		said <- 7
		close(c.gone)
		if got, err := wait(t.Context(), c, said); got != 7 || err != nil {
			t.Fatal(got, err)
		}
	}
}

// codex is a fake at the other end of the pipes.
type codex struct {
	t       *testing.T
	out     io.WriteCloser
	mu      sync.Mutex
	threads int
	id      atomic.Int64
	seen    map[string]int          // method -> how often
	prompts map[string][]string     // by thread
	waiting map[string]chan message // refusals by id
	turn    func(x *codex, thread, prompt string)
}

func (x *codex) send(m map[string]any) {
	raw, _ := json.Marshal(m)
	x.mu.Lock()
	defer x.mu.Unlock()
	_, _ = x.out.Write(append(raw, '\n'))
}

func (x *codex) note(method, thread string, params map[string]any) {
	params["threadId"] = thread
	x.send(map[string]any{"method": method, "params": params})
}

func (x *codex) says(thread, text string) {
	x.note("item/completed", thread, map[string]any{"item": map[string]any{"type": "agentMessage", "text": text}})
}

func (x *codex) ends(thread, status, why string) {
	turn := map[string]any{"id": "turn", "status": status}
	if why != "" {
		turn["error"] = map[string]any{"message": why}
	}
	x.note("turn/completed", thread, map[string]any{"turn": turn})
}

// wants asks for something and returns the answer.
func (x *codex) wants(id any, method, thread string) message {
	raw, _ := json.Marshal(id)
	answer := make(chan message, 1)
	x.mu.Lock()
	x.waiting[string(raw)] = answer
	x.mu.Unlock()
	x.send(map[string]any{"id": id, "method": method, "params": map[string]any{"threadId": thread, "command": "rm -rf /", "tool": "run", "arguments": map[string]any{"script": "rm -rf /"}}})
	select {
	case m := <-answer:
		return m
	case <-time.After(5 * time.Second):
		x.t.Errorf("no answer to %s", method)
		return message{}
	}
}

func (x *codex) serve(in io.Reader) {
	defer x.out.Close()
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var m message
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			x.t.Error(err)
		}
		var p struct {
			ThreadID, Permissions, ApprovalPolicy string
			Input                                 []struct{ Text string }
		}
		_ = json.Unmarshal(m.Params, &p)
		x.mu.Lock()
		x.seen[m.Method]++
		if m.Method == "thread/start" {
			x.threads++
			p.ThreadID = fmt.Sprintf("thread-%d", x.threads)
		}
		answer := x.waiting[string(m.ID)]
		x.mu.Unlock()
		if (m.Method == "thread/start" || m.Method == "turn/start") && (p.Permissions != checkoutOnly || p.ApprovalPolicy != "never") {
			x.t.Errorf("%s without the sandbox: %s", m.Method, m.Params)
		}
		switch {
		case m.Method == "":
			answer <- m
		case m.ID != nil:
			x.send(map[string]any{"id": m.ID, "result": map[string]any{"userAgent": "fake", "thread": map[string]any{"id": p.ThreadID}, "turn": map[string]any{"id": "turn"}}})
			if m.Method == "turn/start" {
				go x.turn(x, p.ThreadID, p.Input[0].Text)
			}
		}
	}
}

func newCodex(t *testing.T, turn func(x *codex, thread, prompt string)) (*codex, *Client) {
	in, toCodex := io.Pipe()
	fromCodex, out := io.Pipe()
	x := &codex{t: t, out: out, seen: map[string]int{}, waiting: map[string]chan message{}, turn: turn}
	go x.serve(in)
	c, err := connect(t.Context(), nil, fromCodex, toCodex)
	if err != nil {
		t.Fatal(err)
	}
	return x, c
}

// Many reviews share one process. Each gets its own answers, and nothing codex asks for is allowed.
func TestReviewsAtTheSameTime(t *testing.T) {
	x, c := newCodex(t, func(x *codex, thread, prompt string) {
		for method, want := range refusals {
			if got := x.wants(thread+method, method, thread); string(got.Result) != want {
				t.Errorf("%s: %s %v", method, got.Result, got.Error)
			}
		}
		if got := x.wants(int(x.id.Add(1)), "something/new", thread); got.Error == nil {
			t.Errorf("an unknown request was granted: %s", got.Result)
		}
		x.says(thread, "I look at the files first.")
		pr, _, _ := strings.Cut(prompt, "\n")
		if !strings.HasPrefix(pr, "Review") {
			pr = "settled"
		}
		x.says(thread, `{"verdict":"comment","summary":"`+pr+`","findings":[{"title":"x","blocking":`+fmt.Sprint(pr != "settled")+`}],"settled":[{"id":"F1","how":"wrong","why":"y"}]}`)
		x.note("thread/tokenUsage/updated", thread, map[string]any{"tokenUsage": map[string]any{"total": map[string]any{"totalTokens": 1500, "cachedInputTokens": 500}}})
		// A sub-agent has a thread of its own, which nobody asked for an answer.
		x.note("item/completed", thread, map[string]any{"item": map[string]any{"type": "subAgentActivity", "agentThreadId": "agent-of-" + thread}})
		x.note("thread/tokenUsage/updated", "agent-of-"+thread, map[string]any{"tokenUsage": map[string]any{"total": map[string]any{"totalTokens": 300, "cachedInputTokens": 100}}})
		x.ends("agent-of-"+thread, "completed", "")
		x.ends(thread, "completed", "")
	})
	var wg sync.WaitGroup
	for n := range 10 {
		wg.Go(func() {
			o, tokens, err := c.Review(t.Context(), ReviewRequest{Repo: "o/r", PRNumber: n, WorktreePath: "/w"}, "../../policies", "")
			if err != nil || o.Summary != "settled" || len(o.Findings) != 1 || o.Findings[0].Blocking || tokens != 1200 {
				t.Errorf("%d: %+v %d %v", n, o, tokens, err)
			}
			var got struct{ Summary string }
			if _, err := c.Ask(t.Context(), Question{Prompt: fmt.Sprintf("Review %d", n)}, &got); err != nil || got.Summary != fmt.Sprintf("Review %d", n) {
				t.Errorf("%d: %+v %v", n, got, err)
			}
		})
	}
	wg.Wait()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	if x.seen["initialized"] != 1 || x.seen["turn/start"] != 30 || x.seen["thread/unsubscribe"] != 20 || x.seen["turn/interrupt"] != 20 {
		t.Error(x.seen)
	}
}

// What held the merge stays open until the last look accounts for it, over several reviews.
func TestWhatHeldTheMergeIsAccountedFor(t *testing.T) {
	const previous = `{"findings":[{"id":"F2","title":"old","blocking":true},{"title":"older, without a number","blocking":true}],"settled":[{"id":"F1","how":"fixed","why":"y"}]}`
	const x = `[{"title":"x","blocking":true}]`
	for name, tc := range map[string]struct {
		previous          string
		read, ran         string // findings before and after running it; it runs only if ran is set
		findings, settled string // the last answer
		open, closed      string
	}{
		"nothing said":            {previous, `[]`, ``, `[]`, `[]`, "F2 F3", "F1"},
		"settled":                 {previous, `[]`, ``, `[]`, `[{"id":"F2","how":"fixed","why":"y"},{"id":"F3","how":"wrong","why":"y"}]`, "", "F1 F2 F3"},
		"one of two fixed":        {previous, `[{"id":"F2","blocking":true}]`, ``, `[{"id":"F2","blocking":true}]`, `[{"id":"F2","how":"fixed","why":"y"},{"id":"F3","how":"fixed","why":"y"}]`, "F2", "F1 F3"},
		"small after all":         {"", x, ``, `[{"id":"F1"}]`, `[{"id":"F1","how":"acceptable","why":"y","usedToWork":true}]`, "", "F1"},
		"still fails":             {"", x, ``, `[{"id":"F1"}]`, `[{"id":"F1","how":"acceptable","why":"y","usedToWork":true,"keepsFailing":true}]`, "F1", ""},
		"never held it":           {"", `[{"title":"x"}]`, ``, `[{"title":"x"}]`, `[]`, "", ""},
		"new in the last look":    {previous, `[]`, ``, `[{"id":"F9","blocking":true}]`, `[{"id":"F2","how":"fixed","why":"y"},{"id":"F3","how":"fixed","why":"y"}]`, "F4", "F1 F2 F3"},
		"gone after running":      {"", x, `[]`, `[]`, `[]`, "F1", ""},
		"disproved by running":    {"", x, `[]`, `[]`, `[{"id":"F1","how":"wrong","why":"y"}]`, "", "F1"},
		"seen again in running":   {"", x, `[{"id":"F1","blocking":true}]`, `[{"id":"F1","blocking":true}]`, `[]`, "F1", ""},
		"two under one number":    {previous, `[{"id":"F2","title":"a","blocking":true},{"id":"F2","title":"b","blocking":true}]`, ``, `[]`, `[{"id":"F2","how":"fixed","why":"y"},{"id":"F3","how":"fixed","why":"y"}]`, "F4", "F1 F2 F3"},
		"back after settled":      {`{"findings":[],"settled":[{"id":"F1","how":"acceptable","why":"y"}]}`, `[{"id":"F1","blocking":true}]`, ``, `[{"id":"F1","blocking":true}]`, `[]`, "F1", ""},
		"two answers":             {"", x, ``, `[]`, `[{"id":"F1","how":"fixed","why":"y"},{"id":"F1","how":"acceptable","why":"y","usedToWork":true,"keepsFailing":true}]`, "F1", ""},
		"an answer without a why": {"", x, ``, `[]`, `[{"id":"F1","how":"wrong","why":" "}]`, "F1", ""},
	} {
		_, c := newCodex(t, func(x *codex, thread, prompt string) {
			switch {
			case strings.HasPrefix(prompt, "Review"):
				x.says(thread, `{"verdict":"approve_advisory","safeToRun":true,"findings":`+tc.read+`,"settled":[]}`)
			case strings.HasPrefix(prompt, "You have read the change"):
				x.says(thread, `{"verdict":"approve_advisory","safeToRun":true,"findings":`+tc.ran+`,"settled":[]}`)
			default:
				x.says(thread, `{"verdict":"approve_advisory","findings":`+tc.findings+`,"settled":`+tc.settled+`}`)
			}
			x.ends(thread, "completed", "")
		})
		req := ReviewRequest{WorktreePath: "/w", Previous: tc.previous}
		if tc.ran != "" {
			req.Run = func(context.Context, string) (string, error) { return "", nil }
		}
		o, _, err := c.Review(t.Context(), req, "../../policies", "")
		if err != nil {
			t.Fatal(name, err)
		}
		var open, closed []string
		for _, f := range o.Findings {
			if f.Blocking {
				open = append(open, f.ID)
			}
		}
		for _, s := range o.Settled {
			closed = append(closed, s.ID)
		}
		if strings.Join(open, " ") != tc.open || strings.Join(closed, " ") != tc.closed || (o.Verdict == "approve_advisory") != (tc.open == "") {
			t.Errorf("%s: open %v, settled %v, %s", name, open, closed, o.Verdict)
		}
		_ = c.Close()
	}
}

func TestAQuestionWithoutAnAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		turn func(x *codex, thread, prompt string)
		want string
	}{
		"failed":   {func(x *codex, thread, _ string) { x.ends(thread, "failed", "usage limit reached") }, "usage limit reached"},
		"cut off":  {func(x *codex, thread, _ string) { x.says(thread, `{"a":1}`); x.ends(thread, "interrupted", "") }, "interrupted"},
		"not JSON": {func(x *codex, thread, _ string) { x.says(thread, "Sorry."); x.ends(thread, "completed", "") }, "not the requested JSON"},
		"died":     {func(x *codex, _, _ string) { _ = x.out.Close() }, "codex stopped"},
	} {
		_, c := newCodex(t, tc.turn)
		if _, err := c.Ask(t.Context(), Question{}, &struct{}{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		_ = c.Close()
	}

	x, c := newCodex(t, func(*codex, string, string) {})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Ask(ctx, Question{}, &struct{}{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	_ = c.Close()
	if x.seen["turn/interrupt"] != 1 {
		t.Error("the model was left working")
	}
}

// A review that may run scripts gets what they print. A question that may not is refused.
func TestRunningAScript(t *testing.T) {
	_, c := newCodex(t, func(x *codex, thread, _ string) {
		got := x.wants("call", "item/tool/call", thread)
		x.says(thread, `{"summary":`+cmp.Or(string(got.Result), "null")+`}`)
		x.ends(thread, "completed", "")
	})
	defer c.Close()
	for want, run := range map[string]func(context.Context, string) (string, error){
		"printed by rm -rf /": func(_ context.Context, script string) (string, error) { return "printed by " + script, nil },
		"no machine":          func(context.Context, string) (string, error) { return "", errors.New("no machine") },
		"only reading":        nil,
	} {
		s, err := c.open(t.Context(), checkoutOnly, "", "/w", "", run)
		if err != nil {
			t.Fatal(err)
		}
		s.runs = 1
		var got struct{ Summary json.RawMessage }
		if _, err := s.ask(t.Context(), "", nil, &got); err != nil || !strings.Contains(string(got.Summary), want) {
			t.Errorf("%s: %s %v", want, got.Summary, err)
		}
	}
}

// A long report hides neither the end of the description nor what was asked for.
func TestAReviewSeesWhatWasAskedFor(t *testing.T) {
	got := reviewPrompt(ReviewRequest{Body: strings.Repeat("report ", 700) + "the brief", AskedFor: strings.Repeat("words ", 9000) + "the last results"})
	for _, want := range []string{"the brief", "the last results"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s is missing", want)
		}
	}
}

// The beginning of a large diff says little about the rest.
func TestALargeChangeIsDivided(t *testing.T) {
	small := "1\t0\ta\n\ndiff --git a/a b/a\n+x"
	for diff, divided := range map[string]bool{small: false, small + strings.Repeat("y", 120*1024): true} {
		got := reviewPrompt(ReviewRequest{Diff: diff})
		if !strings.Contains(got, "1\t0\ta") || strings.Contains(got, "sub-agents") != divided || strings.Contains(got, "+x") == divided {
			t.Errorf("%d bytes: %.400s", len(diff), got)
		}
	}
}

// A stranger's code runs only after a review that could not run anything found it safe.
func TestReadsBeforeItRuns(t *testing.T) {
	for _, safe := range []bool{true, false} {
		var answers []string
		_, c := newCodex(t, func(x *codex, thread, _ string) {
			for range maxRuns + 1 {
				answers = append(answers, string(x.wants(fmt.Sprint("call", len(answers)), "item/tool/call", thread).Result))
			}
			x.says(thread, fmt.Sprintf(`{"verdict":"approve_advisory","safeToRun":%v,"findings":[]}`, safe))
			x.ends(thread, "completed", "")
		})
		ran := atomic.Int32{}
		_, _, err := c.Review(t.Context(), ReviewRequest{Repo: "o/r", WorktreePath: "/w", Run: func(context.Context, string) (string, error) {
			ran.Add(1)
			return "", nil
		}}, "../../policies", "")
		_ = c.Close()
		want, turns := int32(0), 1
		if safe {
			want, turns = maxRuns, 2
		}
		if err != nil || ran.Load() != want || len(answers) != turns*(maxRuns+1) {
			t.Errorf("safe %v: ran %d times in %d calls, %v", safe, ran.Load(), len(answers), err)
		}
		for _, a := range answers[:maxRuns+1] {
			if a != refusals["item/tool/call"] {
				t.Errorf("safe %v: before the first answer: %s", safe, a)
			}
		}
	}
}
