// Package suite contains the tests. A test is a list of points; each point is
// measured Repeat times.
package suite

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
	"github.com/w512/gridwatch/internal/stats"
)

// EventKind says what an Event reports.
type EventKind int

// Event kinds.
const (
	TestStarted EventKind = iota
	SampleStarted
	Progress // may be dropped when the consumer is slow
	SampleDone
	PointDone
	TestDone
	Message
)

// Event is a step of a running suite.
type Event struct {
	Kind  EventKind
	Test  string
	Point string
	Rep   int // from 1
	Reps  int

	Tokens  int           // Progress: text chunks received so far
	Streams int           // Progress: streams the chunks belong to
	TPS     float64       // Progress: approximate chunk rate
	Elapsed time.Duration // Progress: since the request was sent

	Sample *report.Sample
	Result *report.Point // PointDone: a copy
	Text   string
}

// Env is what a test runs against.
type Env struct {
	Client      *client.Client
	Calibration prompt.Calibration
	Context     int // tokens per request; 0 if unknown
	Repeat      int
	Pause       time.Duration // between requests
	Timeout     time.Duration // per request

	Emit    func(Event)
	Wait    func(context.Context) error // blocks while the run is paused
	Changed func()                      // the report has new data
}

// Test is one entry of the suite.
type Test struct {
	ID     string
	Title  string
	Points []int
	Weight func(value int) float64 // relative cost of one sample, for the ETA
	once   bool                    // repeating would take too long
	run    func(ctx context.Context, e *Env, out *report.Test, points []int)
}

// Reps is how often the test measures a point when the run asks for n.
func (t Test) Reps(n int) int {
	if t.once {
		return 1
	}
	return n
}

// Run warms the server up and measures every point.
func (t Test) Run(ctx context.Context, e *Env, out *report.Test) {
	own := *e
	own.Repeat = t.Reps(e.Repeat)
	e = &own
	e.Emit(Event{Kind: TestStarted, Test: t.ID})
	// The warmup is not recorded; it loads weights and opens the connection.
	if _, err := e.chat(ctx, client.Request{User: prompt.Build(e.Calibration, 0, rand.Uint64(), 0, "Say hello."), MaxTokens: 8}, nil); err != nil && ctx.Err() == nil {
		e.Emit(Event{Kind: Message, Test: t.ID, Text: "warmup failed: " + err.Error()})
	}
	t.run(ctx, e, out, t.Points)
	e.Emit(Event{Kind: TestDone, Test: t.ID})
}

func (e *Env) chat(ctx context.Context, r client.Request, p client.Progress) (*client.Result, error) {
	if e.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.Timeout)
		defer cancel()
	}
	return e.Client.Chat(ctx, r, p)
}

// progress returns a callback that reports a stream a few times a second.
func (e *Env) progress(test, point string, rep int) client.Progress {
	var first, last time.Duration
	return func(n int, at time.Duration) {
		if n == 1 {
			first = at
		}
		if at-last < 150*time.Millisecond && n != 1 {
			return
		}
		last = at
		tps := 0.0
		if at > first {
			tps = float64(n-1) / (at - first).Seconds()
		}
		e.Emit(Event{Kind: Progress, Test: test, Point: point, Rep: rep, Reps: e.Repeat, Tokens: n, Streams: 1, TPS: tps, Elapsed: at})
	}
}

const flagCached = "prompt partly served from cache"

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Measure turns one completion into a sample. maxTokens is what was asked for;
// short answers are flagged when expectFull is set.
func Measure(res *client.Result, maxTokens int, expectFull bool) report.Sample {
	s := report.Sample{Started: res.Start, TTFTms: ms(res.FirstToken), FirstContentMs: ms(res.FirstContent), TotalMs: ms(res.Total)}
	if res.Usage != nil {
		s.PromptTokens, s.CompletionTokens, s.CachedTokens = res.Usage.PromptTokens, res.Usage.CompletionTokens, res.Usage.CachedTokens
	} else {
		s.CompletionTokens = len(res.TokenTimes)
		s.Flags = append(s.Flags, "no usage from server: token counts are estimates")
	}
	if t := res.Timings; t != nil {
		s.ServerPrefillTPS, s.ServerDecodeTPS = t.PromptPerSecond, t.PredictedPerSecond
		s.DraftN, s.DraftAccepted = t.DraftN, t.DraftAccepted
		s.CachedTokens = max(s.CachedTokens, t.CacheN)
	}
	if fresh := s.PromptTokens - s.CachedTokens; fresh > 0 && res.FirstToken > 0 {
		s.PrefillTPS = float64(fresh) / res.FirstToken.Seconds()
	}
	// Tokens come from usage, not from chunks: speculative decoding puts
	// several tokens into one chunk.
	if span := res.LastToken - res.FirstToken; s.CompletionTokens > 1 && len(res.TokenTimes) > 1 && span > 0 {
		s.DecodeTPS = float64(s.CompletionTokens-1) / span.Seconds()
	}
	if len(res.TokenTimes) > 1 {
		gaps := make([]float64, len(res.TokenTimes)-1)
		for i := range gaps {
			gaps[i] = ms(res.TokenTimes[i+1] - res.TokenTimes[i])
			if gaps[i] > 250 {
				s.Stalls++
			}
		}
		slices.Sort(gaps)
		s.GapP50ms, s.GapP90ms, s.GapMaxms = stats.Quantile(gaps, 0.5), stats.Quantile(gaps, 0.9), gaps[len(gaps)-1]
	}
	if res.FirstToken == 0 {
		s.Flags = append(s.Flags, "no text in the response")
	}
	if s.PromptTokens > 200 && s.CachedTokens > s.PromptTokens/10 {
		s.Flags = append(s.Flags, flagCached)
	}
	if expectFull && s.CompletionTokens < maxTokens*9/10 {
		s.Flags = append(s.Flags, "short answer")
	}
	return s
}

