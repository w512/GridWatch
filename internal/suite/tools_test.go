package suite

import (
	"testing"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
)

func TestCheckCalls(t *testing.T) {
	tools := agentTools()
	if len(tools) != 20 {
		t.Fatalf("%d tools", len(tools))
	}
	for name, c := range map[string]struct {
		call client.ToolCall
		ok   bool
	}{
		"valid":            {client.ToolCall{Name: "read_file", Arguments: `{"path":"a"}`}, true},
		"unknown tool":     {client.ToolCall{Name: "rm", Arguments: `{}`}, false},
		"broken json":      {client.ToolCall{Name: "read_file", Arguments: `{"path":`}, false},
		"not an object":    {client.ToolCall{Name: "read_file", Arguments: `null`}, false},
		"missing argument": {client.ToolCall{Name: "write_file", Arguments: `{"path":"a"}`}, false},
	} {
		if got := checkCalls([]client.ToolCall{c.call}, tools); (got == "") != c.ok {
			t.Errorf("%s: %q", name, got)
		}
	}
	if checkCalls(nil, tools) == "" {
		t.Error("no calls must not pass")
	}
}

func TestAgentSession(t *testing.T) {
	pending := false
	for i, s := range agentSession {
		// A step brings either a message or the result of the call before.
		if (s.user == "") != pending {
			t.Errorf("step %d does not follow the one before", i+1)
		}
		pending = s.call != ""
		if pending {
			c := scripted(&Env{Calibration: prompt.Default}, "id", s, 1, i)
			if got := checkCalls([]client.ToolCall{{Name: c.Function.Name, Arguments: c.Function.Arguments}}, agentTools()); got != "" {
				t.Errorf("step %d: %s", i+1, got)
			}
		}
	}
}
