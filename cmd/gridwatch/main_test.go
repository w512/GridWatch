package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/w512/gridwatch/internal/fake"
	"github.com/w512/gridwatch/internal/report"
)

// A run of a model other than the target's own must resume with that model,
// without -model being given again.
func TestResumeKeepsModel(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{}).Handler())
	defer srv.Close()
	dir := t.TempDir()
	config := filepath.Join(dir, "gridwatch.yaml")
	yaml := "targets:\n  box:\n    url: " + srv.URL + "/v1\n    model: usual\n"
	if err := os.WriteFile(config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-config", config, "-headless", "-pause", "1ms"}
	err := bench(context.Background(), append(args, "-target", "box", "-model", "other", "-suite", "decode", "-repeat", "1", "-out", dir))
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := filepath.Glob(filepath.Join(dir, "run-box-*.json"))
	if len(runs) != 1 {
		t.Fatalf("runs: %q", runs)
	}
	run, err := report.Load(runs[0])
	if err != nil {
		t.Fatal(err)
	}
	run.Tests[0].Done = false
	if err := run.Save(runs[0]); err != nil {
		t.Fatal(err)
	}
	if err := bench(context.Background(), append(args, "-resume", runs[0])); err != nil {
		t.Fatal(err)
	}

	// A finished run takes further tests, but not another suite.
	if err := bench(context.Background(), append(args, "-resume", runs[0], "-suite", "concurrency")); err == nil {
		t.Error("a suite without the saved tests must be refused")
	}
	if err := bench(context.Background(), append(args, "-resume", runs[0], "-suite", "decode,concurrency")); err != nil {
		t.Fatal(err)
	}
	if run, err = report.Load(runs[0]); err != nil {
		t.Fatal(err)
	}
	if len(run.Tests) != 2 || !run.Tests[1].Done || run.Suite != "decode,concurrency" {
		t.Errorf("suite %q, %d tests", run.Suite, len(run.Tests))
	}
}
