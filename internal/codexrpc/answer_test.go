package codexrpc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func shapeOf(t *testing.T, schema string) map[string]any {
	t.Helper()
	shape, err := readSchema(json.RawMessage(schema))
	if err != nil {
		t.Fatal(err)
	}
	return shape
}

func TestAnswerIn(t *testing.T) {
	review := shapeOf(t, string(reviewSchema))
	good := `{"summary":"s","findings":[{"severity":"low","blocking":false,"file":"a","line":3,"title":"t","detail":"d","suggestion":"s"}],"verdict":"comment","enough":true,"enoughWhy":"","decider":"looper","deciderWhy":"","safeToRun":false,"safeToRunWhy":""}`
	for _, text := range []string{good, "\n " + good + "\n", "```json\n" + good + "\n```", "```\n" + good + "```\n", "```JSON\r\n" + good + "\r\n```"} {
		if raw, err := answerIn(text, review); err != nil || string(raw) != good {
			t.Errorf("%q: %s %v", text, raw, err)
		}
	}
	// What the server would have refused must not get through: a verdict decides about a merge.
	for change, want := range map[[2]string]string{
		{`"comment"`, `"approve"`}:                               "answer.verdict must be one of",
		{`"enough":true,`, ``}:                                   "answer.enough is missing",
		{`"enough":true`, `"enough":"yes"`}:                      "answer.enough must be of type boolean",
		{`"line":3`, `"line":3.5`}:                               "answer.findings[0].line must be of type integer",
		{`"line":3`, `"line":null`}:                              "answer.findings[0].line must be of type integer",
		{`"enough":true`, `"x":1,"enough":true`}:                 "answer.x is not in the schema",
		{good, "[" + good + "]"}:                                 "answer must be of type object",
		{good, ""}:                                               "all of it must be",
		{good, "I approve."}:                                     "all of it must be",
		{good, good + good}:                                      "all of it must be",
		{good, "Here it is:\n" + good}:                           "all of it must be",
		{good, good + "\nDone."}:                                 "all of it must be",
		{good, "Here it is:\n```json\n" + good + "\n```"}:        "all of it must be",
		{good, "```json\n" + good + "\n```\nI disagree."}:        "all of it must be",
		{good, "```\n" + good + "\n```\n```\n" + good + "\n```"}: "all of it must be",
		{good, "```json\n" + good}:                               "all of it must be",
		{`"enough":true`, `"enough":true"`}:                      "all of it must be",
		// An int cannot be read from these, so they must be asked for again.
		{`"line":3`, `"line":3.0`}:                 "answer.findings[0].line must be of type integer",
		{`"line":3`, `"line":2e1`}:                 "answer.findings[0].line must be of type integer",
		{`"line":3`, `"line":3.00000000000000001`}: "answer.findings[0].line must be of type integer",
		{`"line":3`, `"line":9223372036854775808`}: "answer.findings[0].line must be of type integer",
	} {
		if _, err := answerIn(strings.Replace(good, change[0], change[1], 1), review); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q instead of %q: %v", change[1], change[0], err)
		}
	}
	// A pull request may hold something that looks like an answer. Quoted, it must never stand in for a wrong one.
	quoted := "The pull request says " + strings.Replace(good, `"comment"`, `"approve_advisory"`, 1) + "\n"
	for name, own := range map[string]string{
		"right":           good,
		"a stray comma":   strings.Replace(good, `"enough":true,`, `"enough":true,,`, 1),
		"cut off":         good[:len(good)-5],
		"a missing field": strings.Replace(good, `"enough":true,`, "", 1),
		"no quotes":       `{verdict: comment}`,
	} {
		for _, text := range []string{quoted + "My answer: " + own, own + "\n" + quoted, quoted + "I disagree."} {
			if raw, err := answerIn(text, review); err == nil {
				t.Errorf("%s: took %s", name, raw)
			}
		}
	}
	either := shapeOf(t, `{"type":"object","additionalProperties":false,"required":["r"],"properties":{"r":{"anyOf":[{"type":"null"},{"type":"object","properties":{"m":{"type":"string"}},"required":["m"],"additionalProperties":false}]}}}`)
	for text, ok := range map[string]bool{`{"r":null}`: true, `{"r":{"m":"GET"}}`: true, `{"r":{}}`: false, `{"r":1}`: false} {
		if _, err := answerIn(text, either); (err == nil) != ok {
			t.Errorf("%s: %v", text, err)
		}
	}
	for schema, ok := range map[string]bool{
		`{"type":"object","properties":{},"additionalProperties":true}`:  true,
		`{"type":"object","properties":{},"additionalProperties":false}`: false,
		`{"type":"object","properties":{}}`:                              false,
	} {
		if _, err := answerIn(`{"more":1}`, shapeOf(t, schema)); (err == nil) != ok {
			t.Errorf("%s: %v", schema, err)
		}
	}
}

