package suite

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
)

const (
	toolsAnswer = 512
	// What the 20 definitions add to the prompt, rounded up.
	toolsTokens = 2000
)

// tool builds a definition; every argument is a required string.
func tool(name, description string, args ...string) client.Tool {
	props := map[string]any{}
	for _, a := range args {
		props[a] = map[string]string{"type": "string"}
	}
	params, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": args})
	return client.Tool{Name: name, Description: description, Parameters: params}
}

func agentTools() []client.Tool {
	return []client.Tool{
		tool("read_file", "Read a file of the project.", "path"),
		tool("write_file", "Create or overwrite a file.", "path", "content"),
		tool("edit_file", "Replace one piece of text in a file.", "path", "old_text", "new_text"),
		tool("list_directory", "List the entries of a directory.", "path"),
		tool("search_code", "Search the project for a regular expression.", "pattern"),
		tool("run_command", "Run a shell command and return its output.", "command"),
		tool("run_tests", "Run the tests of a package.", "package"),
		tool("git_diff", "Show uncommitted changes of a path.", "path"),
		tool("git_log", "Show recent commits touching a path.", "path"),
		tool("git_commit", "Commit staged changes.", "message"),
		tool("create_branch", "Create and switch to a branch.", "name"),
		tool("open_issue", "Open an issue in the tracker.", "title", "body"),
		tool("read_issue", "Read an issue from the tracker.", "id"),
		tool("web_search", "Search the web.", "query"),
		tool("fetch_url", "Download a web page as text.", "url"),
		tool("query_database", "Run a read-only SQL query.", "sql"),
		tool("read_logs", "Read recent log lines of a service.", "service"),
		tool("restart_service", "Restart a service.", "service"),
		tool("send_message", "Send a message to a channel.", "channel", "text"),
		tool("schedule_task", "Run a command at a later time.", "when", "command"),
	}
}

var toolTasks = []string{
	"Show me what is in the file cmd/server/main.go.",
	"Find every place in the project that mentions retry_limit.",
	"Check the recent log lines of the billing service.",
	"Run the tests of the storage package.",
	"List the entries of the docs directory.",
	"Show the recent commits that touched go.mod.",
}

// Tools measures an agent-like request: a long system prompt with many tools,
// first cold and then again with another task.
func Tools(tokens int) Test {
	return Test{
		ID: "tools", Title: "Tool calls with a long system prompt", Points: []int{1, 2},
		Weight: func(v int) float64 {
			if v == 1 {
				return float64(tokens + toolsTokens + decodeCost*64)
			}
			return float64(decodeCost * 64)
		},
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			var system string
			var tools []client.Tool
			var coldPrompt int
			var coldTTFT float64
			e.sequences(ctx, out, points,
				func(v int) string { return []string{"cold", "cached"}[v-1] },
				e.fits(tokens+toolsTokens, toolsAnswer),
				func(ctx context.Context, i, rep int, label string) (report.Sample, error) {
					if i == 0 {
						nonce := rand.Uint64()
						system = prompt.Build(e.Calibration, tokens, nonce, seed("tools", tokens, rep),
							"You are a coding agent working on the project described above. Use the tools to do what is asked.")
						tools = agentTools()
						// Some chat templates put the tools first.
						tools[0].Description += fmt.Sprintf(" Session %016x.", nonce)
					}
					res, err := e.chat(ctx, client.Request{
						System: system, Tools: tools, MaxTokens: toolsAnswer,
						User: toolTasks[(2*(rep-1)+i)%len(toolTasks)],
					}, e.progress(out.ID, label, rep))
					if err != nil {
						return report.Sample{}, err
					}
					s := Measure(res, toolsAnswer, false)
					s.DecodeTPS, s.ServerDecodeTPS = 0, 0 // too few tokens to mean anything
					s.ToolCalls, s.ToolCallMs = len(res.ToolCalls), ms(res.LastToolCall)
					if problem := checkCalls(res.ToolCalls, tools); problem != "" {
						s.Flags = append(s.Flags, problem)
					} else {
						s.ToolsValid = true
					}
					if i == 0 {
						coldPrompt, coldTTFT = s.PromptTokens, s.TTFTms
					} else {
						judgeReuse(&s, coldPrompt, coldTTFT, "the system prompt was read again")
					}
					return s, nil
				})
		},
	}
}

// checkCalls returns what is wrong with the form of the calls, if anything.
func checkCalls(calls []client.ToolCall, tools []client.Tool) string {
	if len(calls) == 0 {
		return "no tool call in the answer"
	}
	for _, c := range calls {
		i := slices.IndexFunc(tools, func(t client.Tool) bool { return t.Name == strings.TrimSpace(c.Name) })
		if i < 0 {
			return "call of a tool that was not offered"
		}
		var args map[string]any
		if json.Unmarshal([]byte(c.Arguments), &args) != nil || args == nil {
			return "tool arguments are not a JSON object"
		}
		var schema struct {
			Required []string `json:"required"`
		}
		_ = json.Unmarshal(tools[i].Parameters, &schema)
		for _, r := range schema.Required {
			if _, ok := args[r]; !ok {
				return "a required tool argument is missing"
			}
		}
	}
	return ""
}
