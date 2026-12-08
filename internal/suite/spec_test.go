package suite

import (
	"strings"
	"testing"
	"time"

	"github.com/w512/gridwatch/internal/client"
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

func TestAnswerRate(t *testing.T) {
	// 100 chunks of reasoning, then 50 of answer over one second; two tokens
	// in every chunk.
	res := &client.Result{TokenTimes: make([]time.Duration, 150), ContentChunks: 50,
		FirstContent: 2 * time.Second, LastToken: 3 * time.Second}
	if got := answerRate(res, 300); got != 99 {
		t.Errorf("rate %v, want 99", got)
	}
	res.ContentChunks = 5
	if got := answerRate(res, 300); got != 0 {
		t.Errorf("a few tokens give no rate, got %v", got)
	}
}
