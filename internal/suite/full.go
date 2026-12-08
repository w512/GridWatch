package suite

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
)

// Slots comes back to a dialogue after others have used the server, to see
// when it loses its cache. A point is the number of dialogues in between.
func Slots(tokens int, others []int) Test {
	return Test{
		ID: "slots", Title: fmt.Sprintf("Return to a dialogue, %s prompts", tokensLabel(tokens)), Points: others,
		Weight: func(n int) float64 { return float64((n+1)*tokens + decodeCost*cacheAnswer*(n+2)) },
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			e.points(ctx, out, points,
				func(n int) string { return fmt.Sprintf("%d", n) },
				func(int) bool { return e.fits(tokens+2*(cacheAnswer+cacheTurnTokens), 0) },
				func(ctx context.Context, n, rep int, label string) (report.Sample, error) {
					open := func(dialogue int) (string, *client.Result, error) {
						user := prompt.Build(e.Calibration, tokens, rand.Uint64(), seed("slots", dialogue, rep), prompt.ShortAnswer)
						res, err := e.chat(ctx, client.Request{User: user, MaxTokens: cacheAnswer}, e.progress(out.ID, label, rep))
						return user, res, err
					}
					first, cold, err := open(0)
					if err != nil {
						return report.Sample{}, err
					}
					for i := range n {
						if _, _, err := open(i + 1); err != nil {
							return report.Sample{}, err
						}
					}
					res, err := e.chat(ctx, client.Request{
						History: []client.Message{{Role: "user", Content: first}, {Role: "assistant", Content: cold.Content}},
						User:    followUps[0], MaxTokens: cacheAnswer,
					}, e.progress(out.ID, label, rep))
					if err != nil {
						return report.Sample{}, err
					}
					s := Measure(res, cacheAnswer, false)
					s.DecodeTPS, s.ServerDecodeTPS = 0, 0
					s.ColdTTFTms = ms(cold.FirstToken)
					coldPrompt := 0
					if cold.Usage != nil {
						coldPrompt = cold.Usage.PromptTokens
					}
					judgeReuse(&s, coldPrompt, s.ColdTTFTms, "the dialogue was read again")
					return s, nil
				})
		},
	}
}

const (
	contentionAnswer = 128
	backgroundAnswer = 2048
	// How long to wait for background streams that may be queued.
	backgroundStart = 15 * time.Second
)

var contentionSetups = []struct {
	label, class string
	streams      int
}{
	{label: "none"},
	{"1 batch", "batch", 1},
	{"2 batch", "batch", 2},
	{"2 same", "interactive", 2},
}

// Contention measures a short request while long ones keep the server busy.
func Contention() Test {
	values := make([]int, len(contentionSetups))
	for i := range values {
		values[i] = i
	}
	return Test{
		ID: "contention", Title: "A short request against background load", Points: values,
		Weight: func(i int) float64 {
			return float64(decodeCost * contentionAnswer * (contentionSetups[i].streams + 2))
		},
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			e.points(ctx, out, points,
				func(i int) string { return contentionSetups[i].label },
				func(int) bool { return e.fits(k, contentionAnswer) },
				func(ctx context.Context, i, rep int, label string) (report.Sample, error) {
					setup := contentionSetups[i]
					running, stop := e.background(ctx, setup.streams, setup.class)
					res, err := e.chat(ctx, client.Request{
						User:  prompt.Build(e.Calibration, k, rand.Uint64(), seed("contention", 0, rep), prompt.LongAnswer),
						Class: "interactive", MaxTokens: contentionAnswer,
					}, e.progress(out.ID, label, rep))
					failed := stop()
					if err != nil {
						return report.Sample{}, err
					}
					s := Measure(res, contentionAnswer, true)
					if running < setup.streams {
						s.Flags = append(s.Flags, fmt.Sprintf("only %d of %d background streams were generating", running, setup.streams))
					}
					if failed != nil {
						s.Flags = append(s.Flags, "a background request failed: "+failed.Error())
					}
					return s, nil
				})
		},
	}
}

// background keeps n long requests going. It returns once all of them have
// produced text, or after a while; running is how many had. stop ends them and
// returns the first failure.
func (e *Env) background(ctx context.Context, n int, class string) (running int, stop func() error) {
	ctx, cancel := context.WithCancel(ctx)
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed error
	)
	started := make(chan struct{}, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var once sync.Once
			for ctx.Err() == nil {
				_, err := e.chat(ctx, client.Request{
					User:  prompt.Build(e.Calibration, 0, rand.Uint64(), 0, prompt.LongAnswer),
					Class: class, MaxTokens: backgroundAnswer,
				}, func(int, time.Duration) { once.Do(func() { started <- struct{}{} }) })
				if err != nil && ctx.Err() == nil {
					mu.Lock()
					failed = err
					mu.Unlock()
					return
				}
			}
		}()
	}
	deadline := time.After(backgroundStart)
