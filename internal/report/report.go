// Package report holds the result of a run. The JSON form is the source of
// truth: every other presentation is made from it.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/stats"
)

// Schema is the version of the JSON layout.
const Schema = 1

// Run is one bench run.
type Run struct {
	Schema   int       `json:"schema"`
	Version  string    `json:"gridwatch_version"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	// Resumed lists when an unfinished run was continued.
	Resumed []time.Time `json:"resumed,omitempty"`

	Target      Target             `json:"target"`
	Server      Server             `json:"server"`
	Suite       string             `json:"suite"`
	Repeat      int                `json:"repeat"`
	Calibration prompt.Calibration `json:"calibration"`
	Tests       []*Test            `json:"tests"`
	Warnings    []string           `json:"warnings,omitempty"`
	GPU         *GPU               `json:"gpu,omitempty"`
}

// GPU is what was sampled from the graphics card during the run.
type GPU struct {
	Source      string     `json:"source"` // "local" or an SSH address
	Name        string     `json:"name"`
	VRAMTotalMB float64    `json:"vram_total_mb,omitempty"`
	Timeline    []GPUPoint `json:"timeline"`
}

// GPUPoint is one reading. Zero means unknown.
type GPUPoint struct {
	T         float64 `json:"t"` // seconds since the run started
	PowerW    float64 `json:"w,omitempty"`
	TempC     float64 `json:"c,omitempty"`
	CoreMHz   float64 `json:"core_mhz,omitempty"`
	MemMHz    float64 `json:"mem_mhz,omitempty"`
	UtilPct   float64 `json:"util,omitempty"`
	VRAMMB    float64 `json:"vram_mb,omitempty"`
	Throttled bool    `json:"throttled,omitempty"`
}

// Target identifies what was measured. It never holds credentials.
type Target struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Model string `json:"requested_model,omitempty"`
	Class string `json:"gridcore_class,omitempty"`
	TLS   string `json:"tls"`
	Notes string `json:"notes,omitempty"`
}

// Server is what the server told about itself.
type Server struct {
	Models      []string      `json:"models,omitempty"`
	ServedModel string        `json:"served_model,omitempty"`
	Props       *client.Props `json:"props,omitempty"`
	Context     int           `json:"context,omitempty"`
}

// Test is one test of the suite.
type Test struct {
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Points []*Point `json:"points"`
	Note   string   `json:"note,omitempty"`
	// Done: ran to its end (or was skipped on purpose). A resumed run measures
	// the others again.
	Done bool `json:"done,omitempty"`
}

// Point is one setting of a test, for example a prompt length.
type Point struct {
	Label   string   `json:"label"`
	Value   int      `json:"value"`
	Samples []Sample `json:"samples,omitempty"`
	Skipped string   `json:"skipped,omitempty"`
	Error   string   `json:"error,omitempty"`

	TTFT          stats.Summary `json:"ttft_ms"`
	PrefillTPS    stats.Summary `json:"prefill_tps"`
	DecodeTPS     stats.Summary `json:"decode_tps"`
	ServerPrefill stats.Summary `json:"server_prefill_tps"`
	ServerDecode  stats.Summary `json:"server_decode_tps"`
	AggregateTPS  stats.Summary `json:"aggregate_tps"`
	PromptTokens  stats.Summary `json:"prompt_tokens"`
	// Median over all samples: zero cached tokens is a result, not a gap.
	CachedTokens float64 `json:"cached_tokens_median"`
	// Speculative decoding, summed over the samples.
	DraftN        int `json:"draft_n,omitempty"`
	DraftAccepted int `json:"draft_accepted,omitempty"`

	ToolCall   stats.Summary `json:"tool_call_ms"`
	ValidTools int           `json:"valid_tool_samples,omitempty"`
	ColdTTFT   stats.Summary `json:"cold_ttft_ms"`
	AnswerTPS  stats.Summary `json:"answer_tps"`
	Total      stats.Summary `json:"total_ms"`
	Generated  stats.Summary `json:"completion_tokens"`
	PowerW     stats.Summary `json:"power_w"`
	TempC      stats.Summary `json:"temp_max_c"`
	CoreMHz    stats.Summary `json:"core_mhz"`
	PerWatt    stats.Summary `json:"tokens_per_joule"` // generation t/s per watt
}

// Sample is one repetition. Zero means "not measured".
type Sample struct {
	Started time.Time `json:"started,omitzero"` // when the request was sent

	// GPU during the request; zero without enough readings.
	PowerW       float64 `json:"power_w,omitempty"`        // mean over the request
	DecodePowerW float64 `json:"decode_power_w,omitempty"` // mean from the first token on
	TempMaxC     float64 `json:"temp_max_c,omitempty"`
	CoreMHz      float64 `json:"core_mhz,omitempty"`

	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	CachedTokens     int     `json:"cached_tokens,omitempty"`
	TTFTms           float64 `json:"ttft_ms"`
	FirstContentMs   float64 `json:"first_content_ms,omitempty"`
	TotalMs          float64 `json:"total_ms"`

	PrefillTPS       float64 `json:"prefill_tps,omitempty"`
	DecodeTPS        float64 `json:"decode_tps,omitempty"`
	ServerPrefillTPS float64 `json:"server_prefill_tps,omitempty"`
	ServerDecodeTPS  float64 `json:"server_decode_tps,omitempty"`
	AggregateTPS     float64 `json:"aggregate_tps,omitempty"`
	AnswerTPS        float64 `json:"answer_tps,omitempty"` // content only; estimated after reasoning
	DraftN           int     `json:"draft_n,omitempty"`
	DraftAccepted    int     `json:"draft_accepted,omitempty"`
	ToolCalls        int     `json:"tool_calls,omitempty"`
	ToolCallMs       float64 `json:"tool_call_ms,omitempty"` // until the arguments were complete
	ToolsValid       bool    `json:"tools_valid,omitempty"`
	ColdTTFTms       float64 `json:"cold_ttft_ms,omitempty"` // of the same dialogue, before others ran

	GapP50ms float64 `json:"gap_p50_ms,omitempty"`
	GapP90ms float64 `json:"gap_p90_ms,omitempty"`
	GapMaxms float64 `json:"gap_max_ms,omitempty"`
	Stalls   int     `json:"stalls,omitempty"` // gaps over 250 ms

	Flags []string `json:"flags,omitempty"`
}

// Summarise recomputes the point's aggregates from its samples.
func (p *Point) Summarise() {
	of := func(get func(Sample) float64) stats.Summary {
		v := make([]float64, len(p.Samples))
		for i, s := range p.Samples {
			v[i] = get(s)
		}
		return stats.Of(v)
	}
	p.TTFT = of(func(s Sample) float64 { return s.TTFTms })
	p.PrefillTPS = of(func(s Sample) float64 { return s.PrefillTPS })
	p.DecodeTPS = of(func(s Sample) float64 { return s.DecodeTPS })
	p.ServerPrefill = of(func(s Sample) float64 { return s.ServerPrefillTPS })
	p.ServerDecode = of(func(s Sample) float64 { return s.ServerDecodeTPS })
	p.AggregateTPS = of(func(s Sample) float64 { return s.AggregateTPS })
	p.PromptTokens = of(func(s Sample) float64 { return float64(s.PromptTokens) })
	cached := make([]float64, len(p.Samples))
	for i, s := range p.Samples {
		cached[i] = float64(s.CachedTokens)
	}
	slices.Sort(cached)
	p.CachedTokens = stats.Quantile(cached, 0.5)
	p.ColdTTFT = of(func(s Sample) float64 { return s.ColdTTFTms })
	p.AnswerTPS = of(func(s Sample) float64 { return s.AnswerTPS })
	p.Total = of(func(s Sample) float64 { return s.TotalMs })
	p.Generated = of(func(s Sample) float64 { return float64(s.CompletionTokens) })
	p.PowerW = of(func(s Sample) float64 { return s.PowerW })
	p.TempC = of(func(s Sample) float64 { return s.TempMaxC })
	p.CoreMHz = of(func(s Sample) float64 { return s.CoreMHz })
	p.PerWatt = of(func(s Sample) float64 {
		if s.DecodePowerW <= 0 {
			return 0
		}
		// Several streams are served by one card: their sum counts.
		return max(s.AggregateTPS, s.DecodeTPS) / s.DecodePowerW
	})
	p.ToolCall = of(func(s Sample) float64 { return s.ToolCallMs })
	p.DraftN, p.DraftAccepted, p.ValidTools = 0, 0, 0
	for _, s := range p.Samples {
		if s.ToolsValid {
			p.ValidTools++
		}
		p.DraftN += s.DraftN
		p.DraftAccepted += s.DraftAccepted
	}
}

// Accepted is the share of drafted tokens that were kept, or "–" when the
// server reported no drafts.
func (p *Point) Accepted() string {
	if p.DraftN == 0 {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(p.DraftAccepted)/float64(p.DraftN))
}

// Unfinished is how many of total tests a resumed run would still measure.
func (r *Run) Unfinished(total int) int {
	for _, t := range r.Tests {
		if t.Done {
			total--
		}
	}
	return max(0, total)
}

// Flags lists the distinct flags of the point's samples.
func (p *Point) Flags() []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range p.Samples {
		for _, f := range s.Flags {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// Save writes the run as JSON, replacing path atomically.
func (r *Run) Save(path string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Load reads a run saved by Save.
func Load(path string) (*Run, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r := &Run{}
	if err := json.Unmarshal(b, r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if r.Schema != Schema {
		return nil, fmt.Errorf("%s: schema %d, this build reads %d", path, r.Schema, Schema)
	}
	return r, nil
}

// Num formats a measurement, or "–" when there is none.
func Num(v float64) string {
	switch {
	case v <= 0:
		return "–"
	case v < 100:
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

// WriteText prints the run as plain tables: medians, client side unless marked.
func (r *Run) WriteText(w io.Writer) {
	fmt.Fprintf(w, "%s  %s  model %s  suite %s ×%d\n", r.Target.Name, r.Target.URL, r.ModelName(), r.Suite, r.Repeat)
	if g := r.GPU; g != nil {
		fmt.Fprintf(w, "GPU  %s  (%s)\n", g.Name, g.Source)
	}
	for _, t := range r.Tests {
		fmt.Fprintf(w, "\n%s\n", t.Title)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		switch t.ID {
		case "cache":
			fmt.Fprintln(tw, "point\tprompt\tcached\tTTFT ms\tof turn 1\t")
		case "replay":
			fmt.Fprintln(tw, "step\tprompt\tcached\tTTFT ms\tgenerated\ttotal ms\t")
		case "slots":
			fmt.Fprintln(tw, "other dialogues\tprompt\tcached\tTTFT ms\tof cold\t")
		case "contention":
			fmt.Fprintln(tw, "background\tTTFT ms\t× alone\tdecode t/s\t× alone\t")
		case "thermal":
			fmt.Fprintln(tw, "period\tdecode t/s\tsrv decode\t× first\t")
		case "vision":
			fmt.Fprintln(tw, "image\tprompt\tpicture tokens\tTTFT ms\tover text ms\t")
		case "tools":
			fmt.Fprintln(tw, "system prompt\tprompt\tcached\tTTFT ms\tcall ready ms\tvalid calls\t")
		case "spec":
			fmt.Fprintln(tw, "output\tanswer t/s\tall t/s\tsrv all\tdrafted\taccepted\t× prose\t")
		default:
			fmt.Fprintln(tw, "point\tTTFT ms\tprefill t/s\tdecode t/s\tsrv prefill\tsrv decode\ttotal t/s\t")
		}
		var notes []string
		for _, p := range t.Points {
			if p.Skipped != "" || p.Error != "" {
				notes = append(notes, fmt.Sprintf("  %s: %s%s", p.Label, p.Skipped, p.Error))
			}
			if len(p.Samples) == 0 {
				continue
			}
			switch t.ID {
			case "cache":
				fmt.Fprintf(tw, "%s\t%.0f\t%.0f\t%s\t%s\t\n", p.Label, p.PromptTokens.Median, p.CachedTokens,
					Num(p.TTFT.Median), t.ofFirst(p))
			case "replay":
				fmt.Fprintf(tw, "%s\t%.0f\t%.0f\t%s\t%.0f\t%s\t\n", p.Label, p.PromptTokens.Median, p.CachedTokens,
					Num(p.TTFT.Median), p.Generated.Median, Num(p.Total.Median))
			case "slots":
				fmt.Fprintf(tw, "%s\t%.0f\t%.0f\t%s\t%s\t\n", p.Label, p.PromptTokens.Median, p.CachedTokens,
					Num(p.TTFT.Median), percent(p.TTFT.Median, p.ColdTTFT.Median))
			case "contention":
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t\n", p.Label, Num(p.TTFT.Median), t.timesFirstTTFT(p),
					Num(p.DecodeTPS.Median), t.timesFirst(p))
			case "thermal":
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t\n", p.Label, Num(p.DecodeTPS.Median), Num(p.ServerDecode.Median), t.timesFirst(p))
			case "vision":
				fmt.Fprintf(tw, "%s\t%.0f\t%s\t%s\t%s\t\n", p.Label, p.PromptTokens.Median,
					Num(t.OverFirst(p, func(q *Point) float64 { return q.PromptTokens.Median })), Num(p.TTFT.Median),
					Num(t.OverFirst(p, func(q *Point) float64 { return q.TTFT.Median })))
			case "tools":
				fmt.Fprintf(tw, "%s\t%.0f\t%.0f\t%s\t%s\t%d/%d\t\n", p.Label, p.PromptTokens.Median, p.CachedTokens,
					Num(p.TTFT.Median), Num(p.ToolCall.Median), p.ValidTools, len(p.Samples))
			case "spec":
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t\n", p.Label, Num(p.AnswerTPS.Median), Num(p.DecodeTPS.Median),
					Num(p.ServerDecode.Median), p.DraftN, p.Accepted(), t.answerTimesFirst(p))
			default:
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", p.Label, Num(p.TTFT.Median), Num(p.PrefillTPS.Median),
					Num(p.DecodeTPS.Median), Num(p.ServerPrefill.Median), Num(p.ServerDecode.Median), Num(p.AggregateTPS.Median))
			}
			if f := p.Flags(); len(f) > 0 {
				notes = append(notes, fmt.Sprintf("  %s: %s", p.Label, strings.Join(f, "; ")))
			}
		}
		tw.Flush()
		if total := t.SessionMs(); t.ID == "replay" && total > 0 {
			notes = append(notes, fmt.Sprintf("  whole session: %.1f s of requests", total/1000))
		}
		if t.Note != "" {
			notes = append(notes, "  "+t.Note)
		}
		for _, n := range notes {
			fmt.Fprintln(w, n)
		}
		t.writeGPU(w)
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, s := range r.Warnings {
			fmt.Fprintln(w, "  "+s)
		}
	}
}

func percent(v, of float64) string {
	if v <= 0 || of <= 0 {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", 100*v/of)
}

// timesFirstTTFT is p's time to first token relative to the first point's.
func (t *Test) timesFirstTTFT(p *Point) string {
	first := t.Points[0].TTFT.Median
	if first <= 0 || p.TTFT.Median <= 0 {
		return "–"
	}
	return fmt.Sprintf("%.2f", p.TTFT.Median/first)
}

// ofFirst is p's time to first token as a share of the first point's.
func (t *Test) ofFirst(p *Point) string {
	return percent(p.TTFT.Median, t.Points[0].TTFT.Median)
}

// timesFirst is p's decode rate relative to the first point's.
func (t *Test) timesFirst(p *Point) string {
	first := t.Points[0].DecodeTPS.Median
	if first <= 0 || p.DecodeTPS.Median <= 0 {
		return "–"
	}
	return fmt.Sprintf("%.2f", p.DecodeTPS.Median/first)
}

// OverFirst is how much more of something p has than the first point, or zero.
func (t *Test) OverFirst(p *Point, get func(*Point) float64) float64 {
	if len(t.Points) == 0 || get(t.Points[0]) <= 0 {
		return 0
	}
	return max(0, get(p)-get(t.Points[0]))
}

// answerTimesFirst is p's answer speed relative to the first point's.
func (t *Test) answerTimesFirst(p *Point) string {
	first := t.Points[0].AnswerTPS.Median
	if first <= 0 || p.AnswerTPS.Median <= 0 {
		return "–"
	}
	return fmt.Sprintf("%.2f", p.AnswerTPS.Median/first)
}

// SessionMs adds up the requests of a test whose points follow each other, or
// returns zero if one is missing.
func (t *Test) SessionMs() float64 {
	sum := 0.0
	for _, p := range t.Points {
		if p.Total.Median <= 0 {
			return 0
		}
		sum += p.Total.Median
	}
	return sum
}

// writeGPU adds the card's side of a test, when it was sampled.
func (t *Test) writeGPU(w io.Writer) {
	if !slices.ContainsFunc(t.Points, func(p *Point) bool { return p.PowerW.N+p.TempC.N > 0 }) {
		return
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "GPU\tW\tmax °C\tcore MHz\tt/s per W\t")
	for _, p := range t.Points {
		if len(p.Samples) == 0 {
			continue
		}
		perWatt := "–"
		if v := p.PerWatt.Median; v > 0 {
			perWatt = fmt.Sprintf("%.2f", v)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t\n", p.Label, Num(p.PowerW.Median), Num(p.TempC.Max), Num(p.CoreMHz.Median), perWatt)
	}
	tw.Flush()
}

// ModelName is the best name known for the measured model.
func (r *Run) ModelName() string {
	switch {
	case r.Server.Props != nil && r.Server.Props.Model != "":
		return r.Server.Props.Model
	case r.Server.ServedModel != "":
		return r.Server.ServedModel
	case r.Target.Model != "":
		return r.Target.Model
	}
	return "unknown"
}
