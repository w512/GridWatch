package suite

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
	"github.com/w512/gridwatch/internal/stats"
)

const (
	prefillAnswer = 16
	longAnswer    = 512
	k             = 1024

	// Generating a token costs roughly this many prompt tokens.
	decodeCost = 20
)

// seed picks a prompt body that is the same for a given point and repetition on
// every machine.
func seed(test string, value, rep int) uint64 {
	h := uint64(1469598103934665603)
	for _, b := range []byte(fmt.Sprintf("%s/%d/%d", test, value, rep)) {
		h = (h ^ uint64(b)) * 1099511628211
	}
	return h
}

func (e *Env) fits(promptTokens, answer int) bool {
	// Calibrated prompts land within a few percent of the target.
	return e.Context == 0 || promptTokens+promptTokens/32+answer <= e.Context
}

// Prefill measures time to first token over the prompt length.
func Prefill(lengths []int) Test {
	return Test{
		ID: "prefill", Title: "Prefill by prompt length", Points: lengths,
		Weight: func(n int) float64 { return float64(n + decodeCost*prefillAnswer) },
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			e.points(ctx, out, points, tokensLabel,
				func(n int) bool { return e.fits(n, prefillAnswer) },
				func(ctx context.Context, n, rep int, label string) (report.Sample, error) {
					res, err := e.chat(ctx, client.Request{
						User:      prompt.Build(e.Calibration, n, rand.Uint64(), seed("prefill", n, rep), prompt.ShortAnswer),
						MaxTokens: prefillAnswer,
					}, e.progress(out.ID, label, rep))
					if err != nil {
						return report.Sample{}, err
					}
					s := Measure(res, prefillAnswer, false)
					s.DecodeTPS, s.ServerDecodeTPS = 0, 0 // too few tokens to mean anything
					return s, nil
				})
		},
	}
}

// Decode measures generation speed with the context filled to a depth.
func Decode(depths []int) Test {
	return Test{
		ID: "decode", Title: "Generation by context depth", Points: depths,
		Weight: func(n int) float64 { return float64(n + decodeCost*longAnswer) },
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			e.points(ctx, out, points, tokensLabel,
				func(n int) bool { return e.fits(n, longAnswer) },
				func(ctx context.Context, n, rep int, label string) (report.Sample, error) {
					one := func(attempt int) (report.Sample, error) {
						res, err := e.chat(ctx, client.Request{
							User:      prompt.Build(e.Calibration, n, rand.Uint64(), seed("decode", n, rep+100*attempt), prompt.LongAnswer),
							MaxTokens: longAnswer,
						}, e.progress(out.ID, label, rep))
						if err != nil {
							return report.Sample{}, err
						}
						return Measure(res, longAnswer, true), nil
					}
					s, err := one(0)
					if err == nil && slices.Contains(s.Flags, "short answer") {
						s, err = one(1)
					}
					return s, err
				})
		},
	}
}

// Concurrency measures several streams at once.
func Concurrency(streams []int) Test {
	return Test{
		ID: "concurrency", Title: "Parallel requests", Points: streams,
		Weight: func(n int) float64 { return float64(decodeCost * longAnswer * (n + 1) / 2) },
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			e.points(ctx, out, points,
				func(n int) string { return fmt.Sprintf("%d×", n) },
				func(int) bool { return e.fits(0, longAnswer) },
				func(ctx context.Context, n, rep int, label string) (report.Sample, error) {
					return e.parallel(ctx, out.ID, label, n, rep)
				})
		},
	}
}

func (e *Env) parallel(ctx context.Context, test, label string, n, rep int) (report.Sample, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex
		chunks   = make([]int, n)
		results  = make([]*client.Result, n)
		firstErr error
		wg       sync.WaitGroup
		start    = time.Now()
		reported time.Time
		firstAt  time.Time
	)
	for i := range n {
		user := prompt.Build(e.Calibration, 0, rand.Uint64(), 0, prompt.LongAnswer)
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := e.chat(ctx, client.Request{User: user, MaxTokens: longAnswer}, func(c int, _ time.Duration) {
				mu.Lock()
				defer mu.Unlock()
				chunks[i] = c
				now := time.Now()
				if firstAt.IsZero() {
					firstAt = now
				}
				if now.Sub(reported) < 150*time.Millisecond {
					return
				}
				reported = now
				total := 0
				for _, v := range chunks {
					total += v
				}
				tps := 0.0
				if d := now.Sub(firstAt); d > 0 {
					tps = float64(total) / d.Seconds()
				}
				e.Emit(Event{Kind: Progress, Test: test, Point: label, Rep: rep, Reps: e.Repeat, Tokens: total, Streams: n, TPS: tps, Elapsed: now.Sub(start)})
			})
			mu.Lock()
			defer mu.Unlock()
			results[i] = res
			if err != nil && firstErr == nil {
				firstErr = err
				cancel()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return report.Sample{}, firstErr
	}
	return combine(results), nil
}

