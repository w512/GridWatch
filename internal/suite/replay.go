package suite

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
)

// agentStep is one request of the scripted session: what arrives, how long an
// answer may be, and what the history says the assistant did.
type agentStep struct {
	user   string // a message from the person; otherwise a tool result arrives
	result int    // tokens of the tool result
	answer int    // token limit of the request

	say  string
	call string // tool the assistant calls; empty: none
	arg  string
	body int // tokens of text in the call, as when writing code
}

var agentSession = []agentStep{
	{user: "The nightly export fails when a record has no owner. Find the cause and fix it.", answer: 200,
		say: "I will start with the exporter.", call: "read_file", arg: "export/job.go"},
	{result: 3000, answer: 150, say: "Let me find where owners are loaded.", call: "search_code", arg: "LoadOwner"},
	{result: 800, answer: 150, say: "The store is the place to look.", call: "read_file", arg: "store/owners.go"},
	{result: 4000, answer: 500, say: "A missing owner returns nil without an error. Fixing the caller.", call: "edit_file", arg: "export/job.go", body: 300},
	{result: 40, answer: 100, say: "Now the tests.", call: "run_tests", arg: "export"},
	{result: 1500, answer: 400, say: "One test expects the old behaviour. Updating it.", call: "edit_file", arg: "export/job_test.go", body: 250},
	{result: 40, answer: 100, say: "Running them again.", call: "run_tests", arg: "export"},
	{result: 600, answer: 300, say: "Fixed: records without an owner are exported with an empty owner field, and the tests pass."},
	{user: "Good. Mention this in the export documentation too.", answer: 150,
		say: "Reading the document first.", call: "read_file", arg: "docs/export.md"},
	{result: 3000, answer: 600, say: "Adding a paragraph about records without an owner.", call: "edit_file", arg: "docs/export.md", body: 150},
}

const (
	agentSystem = 5 * k
	// Everything the session sends, rounded up.
	agentContext = 25 * k
)

// Replay plays the scripted agent session: a growing context of tool results.
func Replay() Test {
	values := make([]int, len(agentSession))
	for i := range values {
		values[i] = i + 1
	}
	return Test{
		ID: "replay", Title: "Agent session", Points: values,
		Weight: func(v int) float64 {
			s := agentSession[v-1]
			n := s.result + decodeCost*s.answer
			if v == 1 {
				n += agentSystem + toolsTokens
			}
			return float64(n)
		},
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			var (
				system    string
				tools     []client.Tool
				history   []client.Message
				pending   string // id of the call waiting for its result
				previous  int    // prompt tokens of the step before
				resultFor = func(tokens, rep, i int) string {
					if tokens < 100 {
						return "ok"
					}
					return prompt.Filler(e.Calibration.Chars(tokens, 0), seed("replay", i, rep))
				}
			)
			e.sequences(ctx, out, points,
				func(v int) string { return fmt.Sprintf("step %d", v) },
				e.fits(agentContext, agentSession[len(agentSession)-1].answer),
				func(ctx context.Context, i, rep int, label string) (report.Sample, error) {
					step := agentSession[i]
					if i == 0 {
						nonce := rand.Uint64()
						system = prompt.Build(e.Calibration, agentSystem, nonce, seed("replay", -1, rep),
							"You are a coding agent working on the project described above. Use the tools to do what is asked.")
						tools = agentTools()
						tools[0].Description += fmt.Sprintf(" Session %016x.", nonce)
						history, pending, previous = nil, "", 0
					}
					if step.user != "" {
						history = append(history, client.Message{Role: "user", Content: step.user})
					} else {
						history = append(history, client.Message{Role: "tool", ToolCallID: pending, Content: resultFor(step.result, rep, i)})
					}
					res, err := e.chat(ctx, client.Request{System: system, Tools: tools, History: slices.Clone(history), MaxTokens: step.answer},
						e.progress(out.ID, label, rep))
					if err != nil {
						return report.Sample{}, err
					}
					said := client.Message{Role: "assistant", Content: step.say}
					if step.call != "" {
						pending = fmt.Sprintf("call_%d", i+1)
						said.ToolCalls = []client.HistoryCall{scripted(e, pending, step, rep, i)}
					}
					history = append(history, said)

					s := Measure(res, step.answer, false)
					s.PrefillTPS, s.ServerPrefillTPS = 0, 0 // how much was new is not always known
					if s.CompletionTokens < 32 {
						s.DecodeTPS, s.ServerDecodeTPS = 0, 0
					}
					if i > 0 {
						s.Flags = slices.DeleteFunc(s.Flags, func(f string) bool { return f == flagCached })
						if s.CachedTokens < previous/2 {
							s.Flags = append(s.Flags, "the server reports no reuse of the history")
						}
					}
					previous = s.PromptTokens
					return s, nil
				})
		},
	}
}

// scripted is the tool call the history shows for a step.
func scripted(e *Env, id string, step agentStep, rep, i int) client.HistoryCall {
	// The argument names follow the definitions in agentTools.
	args := map[string]string{}
	switch step.call {
	case "search_code":
		args["pattern"] = step.arg
	case "run_tests":
		args["package"] = step.arg
	case "edit_file":
		args["path"] = step.arg
		args["old_text"] = "return nil"
		args["new_text"] = prompt.Filler(e.Calibration.Chars(step.body, 0), seed("replay-edit", i, rep))
	default:
		args["path"] = step.arg
	}
	raw, _ := json.Marshal(args) // strings cannot fail
	c := client.HistoryCall{ID: id, Type: "function"}
	c.Function.Name, c.Function.Arguments = step.call, string(raw)
	return c
}
