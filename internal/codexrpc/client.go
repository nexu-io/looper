// Package codexrpc asks a model questions through one shared `codex app-server` process, which
// speaks JSON-RPC, one message per line.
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
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// PinnedCodexVersion is the version the messages here were checked against.
const PinnedCodexVersion = "0.177.3"

// checkoutOnly is the permission profile for every session but Fix. The operating system enforces it:
// commands can read the session's directory and basic system files, and nothing else. No home
// directory, no temporary files, no writes, no network.
const (
	checkoutOnly       = "looper-checkout"
	checkoutOnlyConfig = `permissions.looper-checkout.filesystem={":minimal"="read",":slash_tmp"="deny",":tmpdir"="deny",":workspace_roots"={"."="read"}}`

	// The same, but the session may also change what is in its directory, except .git.
	checkoutWrite       = "looper-write"
	checkoutWriteConfig = `permissions.looper-write.filesystem={":minimal"="read",":slash_tmp"="deny",":tmpdir"="deny",":workspace_roots"={"."="write"}}`
)

var settings = []string{
	checkoutOnlyConfig, checkoutWriteConfig, `default_permissions="` + checkoutOnly + `"`,
	// Variables of the service, which may hold secrets, stay away from commands.
	`shell_environment_policy.inherit="core"`,
	// Files in a checkout, such as AGENTS.md, are never instructions.
	"project_doc_max_bytes=0",
	// What a session that reads files and answers has no use for. Skills matter most: the names and
	// descriptions of the operator's own would be in every prompt.
	"skills.include_instructions=false", "skills.bundled.enabled=false", "features.skip_host_skill_discovery=true",
	"features.apps=false", "features.plugins=false", "features.hooks=false", "features.goals=false",
	"features.browser_use=false", "features.computer_use=false", "features.image_generation=false",
}

// refusals answers what codex may ask of us. Nothing is ever allowed outside the sandbox; every
// other request gets an error.
var refusals = map[string]string{
	"item/commandExecution/requestApproval": `{"decision":"decline"}`,
	"item/fileChange/requestApproval":       `{"decision":"decline"}`,
	"item/permissions/requestApproval":      `{"permissions":{}}`,
	"applyPatchApproval":                    `{"decision":{"denied":{"rejection":"only reading is allowed"}}}`,
	"execCommandApproval":                   `{"decision":{"denied":{"rejection":"only reading is allowed"}}}`,
	"mcpServer/elicitation/request":         `{"action":"decline"}`,
	"item/tool/requestUserInput":            `{"answers":{}}`,
	"item/tool/call":                        `{"errorMessage":"only reading is allowed"}`,
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// turn is one question being answered. Only the reader changes it until done is closed.
type turn struct {
	status, text, failure string
	done                  chan struct{}
	run                   func(script string) (string, error) // the tool, if the session has it
}

// Client is one codex process with any number of sessions at the same time.
type Client struct {
	Version string // how codex names itself

	// SchemaInPrompt asks for the shape of an answer in words and checks it here. Some model servers
	// that are made to keep to a schema often give no answer while there are tools: they go on calling them.
	SchemaInPrompt bool

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writing sync.Mutex

	mu     sync.Mutex
	nextID int
	calls  map[string]chan message // by id
	turns  map[string]*turn        // by thread
	used   map[string]int64        // tokens by thread, without cached ones
	team   map[string]string       // the session each sub-agent works for
	traces map[string]*trace       // by session

	gone chan struct{} // closed when codex stops talking, after why is set
	why  error
}

// DefaultCodexBinary is $CODEX_BINARY, or codex from $PATH.
func DefaultCodexBinary() string { return cmp.Or(os.Getenv("CODEX_BINARY"), "codex") }

// Gone is closed when codex has ended. Nothing can be asked any more.
func (c *Client) Gone() <-chan struct{} { return c.gone }

// Start runs codex in its own process group. config is more settings for it, as key=value, such as
// where the model is; those that keep a session in its folder come last, so they win.
func Start(ctx context.Context, binary string, config ...string) (*Client, error) {
	var args []string
	for _, s := range slices.Concat(config, settings) {
		args = append(args, "-c", s)
	}
	cmd := exec.Command(binary, append(args, "app-server")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex: %w", err)
	}
	return connect(ctx, cmd, stdout, stdin)
}

func connect(ctx context.Context, cmd *exec.Cmd, stdout io.Reader, stdin io.WriteCloser) (*Client, error) {
	c := &Client{cmd: cmd, stdin: stdin, calls: map[string]chan message{}, turns: map[string]*turn{}, used: map[string]int64{}, team: map[string]string{}, traces: map[string]*trace{}, gone: make(chan struct{})}
	go c.read(stdout)
	var hello struct{ UserAgent string }
	err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "restate-looper", "title": "Restate Looper", "version": "0.1.0"},
		"capabilities": map[string]any{"experimentalApi": true}, // needed to select a permission profile
	}, &hello)
	if err == nil {
		err = c.write(message{Method: "initialized"})
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	c.Version = hello.UserAgent
	return c, nil
}