// combine summarises parallel streams that were started together: per-stream
// values are medians, the aggregate rate covers first token to last token.
func combine(results []*client.Result) report.Sample {
	var s report.Sample
	var ttft, decode, serverDecode []float64
	flags := map[string]bool{}
	var first, last time.Duration
	for i, res := range results {
		m := Measure(res, longAnswer, true)
		if i == 0 || res.Start.Before(s.Started) {
			s.Started = res.Start
		}
		s.PromptTokens += m.PromptTokens
		s.CompletionTokens += m.CompletionTokens
		s.DraftN += m.DraftN
		s.DraftAccepted += m.DraftAccepted
		s.Stalls += m.Stalls
		s.TotalMs = max(s.TotalMs, m.TotalMs)
		s.GapMaxms = max(s.GapMaxms, m.GapMaxms)
		ttft = append(ttft, m.TTFTms)
		decode = append(decode, m.DecodeTPS)
		serverDecode = append(serverDecode, m.ServerDecodeTPS)
		for _, f := range m.Flags {
			flags[f] = true
		}
		if i == 0 || res.FirstToken < first {
			first = res.FirstToken
		}
		last = max(last, res.LastToken)
	}
	s.TTFTms, s.DecodeTPS = stats.Of(ttft).Median, stats.Of(decode).Median
	s.ServerDecodeTPS = stats.Of(serverDecode).Median
	if span := last - first; span > 0 {
		s.AggregateTPS = float64(s.CompletionTokens) / span.Seconds()
	}
	if t := stats.Of(ttft); len(results) > 1 && t.Max > 3*t.Min+1000 {
		flags["a stream waited in the queue"] = true
	}
	for f := range flags {
		s.Flags = append(s.Flags, f)
	}
	slices.Sort(s.Flags)
	return s
}

func standard() []Test {
	return []Test{
		Prefill([]int{k, 4 * k, 8 * k, 16 * k, 32 * k, 64 * k, 128 * k}),
		Decode([]int{0, 8 * k, 32 * k, 64 * k}),
		Spec(),
		Cache(20*k, 5),
		Vision([]int{0, 512, 1024, 2048}),
		Tools(10 * k),
		Concurrency([]int{1, 2, 3, 4}),
	}
}

// Presets of the suite.
var presets = map[string]func() []Test{
	"quick": func() []Test {
		return []Test{Prefill([]int{k, 4 * k, 8 * k, 16 * k}), Decode([]int{0, 8 * k, 32 * k}), Concurrency([]int{1, 2})}
	},
	"standard": standard,
	"full": func() []Test {
		return append(standard(),
			Replay(),
			Slots(16*k, []int{0, 1, 2, 3}),
			Contention(),
			Idle([]int{60, 360, 900}),
			Thermal(time.Minute, 10), // last: it leaves the GPU hot
		)
	},
}

// Extends checks that the larger suite starts with every test of the smaller
// one, with the same points, so that a run of the smaller can be continued.
func Extends(larger, smaller string) error {
	l, err := Select(larger)
	if err != nil {
		return err
	}
	s, err := Select(smaller)
	if err != nil {
		return err
	}
	same := func(a, b Test) bool { return a.ID == b.ID && slices.Equal(a.Points, b.Points) }
	if len(s) > len(l) || !slices.EqualFunc(s, l[:len(s)], same) {
		return fmt.Errorf("suite %q does not start with the tests of %q: a run cannot be continued with it", larger, smaller)
	}
	return nil
}

// Select resolves a preset name or a comma-separated list of test ids (taken
// from the full preset).
func Select(spec string) ([]Test, error) {
	if p, ok := presets[spec]; ok {
		return p(), nil
	}
	all := presets["full"]()
	var out []Test
	for _, id := range strings.Split(spec, ",") {
		i := slices.IndexFunc(all, func(t Test) bool { return t.ID == strings.TrimSpace(id) })
		if i < 0 {
			ids := make([]string, len(all))
			for j, t := range all {
				ids[j] = t.ID
			}
			return nil, fmt.Errorf("unknown suite or test %q (suites: quick, standard, full; tests: %s)", id, strings.Join(ids, ", "))
		}
		out = append(out, all[i])
	}
	return out, nil
}
