package runner_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/fake"
	"github.com/w512/gridwatch/internal/gpu"
	"github.com/w512/gridwatch/internal/report"
	"github.com/w512/gridwatch/internal/runner"
	"github.com/w512/gridwatch/internal/suite"
)

func TestRun(t *testing.T) {
	const key = "sk-test-do-not-leak"
	srv := httptest.NewServer((&fake.Server{APIKey: key, Context: 6000, Slots: 2}).Handler())
	defer srv.Close()
	c, err := client.New(client.Options{BaseURL: srv.URL + "/v1", APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "run.json")
	r := runner.New(runner.Options{
		Client: c, Repeat: 2, Out: out, Suite: "test",
		Target: report.Target{Name: "fake", URL: c.SafeURL()},
		Tests:  []suite.Test{suite.Prefill([]int{1000, 4000, 20000}), suite.Decode([]int{0}), suite.Concurrency([]int{3})},
	})
	go func() {
		for range r.Events() {
		}
	}()
	run, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	prefill := run.Tests[0].Points
	for i, want := range []int{1000, 4000} {
		p := prefill[i]
		if len(p.Samples) != 2 {
			t.Fatalf("%s: %d samples, %s%s", p.Label, len(p.Samples), p.Skipped, p.Error)
		}
		// The calibrated prompt must land close to the requested length.
		if got := p.Samples[0].PromptTokens; got < want*97/100 || got > want*103/100 {
			t.Errorf("prompt of %d tokens, want about %d", got, want)
		}
	}
	if prefill[2].Skipped == "" {
		t.Error("a prompt larger than the context must be skipped")
	}
	if d := run.Tests[1].Points[0].Samples[0]; d.CompletionTokens != 512 || d.DecodeTPS == 0 {
		t.Errorf("decode sample %+v", d)
	}
	if p := run.Tests[2].Points[0]; p.Samples[0].CompletionTokens != 3*512 || p.AggregateTPS.Median == 0 {
		t.Errorf("concurrency %+v", p.Samples)
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), key) {
		t.Fatal("API key in the report")
	}
	loaded, err := report.Load(out)
	if err != nil || loaded.ModelName() != "fake-model.gguf" || loaded.Finished.IsZero() {
		t.Fatalf("loaded %+v %v", loaded, err)
	}
	var text strings.Builder
	loaded.WriteText(&text)
	if !strings.Contains(text.String(), "does not fit") {
		t.Errorf("text report:\n%s", text.String())
	}
}

func TestInterruptKeepsPartialResults(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	out := filepath.Join(t.TempDir(), "run.json")
	r := runner.New(runner.Options{Client: c, Repeat: 1, Out: out, Tests: []suite.Test{suite.Prefill([]int{500, 600}), suite.Decode([]int{0})}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for e := range r.Events() {
			if e.Kind == suite.SampleDone {
				cancel()
			}
		}
	}()
	run, err := r.Run(ctx)
	if err == nil || len(run.Warnings) == 0 {
		t.Fatalf("err %v warnings %v", err, run.Warnings)
	}
	if loaded, err := report.Load(out); err != nil || len(loaded.Tests[0].Points[0].Samples) != 1 {
		t.Fatalf("partial report not saved: %v", err)
	}
}

func TestCache(t *testing.T) {
	const turns = 3
	for _, tc := range []struct {
		name   string
		server *fake.Server
		flag   string // expected on later turns; empty: none
		cached bool
	}{
		{"reused", &fake.Server{Cache: true, PrefillTPS: 20000}, "", true},
		{"reused silently", &fake.Server{Cache: true, HideCached: true, PrefillTPS: 20000}, "much faster than the first", false},
		{"no cache", &fake.Server{PrefillTPS: 20000}, "history was read again", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.server.Handler())
			defer srv.Close()
			c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
			r := runner.New(runner.Options{Client: c, Repeat: 2, Tests: []suite.Test{suite.Cache(4000, turns)}})
			done := 0
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				for e := range r.Events() {
					if e.Kind == suite.PointDone {
						done++
					}
				}
			}()
			run, err := r.Run(context.Background())
			<-finished
			if err != nil || done != turns {
				t.Fatalf("err %v, %d points reported", err, done)
			}
			points := run.Tests[0].Points
			if f := points[0].Flags(); len(f) != 0 {
				t.Errorf("first turn flagged: %v", f)
			}
			for i, p := range points[1:] {
				if len(p.Samples) != 2 {
					t.Fatalf("%s: %d samples, %s%s", p.Label, len(p.Samples), p.Skipped, p.Error)
				}
				// Every turn carries the history of the ones before it.
				if p.PromptTokens.Median <= points[i].PromptTokens.Median {
					t.Errorf("%s: prompt did not grow", p.Label)
				}
				flags := strings.Join(p.Flags(), "; ")
				if (tc.flag == "") != (flags == "") || !strings.Contains(flags, tc.flag) {
					t.Errorf("%s: flags %q, want %q", p.Label, flags, tc.flag)
				}
				if (p.CachedTokens > 3000) != tc.cached || p.PrefillTPS.N != 0 {
					t.Errorf("%s: cached %v, prefill %v", p.Label, p.CachedTokens, p.PrefillTPS)
				}
			}
		})
	}
}