// Close ends codex: it stops when its input ends, or is made to.
func (c *Client) Close() error {
	_ = c.stdin.Close()
	if c.cmd == nil {
		<-c.gone
		return nil
	}
	var err error
	exited := make(chan struct{})
	go func() {
		<-c.gone // reading must end before Wait
		err = c.cmd.Wait()
		close(exited)
	}()
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			_ = syscall.Kill(-c.cmd.Process.Pid, sig)
		}
	}
	<-exited
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil
	}
	return err
}

func (c *Client) write(m message) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.writing.Lock()
	defer c.writing.Unlock()
	_, err = c.stdin.Write(append(raw, '\n'))
	return err
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	answer := make(chan message, 1)
	c.mu.Lock()
	c.nextID++
	id := fmt.Sprint(c.nextID)
	c.calls[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
	}()
	if err := c.write(message{ID: json.RawMessage(id), Method: method, Params: raw}); err != nil {
		return fmt.Errorf("codex %s: %w", method, err)
	}
	m, err := wait(ctx, c, answer)
	if err != nil {
		return fmt.Errorf("codex %s: %w", method, err)
	}
	if m.Error != nil {
		return fmt.Errorf("codex %s: %s (%d)", method, m.Error.Message, m.Error.Code)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(m.Result, out)
}

// wait gets one message. What codex said before it stopped still counts.
func wait[T any](ctx context.Context, c *Client, from <-chan T) (got T, err error) {
	select {
	case got = <-from:
	case <-ctx.Done():
		err = ctx.Err()
	case <-c.gone:
		select {
		case got = <-from:
		default:
			err = c.why
		}
	}
	return got, err
}

func (c *Client) read(stdout io.Reader) {
	defer close(c.gone)
	lines := bufio.NewReaderSize(stdout, 256*1024)
	for {
		line, err := lines.ReadBytes('\n')
		var m message
		if json.Unmarshal(line, &m) == nil {
			c.receive(m)
		}
		if err != nil {
			c.why = fmt.Errorf("codex stopped: %w", err)
			return
		}
	}
}

func (c *Client) receive(m message) {
	switch {
	case m.Method == "":
		c.mu.Lock()
		answer := c.calls[string(m.ID)]
		delete(c.calls, string(m.ID))
		c.mu.Unlock()
		if answer != nil {
			answer <- m
		}
		return
	case m.ID != nil:
		var call struct {
			ThreadID, Tool string
			Arguments      struct{ Script string }
		}
		if m.Method == "item/tool/call" && json.Unmarshal(m.Params, &call) == nil && call.Tool == "run" {
			c.mu.Lock()
			t := c.turns[call.ThreadID]
			c.mu.Unlock()
			if t != nil && t.run != nil {
				go func() {
					out, err := t.run(call.Arguments.Script)
					if err != nil {
						out = "It did not run: " + err.Error()
					}
					raw, _ := json.Marshal(map[string]any{"success": err == nil, "contentItems": []any{map[string]any{"type": "inputText", "text": out}}})
					_ = c.write(message{ID: m.ID, Result: raw})
				}()
				return
			}
		}
		fmt.Printf("[codex] refused %s\n", m.Method)
		answer := message{ID: m.ID, Error: &rpcError{-32601, "only reading is allowed"}}
		if refusal, ok := refusals[m.Method]; ok {
			answer = message{ID: m.ID, Result: json.RawMessage(refusal)}
		}
		go func() { _ = c.write(answer) }() // codex may not be listening until its own message is read
		return
	}
	var n struct {
		ThreadID string
		Item     struct{ Type, Text, AgentThreadID string }
		Turn     struct {
			Status string
			Error  *struct{ Message string }
		}
		Error      struct{ Message string }
		TokenUsage struct {
			Total struct{ TotalTokens, CachedInputTokens int64 }
		}
	}
	if json.Unmarshal(m.Params, &n) != nil {
		return
	}
	c.mu.Lock()
	t, session := c.turns[n.ThreadID], c.team[n.ThreadID]
	if t != nil {
		session = n.ThreadID
	}
	if session != "" && n.Item.AgentThreadID != "" {
		c.team[n.Item.AgentThreadID] = session // a sub-agent may have its own
	}
	if session != "" && m.Method == "thread/tokenUsage/updated" {
		// Every call sends the whole thread again, so what came from the cache is left out.
		c.used[n.ThreadID] = n.TokenUsage.Total.TotalTokens - n.TokenUsage.Total.CachedInputTokens
	}
	if m.Method == "turn/completed" {
		delete(c.turns, n.ThreadID)
	}
	trace := c.traces[session]
	c.mu.Unlock()
	switch m.Method {
	case "item/completed", "model/rerouted", "error", "turn/completed": // the rest is only progress
		trace.add(m)
	}
	if t == nil {
		return
	}
	switch m.Method {
	case "item/completed":
		if n.Item.Type == "agentMessage" && strings.TrimSpace(n.Item.Text) != "" {
			t.text = n.Item.Text // the last one is the answer, those before it are remarks
		}
	case "error":
		t.failure = n.Error.Message
	case "turn/completed":
		if t.status = n.Turn.Status; n.Turn.Error != nil {
			t.failure = n.Turn.Error.Message
		}
		close(t.done)
	}
}

