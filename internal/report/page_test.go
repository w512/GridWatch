package report

import (
	"bytes"
	"flag"
	"os"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// sampleRun is a small run; speed scales its figures.
func sampleRun(name, model string, speed float64) *Run {
	point := func(label string, value int, samples ...Sample) *Point {
		p := &Point{Label: label, Value: value, Samples: samples}
		p.Summarise()
		return p
	}
	r := &Run{
		Schema: Schema, Version: "test", Started: time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC),
		Target: Target{Name: name, URL: "http://127.0.0.1:8080/v1", TLS: "none"},
		Server: Server{ServedModel: model, Context: 8192}, Suite: "quick", Repeat: 1,
		GPU: &GPU{Source: "ssh://secret-user@secret-host", Name: "Card " + name, VRAMTotalMB: 24576},
		Tests: []*Test{
			{ID: "prefill", Title: "Prefill by prompt length", Points: []*Point{
				point("1K", 1024, Sample{PromptTokens: 1024, TTFTms: 1000 / speed, PrefillTPS: 1000 * speed}),
				point("4K", 4096, Sample{PromptTokens: 4096, TTFTms: 4200 / speed, PrefillTPS: 975 * speed}),
				{Label: "16K", Value: 16384, Skipped: "does not fit the 8192 token context"},
			}},
			{ID: "decode", Title: "Generation by context depth", Points: []*Point{
				point("0", 0, Sample{TTFTms: 20, DecodeTPS: 50 * speed, DecodePowerW: 100, PowerW: 100, TempMaxC: 60, Flags: []string{"short answer"}}),
			}},
		},
		Warnings: []string{"run resumed"},
	}
	for i := range 30 {
		r.GPU.Timeline = append(r.GPU.Timeline, GPUPoint{T: float64(i), PowerW: 90 + float64(i%5), TempC: 50 + float64(i)/3, CoreMHz: 2000})
	}
	return r
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := "testdata/" + name
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s changed; check it and run: go test ./internal/report -update", path)
	}
}

func TestGolden(t *testing.T) {
	one := []Input{{Run: sampleRun("alpha", "model-a", 1)}}
	two := []Input{{Run: sampleRun("alpha", "model-a", 1)}, {Label: "Beta box", Run: sampleRun("beta", "model-a", 2)}}
	for name, in := range map[string][]Input{"report": one, "compare": two} {
		var html, md bytes.Buffer
		if err := WriteHTML(&html, in); err != nil {
			t.Fatal(err)
		}
		if err := WriteMarkdown(&md, in); err != nil {
			t.Fatal(err)
		}
		golden(t, name+".html", html.Bytes())
		golden(t, name+".md", md.Bytes())
		for _, out := range []string{html.String(), md.String()} {
			if strings.Contains(out, "secret-") {
				t.Errorf("%s: the SSH address of the card is in the page", name)
			}
			if strings.Contains(out, "%!") {
				t.Errorf("%s: broken formatting", name)
			}
		}
		if strings.Contains(html.String(), "http://www") || strings.Contains(html.String(), "<script") || strings.Contains(html.String(), "src=") {
			t.Errorf("%s: the page must load nothing and run nothing", name)
		}
	}
}

func TestComparison(t *testing.T) {
	in := []Input{{Run: sampleRun("alpha", "model-a", 1)}, {Run: sampleRun("beta", "model-a", 2)}, {Run: sampleRun("gamma", "model-b", 9)}}
	p, err := buildPage(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Notices) != 1 || !strings.Contains(p.Notices[0], "Models differ") {
		t.Errorf("notices %q", p.Notices)
	}
	first := p.Headlines[0]
	if first.Name != "Reading a 4K prompt" || first.Cells[0].Best || !first.Cells[1].Best || first.Cells[0].Ratio != "0.50×" {
		t.Errorf("headline %+v", first)
	}
	// Another model is shown but not ranked, however fast.
	if c := first.Cells[2]; c.Best || c.Ratio != "" {
		t.Errorf("another model ranked: %+v", c)
	}
	in[1].Run.GPU.Name = "Apple M9"
	for _, h := range headlines(in) {
		if strings.Contains(h.Name, "per watt") && (h.Cells[0].Best || h.Cells[1].Best || h.Cells[1].Ratio != "") {
			t.Errorf("Apple watts ranked against a card: %+v", h)
		}
	}
	if _, err := buildPage(make([]Input, MaxCompared+1)); err == nil {
		t.Error("too many runs must be refused")
	}
}

func TestModelsOnOneMachine(t *testing.T) {
	in := []Input{{Run: sampleRun("box", "model-a", 1)}, {Run: sampleRun("box", "model-b", 2)}}
	p, err := buildPage(in)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Models || p.Note == "" || len(p.Notices) != 0 {
		t.Errorf("models %v, notices %q", p.Models, p.Notices)
	}
	if p.Runs[0].Label != "model-a" || p.Runs[1].Label != "model-b" {
		t.Errorf("labels %q, %q", p.Runs[0].Label, p.Runs[1].Label)
	}
	if c := p.Headlines[0].Cells; !c[1].Best || c[0].Ratio != "0.50×" {
		t.Errorf("not ranked: %+v", c)
	}
	// One address is not one machine without the same card.
	in[1].Run.GPU = nil
	if oneMachine(in) {
		t.Error("a run without a card taken for the same machine")
	}
}

func TestHostileStrings(t *testing.T) {
	r := sampleRun("alpha", `<script>alert(1)</script>|x`, 1)
	r.Tests[0].Points[0].Label = `"><img src=x>`
	r.Tests[1].Points[0].Error = "<b>boom</b>\n# heading"
	in := []Input{{Label: `</title><script>`, Run: r}}
	var html, md bytes.Buffer
	if err := WriteHTML(&html, in); err != nil {
		t.Fatal(err)
	}
	if err := WriteMarkdown(&md, in); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"html": html.String(), "markdown": md.String()} {
		for _, bad := range []string{"<script", "<img", "<b>boom"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s holds %q", name, bad)
			}
		}
	}
	if strings.Contains(md.String(), "\n# heading") {
		t.Error("an error message must not start a Markdown heading")
	}
}

func TestThin(t *testing.T) {
	var points []xy
	for i := range 1000 {
		points = append(points, xy{float64(i) / 4, 10})
	}
	points[400].y = 0                    // an unknown reading
	points = append(points, xy{900, 20}) // after a long pause
	lines := thin(points, 900, 360)
	n := 0
	for _, l := range lines {
		n += len(l)
	}
	if len(lines) != 3 || n > 370 {
		t.Errorf("%d lines, %d points", len(lines), n)
	}
}