func TestCacheNeedsContext(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{Context: 3500}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	r := runner.New(runner.Options{Client: c, Repeat: 1, Tests: []suite.Test{suite.Cache(4000, 2)}})
	go func() {
		for range r.Events() {
		}
	}()
	run, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range run.Tests[0].Points {
		if p.Skipped == "" || len(p.Samples) != 0 {
			t.Errorf("%s must be skipped", p.Label)
		}
	}
}

func TestSpec(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{DraftAccept: 25}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	r := runner.New(runner.Options{Client: c, Repeat: 2, Tests: []suite.Test{suite.Spec()}})
	go func() {
		for range r.Events() {
		}
	}()
	run, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	points := run.Tests[0].Points
	if len(points) != 4 {
		t.Fatalf("%d points", len(points))
	}
	for _, p := range points {
		if len(p.Samples) != 2 || p.Accepted() != "25%" {
			t.Errorf("%s: %d samples, accepted %s, %s%s", p.Label, len(p.Samples), p.Accepted(), p.Skipped, p.Error)
		}
	}
	// The fake server does not print the file back.
	if f := strings.Join(points[3].Flags(), "; "); !strings.Contains(f, "not the file with the edit") {
		t.Errorf("edit flags %q", f)
	}
}

func TestTools(t *testing.T) {
	for _, bad := range []bool{false, true} {
		srv := httptest.NewServer((&fake.Server{Cache: true, PrefillTPS: 40000, BadToolArgs: bad}).Handler())
		c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
		r := runner.New(runner.Options{Client: c, Repeat: 2, Tests: []suite.Test{suite.Tools(4000)}})
		go func() {
			for range r.Events() {
			}
		}()
		run, err := r.Run(context.Background())
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		points := run.Tests[0].Points
		for _, p := range points {
			want := 2
			if bad {
				want = 0
			}
			if len(p.Samples) != 2 || p.ValidTools != want || p.ToolCall.Median <= 0 {
				t.Errorf("bad=%v %s: %d samples, %d valid, %s%s %v", bad, p.Label, len(p.Samples), p.ValidTools, p.Skipped, p.Error, p.Flags())
			}
		}
		if got := strings.Join(points[0].Flags(), ";"); strings.Contains(got, "cache") {
			t.Errorf("cold request reused a prompt: %s", got)
		}
		if points[1].CachedTokens < 2000 {
			t.Errorf("second request cached %v", points[1].CachedTokens)
		}
	}
}

func TestVision(t *testing.T) {
	for _, blind := range []bool{false, true} {
		srv := httptest.NewServer((&fake.Server{NoVision: blind}).Handler())
		c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
		r := runner.New(runner.Options{Client: c, Repeat: 1, Tests: []suite.Test{suite.Vision([]int{0, 64, 128})}})
		go func() {
			for range r.Events() {
			}
		}()
		run, err := r.Run(context.Background())
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		points := run.Tests[0].Points
		if len(points) != 3 || len(points[0].Samples) != 1 {
			t.Fatalf("blind=%v: %d points", blind, len(points))
		}
		for _, p := range points[1:] {
			if blind && (p.Skipped != "server does not accept images" || p.Error != "") {
				t.Errorf("%s: skipped %q error %q", p.Label, p.Skipped, p.Error)
			}
			if !blind && (len(p.Samples) != 1 || p.PromptTokens.Median-points[0].PromptTokens.Median < 200 || len(p.Flags()) != 0) {
				t.Errorf("%s: %+v", p.Label, p.Samples)
			}
		}
	}
}

