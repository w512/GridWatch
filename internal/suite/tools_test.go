package suite

import (
	"testing"

	"github.com/w512/gridwatch/internal/client"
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