wait:
	for running < n {
		select {
		case <-started:
			running++
		case <-deadline:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	return running, func() error {
		cancel()
		wg.Wait()
		return failed
	}
}

const idleAnswer = 16

// Idle measures the first request after the server was left alone. A point is
// the pause in seconds.
func Idle(seconds []int) Test {
	return Test{
		ID: "idle", Title: "First request after a pause", Points: seconds, once: true,
		// The pause dwarfs the request; count it as 1000 prompt tokens a second.
		Weight: func(n int) float64 { return float64(1000 * n) },
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			e.points(ctx, out, points,
				func(n int) string { return (time.Duration(n) * time.Second).String() },
				func(int) bool { return e.fits(k, idleAnswer) },
				func(ctx context.Context, n, rep int, label string) (report.Sample, error) {
					ask := func(p client.Progress) (*client.Result, error) {
						return e.chat(ctx, client.Request{
							User:      prompt.Build(e.Calibration, k, rand.Uint64(), seed("idle", 0, rep), prompt.ShortAnswer),
							MaxTokens: idleAnswer,
						}, p)
					}
					if _, err := ask(nil); err != nil {
						return report.Sample{}, err
					}
					e.Emit(Event{Kind: Message, Test: out.ID, Text: "leaving the server alone for " + label})
					sleep(ctx, time.Duration(n)*time.Second)
					if ctx.Err() != nil {
						return report.Sample{}, ctx.Err()
					}
					res, err := ask(e.progress(out.ID, label, rep))
					if err != nil {
						return report.Sample{}, err
					}
					s := Measure(res, idleAnswer, false)
					s.DecodeTPS, s.ServerDecodeTPS = 0, 0
					return s, nil
				})
		},
	}
}

// Thermal generates without a break and reports speed period by period.
func Thermal(period time.Duration, periods int) Test {
	values := make([]int, periods)
	for i := range values {
		values[i] = i + 1
	}
	return Test{
		ID: "thermal", Title: "Sustained generation", Points: values, once: true,
		Weight: func(int) float64 { return 1000 * period.Seconds() },
		run:    func(ctx context.Context, e *Env, out *report.Test, _ []int) { e.sustain(ctx, out, period, values) },
	}
}

func (e *Env) sustain(ctx context.Context, out *report.Test, period time.Duration, values []int) {
	for _, v := range values {
		out.Points = append(out.Points, &report.Point{Label: fmt.Sprintf("min %d", v), Value: v})
	}
	closed := 0
	closeUpTo := func(n int, reason string) {
		for ; closed < n; closed++ {
			p := out.Points[closed]
			if len(p.Samples) == 0 && p.Error == "" {
				p.Skipped = reason
			}
			e.Emit(Event{Kind: PointDone, Test: out.ID, Point: p.Label, Result: clone(p)})
			e.Changed()
		}
	}
	const empty = "no request started in this period"
	start := time.Now()
	failures := 0
	for rep := 1; ; rep++ {
		if e.Wait(ctx) != nil {
			break
		}
		i := int(time.Since(start) / period)
		if i >= len(out.Points) {
			closeUpTo(len(out.Points), empty)
			return
		}
		closeUpTo(i, empty)
		p := out.Points[i]
		e.Emit(Event{Kind: SampleStarted, Test: out.ID, Point: p.Label, Rep: len(p.Samples) + 1})
		res, err := e.chat(ctx, client.Request{
			User:      prompt.Build(e.Calibration, 0, rand.Uint64(), 0, prompt.LongAnswer),
			MaxTokens: longAnswer,
		}, e.progress(out.ID, p.Label, rep))
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			p.Error = err.Error()
			e.Emit(Event{Kind: Message, Test: out.ID, Text: p.Label + ": " + p.Error})
			if failures++; failures == 2 {
				out.Note = "stopped after two failed requests"
				break
			}
			sleep(ctx, e.Pause)
			continue
		}
		failures = 0
		s := Measure(res, longAnswer, true)
		p.Samples = append(p.Samples, s)
		p.Summarise()
		e.Emit(Event{Kind: SampleDone, Test: out.ID, Point: p.Label, Rep: len(p.Samples), Sample: &s})
		e.Changed()
	}
	closeUpTo(len(out.Points), "stopped before it was measured")
}
