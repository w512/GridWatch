package suite

import (
	"strings"
	"testing"
)

func TestEdited(t *testing.T) {
	if n := strings.Count(editSample, editOld); n != 1 {
		t.Fatalf("the sample must hold %s once, has %d", editOld, n)
	}
	want := strings.Replace(editSample, editOld, editNew, 1)
	if !edited("```go\n" + want + "```\n") {
		t.Error("the edited file in a code fence must pass")
	}
	for name, answer := range map[string]string{
		"unchanged": editSample,
		"cut off":   want[:len(want)/2],
		"only line": editNew,
	} {
		if edited(answer) {
			t.Errorf("%s must not pass", name)
		}
	}
}

func TestSpecTopicsDiffer(t *testing.T) {
	for v := 1; v < editKind; v++ {
		a, _ := specRequest(v, 1)
		b, _ := specRequest(v, 2)
		if a == b {
			t.Errorf("%s: repetitions ask for the same text", specKinds[v-1].label)
		}
	}
}
