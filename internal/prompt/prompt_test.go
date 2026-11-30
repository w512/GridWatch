package prompt

import (
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	c := Fit(2000, 540, 12000, 3040) // 0.25 tokens per char, 40 overhead
	if !c.Measured || c.PerChar != 0.25 || c.Overhead != 40 {
		t.Fatalf("%+v", c)
	}
	a := Build(c, 1040, 1, 7, ShortAnswer)
	b := Build(c, 1040, 2, 7, ShortAnswer)
	if len(a) != 4000 {
		t.Errorf("length %d, want 4000", len(a))
	}
	if a[:18] == b[:18] {
		t.Error("different nonces must differ from the start, or the cache answers")
	}
	if a[19:] != b[19:] || !strings.HasSuffix(a, ShortAnswer) {
		t.Error("the body is fixed by the seed")
	}
	if Filler(500, 1) == Filler(500, 2) {
		t.Error("seeds must give different text")
	}
}