func TestFullOnlyTests(t *testing.T) {
	// Two remembered conversations: a third one pushes the first out.
	srv := httptest.NewServer((&fake.Server{Cache: true, Remember: 2, Slots: 2, PrefillTPS: 40000, DecodeTPS: 4000}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	r := runner.New(runner.Options{Client: c, Repeat: 2, Tests: []suite.Test{
		suite.Slots(4000, []int{0, 2}),
		suite.Contention(),
		suite.Idle([]int{1}),
		// Long periods: on a slow machine one request must not fill a whole one.
		suite.Thermal(1500*time.Millisecond, 3),
	}})
	go func() {
		for range r.Events() {
		}
	}()
	run, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	slots := run.Tests[0].Points
	if len(slots[0].Flags()) != 0 || slots[0].CachedTokens < 3000 {
		t.Errorf("nothing in between: cached %v flags %v", slots[0].CachedTokens, slots[0].Flags())
	}
	if got := strings.Join(slots[1].Flags(), ";"); !strings.Contains(got, "read again") {
		t.Errorf("two dialogues in between must evict: %q", got)
	}
	for _, p := range run.Tests[1].Points {
		if len(p.Samples) != 2 || p.TTFT.Median <= 0 {
			t.Errorf("contention %s: %d samples %s%s", p.Label, len(p.Samples), p.Skipped, p.Error)
		}
	}
	if p := run.Tests[2].Points[0]; len(p.Samples) != 1 {
		t.Errorf("idle must measure once, got %d", len(p.Samples))
	}
	for _, p := range run.Tests[3].Points {
		if len(p.Samples) == 0 || p.DecodeTPS.Median <= 0 {
			t.Errorf("thermal %s: %d samples %s%s", p.Label, len(p.Samples), p.Skipped, p.Error)
		}
	}
}

func TestSpecReasoning(t *testing.T) {
	for name, tc := range map[string]struct {
		server *fake.Server
		tokens int  // completion tokens of the prose sample
		marked bool // as holding reasoning
	}{
		"obeys":   {&fake.Server{Reasoning: 600, ObeysNoThink: true}, 512, false},
		"ignores": {&fake.Server{Reasoning: 600}, 8192, true},
		"rejects": {&fake.Server{Strict: true}, 512, false},
	} {
		srv := httptest.NewServer(tc.server.Handler())
		c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
		r := runner.New(runner.Options{Client: c, Repeat: 1, Tests: []suite.Test{suite.Spec()}})
		go func() {
			for range r.Events() {
			}
		}()
		run, err := r.Run(context.Background())
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		p := run.Tests[0].Points[0]
		if len(p.Samples) != 1 {
			t.Fatalf("%s: %s%s", name, p.Skipped, p.Error)
		}
		flags := strings.Join(p.Flags(), ";")
		if p.Samples[0].CompletionTokens != tc.tokens || strings.Contains(flags, "reasoning") != tc.marked ||
			strings.Contains(flags, "before the answer") {
			t.Errorf("%s: %d tokens, flags %q", name, p.Samples[0].CompletionTokens, flags)
		}
		if strings.Contains(flags, "estimate") != tc.marked {
			t.Errorf("%s: an estimate must be marked as one: %q", name, flags)
		}
	}
}

func TestResume(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	out := filepath.Join(t.TempDir(), "run.json")
	tests := []suite.Test{suite.Prefill([]int{500}), suite.Decode([]int{0}), suite.Concurrency([]int{1})}
	start := func(prior *report.Run, stopAt string) (*report.Run, []string, error) {
		r := runner.New(runner.Options{Client: c, Repeat: 1, Out: out, Tests: tests, Resume: prior})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var ran []string
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			for e := range r.Events() {
				if e.Kind == suite.TestStarted {
					ran = append(ran, e.Test)
				}
				if e.Kind == suite.SampleDone && e.Test == stopAt {
					cancel()
				}
			}
		}()
		run, err := r.Run(ctx)
		<-finished
		return run, ran, err
	}

	if _, _, err := start(nil, "decode"); err == nil {
		t.Fatal("the first run must be interrupted")
	}
	prior, err := report.Load(out)
	if err != nil || prior.Unfinished(len(tests)) != 2 || !prior.Tests[0].Done || prior.Tests[1].Done {
		t.Fatalf("interrupted run: %v %+v", err, prior)
	}
	run, ran, err := start(prior, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ran, ",") != "decode,concurrency" {
		t.Errorf("resumed run measured %v", ran)
	}
	saved, err := report.Load(out)
	if err != nil || saved.Unfinished(len(tests)) != 0 || len(saved.Tests) != 3 || len(saved.Resumed) != 1 ||
		!saved.Started.Equal(prior.Started) || run.Tests[0].Points[0].TTFT != prior.Tests[0].Points[0].TTFT {
		t.Fatalf("resumed report: %v %+v", err, saved)
	}
	if got := strings.Join(saved.Warnings, ";"); !strings.Contains(got, "resumed") || strings.Contains(got, "interrupted") {
		t.Errorf("warnings %q", got)
	}

	// Another model or another suite: refuse and leave the file alone.
	before, _ := os.ReadFile(out)
	other := *saved
	other.Server.ServedModel = "something-else"
	if run, _, err := start(&other, ""); err == nil || run != nil {
		t.Errorf("another model: %v", err)
	}
	tests = tests[1:]
	if run, _, err := start(saved, ""); err == nil || run != nil {
		t.Errorf("another suite: %v", err)
	}
	if after, _ := os.ReadFile(out); string(after) != string(before) {
		t.Error("a refused resume changed the file")
	}
}

func TestReplay(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{Cache: true}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	r := runner.New(runner.Options{Client: c, Repeat: 2, Tests: []suite.Test{suite.Replay()}})
	go func() {
		for range r.Events() {
		}
	}()
	run, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	test := run.Tests[0]
	last := 0.0
	for i, p := range test.Points {
		if len(p.Samples) != 2 {
			t.Fatalf("%s: %d samples, %s%s", p.Label, len(p.Samples), p.Skipped, p.Error)
		}
		if p.PromptTokens.Median <= last {
			t.Errorf("%s: the context did not grow", p.Label)
		}
		if i > 0 && (p.CachedTokens < last*9/10 || len(p.Flags()) != 0) {
			t.Errorf("%s: cached %v of %v, flags %v", p.Label, p.CachedTokens, last, p.Flags())
		}
		last = p.PromptTokens.Median
	}
	if last < 18000 || last > 28000 || test.SessionMs() <= 0 {
		t.Errorf("session ends at %v tokens, %v ms", last, test.SessionMs())
	}
}

// steady is a card that draws 100 W, measured every 10 ms since start.
type steady struct {
	start     time.Time
	throttled bool
}

func (s steady) at(t time.Time) gpu.Reading {
	return gpu.Reading{At: t, Name: "Test card", PowerW: 100, TempC: 60, CoreMHz: 2000, VRAMTotalMB: 1024, Throttled: s.throttled}
}
func (s steady) Describe() string            { return "local" }
func (s steady) Latest() (gpu.Reading, bool) { return s.at(time.Now()), true }
func (s steady) Between(from, to time.Time) (out []gpu.Reading) {
	const step = 10 * time.Millisecond
	for t := s.start.Add((from.Sub(s.start)/step + 1) * step); !t.After(to); t = t.Add(step) {
		if t.After(s.start) {
			out = append(out, s.at(t))
		}
	}
	return out
}

func TestGPU(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{DecodeTPS: 2000, PrefillTPS: 20000}).Handler())
	defer srv.Close()
	c, _ := client.New(client.Options{BaseURL: srv.URL + "/v1"})
	out := filepath.Join(t.TempDir(), "run.json")
	r := runner.New(runner.Options{Client: c, Repeat: 1, Out: out, GPU: steady{start: time.Now().Add(-time.Second), throttled: true},
		Tests: []suite.Test{suite.Decode([]int{0}), suite.Concurrency([]int{2})}})
	go func() {
		for range r.Events() {
		}
	}()
	if _, err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, err := report.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	g := run.GPU
	if g == nil || g.Name != "Test card" || len(g.Timeline) < 20 {
		t.Fatalf("gpu %+v", g)
	}
	for i := 1; i < len(g.Timeline); i++ {
		if g.Timeline[i].T <= g.Timeline[i-1].T {
			t.Fatalf("timeline not in order at %d: %v", i, g.Timeline[i-1:i+1])
		}
	}
	d, parallel := run.Tests[0].Points[0], run.Tests[1].Points[0]
	if d.PowerW.Median != 100 || d.TempC.Max != 60 || d.PerWatt.Median != d.DecodeTPS.Median/100 {
		t.Errorf("decode gpu %+v %+v, decode %v", d.PowerW, d.PerWatt, d.DecodeTPS.Median)
	}
	if parallel.PerWatt.Median != parallel.AggregateTPS.Median/100 {
		t.Errorf("parallel streams count together: %v of %v", parallel.PerWatt.Median, parallel.AggregateTPS.Median)
	}
	if f := d.Flags(); len(f) != 1 || f[0] != "GPU thermal slowdown" {
		t.Errorf("flags %v", f)
	}
	var text strings.Builder
	run.WriteText(&text)
	if !strings.Contains(text.String(), "t/s per W") || !strings.Contains(text.String(), "Test card") {
		t.Errorf("text report:\n%s", text.String())
	}
}
