package runner_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/fake"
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