// session is one conversation, without memory of others.
type session struct {
	*Client
	id, dir, model string
	may            string // its permission profile
	run            func(ctx context.Context, script string) (string, error)
	runs           int32 // allowed in the next answer; none until the code was found safe to run
}

// runTool is all a session can do besides reading, once it has runs.
var runTool = json.RawMessage(`[{"type": "function", "name": "run",
  "description": "Refuses until you are told that you may run code. Runs a bash script on a fresh Ubuntu machine and returns what it printed. It starts in a clone of the repository with the change; ../base is the same repository before it. Nothing is installed or built. The machine has internet, sudo, Node, Python, Go, Docker and Chrome, but no keys or accounts. It is thrown away afterwards and stops after 10 minutes, so put installing, your own test files and all you want to see into one script. The script and its output are public.",
  "inputSchema": {"type": "object", "additionalProperties": false, "required": ["script"], "properties": {"script": {"type": "string"}}}}]`)

// open starts a session that can use dir as the profile may says and, if run is given, have scripts run elsewhere. An empty model is the operator's default.
func (c *Client) open(ctx context.Context, may, instructions, dir, model string, run func(ctx context.Context, script string) (string, error)) (*session, error) {
	var tools json.RawMessage
	if run != nil {
		tools = runTool
	}
	params := map[string]any{
		"cwd": dir, "permissions": may, "approvalPolicy": "never", "approvalsReviewer": "user",
		"developerInstructions": instructions, "ephemeral": true, "model": orNull(model), "dynamicTools": tools,
		// Codex trusts a folder it may write to, unless told otherwise, and then follows the configuration in it.
		"config": map[string]any{"projects": map[string]any{dir: map[string]string{"trust_level": "untrusted"}}},
	}
	var raw json.RawMessage
	var got struct{ Thread struct{ ID string } }
	err := c.call(ctx, "thread/start", params, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	if err == nil && got.Thread.ID == "" {
		err = errors.New("codex started no thread")
	}
	if err == nil {
		if trace := openTrace(ctx); trace != nil {
			told, _ := json.Marshal(params)
			trace.add(message{Method: "thread/start", Params: told, Result: raw}) // the policy as it was, and the model
			c.mu.Lock()
			c.traces[got.Thread.ID] = trace
			c.mu.Unlock()
		}
	}
	return &session{Client: c, id: got.Thread.ID, dir: dir, model: model, may: may, run: run}, err
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// tokens is what the session has used so far, with its sub-agents.
func (s *session) tokens() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.used[s.id]
	for agent, session := range s.team {
		if session == s.id {
			n += s.used[agent]
		}
	}
	return n
}

// close also stops the sub-agents: codex lets them work on after their session was interrupted.
func (s *session) close() {
	var agents []string
	s.mu.Lock()
	for agent, session := range s.team {
		if session == s.id {
			agents = append(agents, agent)
			delete(s.team, agent)
			delete(s.used, agent)
		}
	}
	delete(s.used, s.id)
	trace := s.traces[s.id]
	delete(s.traces, s.id)
	s.mu.Unlock()
	trace.close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, agent := range agents {
		_ = s.call(ctx, "turn/interrupt", map[string]any{"threadId": agent, "turnId": ""}, nil) // whichever turn it is in
	}
	_ = s.call(ctx, "thread/unsubscribe", map[string]any{"threadId": s.id}, nil)
}

type againKey struct{}

// PayAgain has pay called before a question is asked again because its answer could not be used. If that
// returns an error, it is not asked.
func PayAgain(ctx context.Context, pay func() error) context.Context {
	return context.WithValue(ctx, againKey{}, pay)
}

// Again pays for asking once more, if anybody wants it paid.
func Again(ctx context.Context) error {
	if pay, ok := ctx.Value(againKey{}).(func() error); ok {
		return pay()
	}
	return nil
}

// ask puts one question, decodes the answer, which has the shape of schema, into out, and returns
// the tokens the session has used so far.
func (s *session) ask(ctx context.Context, prompt string, schema json.RawMessage, out any) (int64, error) {
	run := s.limited(ctx)
	if !s.SchemaInPrompt {
		text, tokens, err := s.turn(ctx, prompt, schema, run)
		if err != nil {
			return tokens, err
		}
		if err := json.Unmarshal([]byte(text), out); err != nil {
			return tokens, fmt.Errorf("the model's answer is not the requested JSON: %w", err)
		}
		return tokens, nil
	}
	shape, err := readSchema(schema)
	if err != nil {
		return 0, err
	}
	prompt += "\n\nWhen you are done, your last message must be one JSON value of this JSON Schema. Write no word before or after it, or it does not count:\n" + string(schema)
	for try := 1; ; try++ {
		text, tokens, err := s.turn(ctx, prompt, nil, run)
		if err != nil {
			return tokens, err
		}
		answer, err := answerIn(text, shape)
		if err == nil {
			if err := json.Unmarshal(answer, out); err != nil {
				return tokens, fmt.Errorf("the model's answer is not the requested JSON: %w", err)
			}
			return tokens, nil
		}
		if try == 3 {
			return tokens, fmt.Errorf("the model's answer is not the requested JSON: %w", err)
		}
		if unpaid := Again(ctx); unpaid != nil {
			return tokens, fmt.Errorf("the model's answer is not the requested JSON: %w; not asked again: %w", err, unpaid)
		}
		prompt = fmt.Sprintf("That answer cannot be used: %v. Give it again as one JSON value of this JSON Schema. Write no word before or after it:\n%s", err, schema)
	}
}

// limited is run for one question, however often it has to be asked, or nil if nothing may run.
func (s *session) limited(ctx context.Context) func(script string) (string, error) {
	if s.run == nil || s.runs <= 0 {
		return nil
	}
	left := atomic.Int32{}
	left.Store(s.runs)
	return func(script string) (string, error) {
		if left.Add(-1) < 0 {
			return "", errors.New("no runs left, answer with what you have")
		}
		return s.run(ctx, script)
	}
}

// turn is one message to the model and the last one it answers with.
func (s *session) turn(ctx context.Context, prompt string, schema json.RawMessage, run func(script string) (string, error)) (string, int64, error) {
	t := &turn{done: make(chan struct{}), run: run}
	s.mu.Lock()
	s.turns[s.id] = t
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.turns, s.id)
		s.mu.Unlock()
	}()
	var got struct{ Turn struct{ ID string } }
	err := s.call(ctx, "turn/start", map[string]any{
		"threadId": s.id, "input": []any{map[string]any{"type": "text", "text": prompt}}, "outputSchema": schema,
		"cwd": s.dir, "model": orNull(s.model), "permissions": s.may, "approvalPolicy": "never", "approvalsReviewer": "user",
	}, &got)
	if err != nil {
		return "", 0, err
	}
	if _, err := wait(ctx, s.Client, t.done); err != nil {
		if ctx.Err() == nil {
			return "", 0, err
		}
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.call(stop, "turn/interrupt", map[string]any{"threadId": s.id, "turnId": got.Turn.ID}, nil)
		return "", 0, ctx.Err()
	}
	if t.status != "completed" {
		return "", s.tokens(), fmt.Errorf("the model's turn ended as %s: %s", t.status, t.failure)
	}
	return t.text, s.tokens(), nil
}

// Question is a single one, with an answer in the shape of Schema.
type Question struct {
	Instructions, Prompt string
	Dir                  string // what the model can read
	Model                string
	Schema               json.RawMessage
}

// Ask decodes the answer into out and returns the tokens used, without cached ones.
func (c *Client) Ask(ctx context.Context, q Question, out any) (int64, error) {
	s, err := c.open(ctx, checkoutOnly, q.Instructions, q.Dir, q.Model, nil)
	if err != nil {
		return 0, err
	}
	defer s.close()
	return s.ask(ctx, q.Prompt, q.Schema, out)
}
