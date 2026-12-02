package suite

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/w512/gridwatch/internal/client"
)

const msec = time.Millisecond

func TestMeasure(t *testing.T) {
	s := Measure(&client.Result{
		FirstToken: 500 * msec, LastToken: 1500 * msec, Total: 1600 * msec,
		TokenTimes: []time.Duration{500 * msec, 600 * msec, 1000 * msec, 1500 * msec},
		Usage:      &client.Usage{PromptTokens: 1100, CompletionTokens: 41, CachedTokens: 100},
	}, 41, true)
	close := func(name string, got, want float64) {
		if math.Abs(got-want) > 0.001 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	close("ttft", s.TTFTms, 500)
	close("prefill (uncached tokens only)", s.PrefillTPS, 2000)
	close("decode (tokens from usage, not chunks)", s.DecodeTPS, 40)
	close("max gap", s.GapMaxms, 500)
	if s.Stalls != 2 || slices.Contains(s.Flags, "short answer") || slices.Contains(s.Flags, "prompt partly served from cache") {
		t.Errorf("stalls %d flags %v", s.Stalls, s.Flags)
	}
}

func TestMeasureFlags(t *testing.T) {
	s := Measure(&client.Result{FirstToken: msec, LastToken: msec, TokenTimes: []time.Duration{msec},
		Usage: &client.Usage{PromptTokens: 1000, CompletionTokens: 1, CachedTokens: 900}}, 512, true)
	if !slices.Contains(s.Flags, "short answer") || !slices.Contains(s.Flags, "prompt partly served from cache") || s.DecodeTPS != 0 {
		t.Errorf("flags %v decode %v", s.Flags, s.DecodeTPS)
	}
}

func TestSelect(t *testing.T) {
	if tests, err := Select("decode,prefill"); err != nil || len(tests) != 2 || tests[0].ID != "decode" {
		t.Fatalf("%v %v", tests, err)
	}
	if _, err := Select("nope"); err == nil {
		t.Fatal("unknown test must fail")
	}
}