// unsupported ends a test: the server cannot do what this and later points ask.
type unsupported string

func (u unsupported) Error() string { return string(u) }

// points drives the common loop: for every point, Repeat samples.
func (e *Env) points(ctx context.Context, out *report.Test, values []int, label func(int) string,
	fits func(int) bool, sample func(ctx context.Context, value, rep int, label string) (report.Sample, error)) {
	failures := 0
	for i, v := range values {
		if ctx.Err() != nil {
			return
		}
		p := &report.Point{Label: label(v), Value: v}
		out.Points = append(out.Points, p)
		if !fits(v) {
			p.Skipped = fmt.Sprintf("does not fit the %d token context", e.Context)
		}
		for rep := 1; rep <= e.Repeat && p.Skipped == ""; rep++ {
			if e.Wait(ctx) != nil {
				return
			}
			e.Emit(Event{Kind: SampleStarted, Test: out.ID, Point: p.Label, Rep: rep, Reps: e.Repeat})
			s, err := sample(ctx, v, rep, p.Label)
			if ctx.Err() != nil {
				break // skipped or interrupted: keep what we have
			}
			var no unsupported
			if client.IsContextOverflow(err) || errors.As(err, &no) {
				p.Skipped = "server refused the prompt as too long"
				if no != "" {
					p.Skipped = string(no)
				}
				// Larger points would be refused too.
				for _, rest := range values[i+1:] {
					out.Points = append(out.Points, &report.Point{Label: label(rest), Value: rest, Skipped: p.Skipped})
				}
				e.Emit(Event{Kind: PointDone, Test: out.ID, Point: p.Label, Result: clone(p)})
				e.Changed()
				return
			}
			if err != nil {
				p.Error = err.Error()
				if errors.Is(err, context.DeadlineExceeded) || strings.Contains(p.Error, "deadline exceeded") {
					p.Error = "request timed out"
				}
				e.Emit(Event{Kind: Message, Test: out.ID, Text: p.Label + ": " + p.Error})
				break
			}
			p.Samples = append(p.Samples, s)
			p.Summarise()
			e.Emit(Event{Kind: SampleDone, Test: out.ID, Point: p.Label, Rep: rep, Reps: e.Repeat, Sample: &s})
			e.Changed()
			sleep(ctx, e.Pause)
		}
		if ctx.Err() != nil && len(p.Samples) == 0 {
			p.Skipped = "stopped before it was measured"
		}
		e.Emit(Event{Kind: PointDone, Test: out.ID, Point: p.Label, Result: clone(p)})
		e.Changed()
		if p.Error != "" {
			if failures++; failures == 2 {
				out.Note = "stopped after two failed points"
				return
			}
		} else {
			failures = 0
		}
	}
}

// sequences drives tests in which a repetition goes through all points in
// order, each depending on the ones before: the first failure ends the test.
// A point is reported as done during the last repetition.
func (e *Env) sequences(ctx context.Context, out *report.Test, values []int, label func(int) string, fits bool,
	step func(ctx context.Context, i, rep int, label string) (report.Sample, error)) {
	for _, v := range values {
		out.Points = append(out.Points, &report.Point{Label: label(v), Value: v})
	}
	reported := make([]bool, len(values))
	done := func(i int) {
		reported[i] = true
		e.Emit(Event{Kind: PointDone, Test: out.ID, Point: out.Points[i].Label, Result: clone(out.Points[i])})
		e.Changed()
	}
	// stop closes the points that are still open when the test ends early.
	stop := func(reason string) {
		for i, p := range out.Points {
			if len(p.Samples) == 0 && p.Error == "" {
				p.Skipped = reason
			}
			if !reported[i] {
				done(i)
			}
		}
	}
	if !fits {
		stop(fmt.Sprintf("does not fit the %d token context", e.Context))
		return
	}
	for rep := 1; rep <= e.Repeat; rep++ {
		for i, p := range out.Points {
			if e.Wait(ctx) != nil {
				stop("stopped before it was measured")
				return
			}
			e.Emit(Event{Kind: SampleStarted, Test: out.ID, Point: p.Label, Rep: rep, Reps: e.Repeat})
			s, err := step(ctx, i, rep, p.Label)
			switch {
			case ctx.Err() != nil:
				stop("stopped before it was measured")
				return
			case client.IsContextOverflow(err):
				stop("server refused the prompt as too long")
				return
			case err != nil:
				p.Error = err.Error()
				e.Emit(Event{Kind: Message, Test: out.ID, Text: p.Label + ": " + p.Error})
				stop("an earlier step failed")
				return
			}
			p.Samples = append(p.Samples, s)
			p.Summarise()
			e.Emit(Event{Kind: SampleDone, Test: out.ID, Point: p.Label, Rep: rep, Reps: e.Repeat, Sample: &s})
			e.Changed()
			if rep == e.Repeat {
				done(i)
			}
			sleep(ctx, e.Pause)
		}
	}
}

func clone(p *report.Point) *report.Point {
	c := *p
	c.Samples = slices.Clone(p.Samples)
	return &c
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func tokensLabel(n int) string {
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%dK", n/1024)
	}
	return fmt.Sprint(n)
}