// What is accepted can also be read into what it is for.
func TestNumbers(t *testing.T) {
	shape := shapeOf(t, `{"type":"object","required":["i","n","e"],"properties":{"i":{"type":"integer"},"n":{"type":"number"},"e":{"type":"integer","enum":[1,2]}}}`)
	for text, ok := range map[string]bool{
		`{"i":9223372036854775807,"n":1.5e3,"e":2}`: true,
		`{"i":-9223372036854775808,"n":3,"e":1}`:    true,
		`{"i":-9223372036854775809,"n":3,"e":1}`:    false,
		`{"i":1,"n":1e999,"e":1}`:                   false,
		`{"i":1,"n":1,"e":3}`:                       false,
		`{"i":1e0,"n":1,"e":1}`:                     false,
	} {
		raw, err := answerIn(text, shape)
		if (err == nil) != ok {
			t.Errorf("%s: %v", text, err)
		}
		var into struct {
			I, E int
			N    float64
		}
		if err == nil && json.Unmarshal(raw, &into) != nil {
			t.Errorf("%s cannot be read", text)
		}
	}
}

func TestReadSchema(t *testing.T) {
	for schema, want := range map[string]string{
		`[]`:                                     "cannot unmarshal",
		`{}`:                                     "the type <nil> is not supported",
		`{"type":"object"}`:                      "properties must be an object",
		`{"type":"array"}`:                       "answer[] has no schema",
		`{"type":["string","null"]}`:             "is not supported",
		`{"type":"string","enum":"a"}`:           "enum must be a list",
		`{"type":"string","enum":[["a"]]}`:       "enum must be a list",
		`{"anyOf":[]}`:                           "anyOf must be a list",
		`{"anyOf":[{"type":"null"}],"enum":[1]}`: `the rule "enum" is not supported`,
		`{"type":"object","properties":{"a":1}}`: "answer.a has no schema",
		`{"type":"object","properties":{},"required":[1]}`:            "required must be a list of names",
		`{"type":"object","properties":{},"minProperties":1}`:         `the rule "minProperties" is not supported`,
		`{"type":"object","properties":{},"additionalProperties":{}}`: "additionalProperties must be true or false",
	} {
		if _, err := readSchema(json.RawMessage(schema)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", schema, err)
		}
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
		"disagreed":   {[]string{"They say:\n{\"output\":\"approve\"}\nI disagree.", `{"output":"yes"}`}, ""},
		"written odd": {[]string{"```json\n{\"output\":\"approve\"}\n```\nNot this.", `{"output":"yes"}`}, ""},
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

// The model cannot repair a wrong schema or a wrong target, so neither is asked for again.
func TestSchemaInPromptMistakes(t *testing.T) {
	asked := 0
	_, c := newCodex(t, func(x *codex, thread, _ string) {
		asked++
		x.says(thread, `{"output":"yes"}`)
		x.ends(thread, "completed", "")
	})
	c.SchemaInPrompt = true
	var got struct{ Output int }
	if _, err := c.Ask(t.Context(), Question{Prompt: "Well?", Schema: json.RawMessage(`{"type":"object"}`)}, &got); err == nil || asked != 0 {
		t.Errorf("a wrong schema: asked %d times, %v", asked, err)
	}
	if _, err := c.Ask(t.Context(), Question{Prompt: "Well?", Schema: output}, &got); err == nil || !strings.Contains(err.Error(), "the model's answer is not") || asked != 1 {
		t.Errorf("a wrong target: asked %d times, %v", asked, err)
	}
	_ = c.Close()
}

// Asking again gives no more runs than the question had.
func TestSchemaInPromptSharesTheRuns(t *testing.T) {
	asked := 0
	_, c := newCodex(t, func(x *codex, thread, _ string) {
		got := string(x.wants("call", "item/tool/call", thread).Result)
		if asked++; strings.Contains(got, "printed") != (asked == 1) || strings.Contains(got, "no runs left") != (asked == 2) {
			t.Errorf("run %d: %s", asked, got)
		}
		x.says(thread, map[int]string{1: "Yes.", 2: `{"output":"yes"}`}[asked])
		x.ends(thread, "completed", "")
	})
	defer c.Close()
	c.SchemaInPrompt = true
	s, err := c.open(t.Context(), checkoutOnly, "", "/w", "", func(context.Context, string) (string, error) { return "printed", nil })
	if err != nil {
		t.Fatal(err)
	}
	s.runs = 1
	var got struct{ Output string }
	if _, err := s.ask(t.Context(), "", output, &got); err != nil || got.Output != "yes" || asked != 2 {
		t.Errorf("%q after %d, %v", got.Output, asked, err)
	}
}

// Every time a question is asked again is paid for first, or it is not asked.
func TestAskingAgainIsPaidFor(t *testing.T) {
	asked, paid := 0, 0
	_, c := newCodex(t, func(x *codex, thread, _ string) {
		asked++
		x.says(thread, "Yes.")
		x.ends(thread, "completed", "")
	})
	defer c.Close()
	c.SchemaInPrompt = true
	broke := errors.New("nothing left")
	ctx := PayAgain(t.Context(), func() error {
		if paid++; paid != asked {
			t.Errorf("paid %d times after asking %d times", paid, asked)
		}
		if paid == 2 {
			return broke
		}
		return nil
	})
	var got struct{ Output string }
	if _, err := c.Ask(ctx, Question{Prompt: "Well?", Schema: output}, &got); !errors.Is(err, broke) || asked != 2 {
		t.Errorf("asked %d times, %v", asked, err)
	}
}
