// Package report holds the result of a run. The JSON form is the source of
// truth: every other presentation is made from it.
package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// OverFirst is how much more of something p has than the first point, or zero.
func (t *Test) OverFirst(p *Point, get func(*Point) float64) float64 {
	if len(t.Points) == 0 || get(t.Points[0]) <= 0 {
		return 0
	}
	return max(0, get(p)-get(t.Points[0]))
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
