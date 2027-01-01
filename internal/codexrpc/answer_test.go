package codexrpc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAnswerIn(t *testing.T) {
	good := `{"summary":"s","findings":[{"severity":"low","blocking":false,"file":"a","line":3,"title":"t","detail":"d","suggestion":"s"}],"verdict":"comment","enough":true,"enoughWhy":"","decider":"looper","deciderWhy":"","safeToRun":false,"safeToRunWhy":""}`
	for _, text := range []string{good, "```json\n" + good + "\n```", "Here it is:\n" + good + "\nDone."} {
		if raw, err := answerIn(text, reviewSchema); err != nil || string(raw) != good {
			t.Errorf("%q: %s %v", text, raw, err)
		}
	}
	// What the server would have refused must not get through: a verdict decides about a merge.
	for change, want := range map[[2]string]string{
		{`"comment"`, `"approve"`}:               "answer.verdict must be one of",
		{`"enough":true,`, ``}:                   "answer.enough is missing",
		{`"enough":true`, `"enough":"yes"`}:      "answer.enough must be of type boolean",
		{`"line":3`, `"line":3.5`}:               "answer.findings[0].line must be of type integer",
		{`"line":3`, `"line":null`}:              "answer.findings[0].line must be of type integer",
		{`"enough":true`, `"x":1,"enough":true`}: "answer.x is not in the schema",
		{good, "I approve."}:                     "no JSON object",
		{good, good + good}:                      "invalid character",
	} {
		if _, err := answerIn(strings.Replace(good, change[0], change[1], 1), reviewSchema); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q instead of %q: %v", change[1], change[0], err)
		}
	}
	either := json.RawMessage(`{"type":"object","additionalProperties":false,"required":["r"],"properties":{"r":{"anyOf":[{"type":"null"},{"type":"object","properties":{"m":{"type":"string"}},"required":["m"],"additionalProperties":false}]}}}`)
	for text, ok := range map[string]bool{`{"r":null}`: true, `{"r":{"m":"GET"}}`: true, `{"r":{}}`: false, `{"r":1}`: false} {
		if _, err := answerIn(text, either); (err == nil) != ok {
			t.Errorf("%s: %v", text, err)
		}
	}
	if _, err := answerIn(`{}`, json.RawMessage(`{"type":"object","minProperties":1}`)); err == nil {
		t.Error("a rule that is not checked went unnoticed")
	}
}

// A model server that cannot enforce a schema is never sent one. A wrong answer is asked for again, twice.
func TestSchemaInPrompt(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []string
		want    string
	}{
		"at once":     {[]string{`{"output":"yes"}`}, ""},
		"second time": {[]string{"Yes.", "```json\n{\"output\":\"yes\"}\n```"}, ""},
		"never":       {[]string{"Yes.", `{"output":1}`, `{}`, `{"output":"too late"}`}, "answer.output is missing"},
	} {
		asked := 0
		x, c := newCodex(t, func(x *codex, thread, prompt string) {
			if !strings.Contains(prompt, string(output)) {
				t.Errorf("%s: the schema is not in %q", name, prompt)
			}
			x.says(thread, tc.answers[asked])
			asked++
			x.ends(thread, "completed", "")
		})
		c.SchemaInPrompt = true
		var got struct{ Output string }
		_, err := c.Ask(t.Context(), Question{Prompt: "Well?", Schema: output}, &got)
		if tc.want == "" && (err != nil || got.Output != "yes" || asked != len(tc.answers)) {
			t.Errorf("%s: %q after %d, %v", name, got.Output, asked, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || asked != 3) {
			t.Errorf("%s: asked %d times, %v", name, asked, err)
		}
		_ = c.Close()
		if x.seen["thread/start"] != 1 {
			t.Errorf("%s: it was not asked again in the same session", name)
		}
	}
}
