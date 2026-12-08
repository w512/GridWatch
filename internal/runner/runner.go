// Package runner executes a suite against one server and records the result.
// It knows nothing about the terminal: the TUI and headless mode both consume
// its events.
package runner

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/gpu"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
	"github.com/w512/gridwatch/internal/suite"
)

// Options of a run.
type Options struct {
	Client  *client.Client
	Target  report.Target
	Version string
	Suite   string
	Tests   []suite.Test
	Repeat  int
	Context int // tokens per request; 0: ask the server
	Pause   time.Duration
	Timeout time.Duration
	Out     string // JSON path, rewritten as results arrive; empty: do not save
	// Resume is an unfinished run of the same suite: its finished tests are
	// kept, the others are measured.
	Resume *report.Run
	// GPU is sampled alongside the run; nil: no card to watch.
	GPU gpu.Source
}

// Runner executes one run.
type Runner struct {
	opts   Options
	events chan suite.Event

	mu     sync.Mutex
	skip   context.CancelFunc
	resume chan struct{} // non-nil while paused
	saveOK bool
}

// New prepares a run.
func New(o Options) *Runner {
	return &Runner{opts: o, events: make(chan suite.Event, 256), saveOK: true}
}

// Events delivers the run's events and is closed when Run returns. It must be
// consumed.
func (r *Runner) Events() <-chan suite.Event { return r.events }

// Skip abandons the current test.
func (r *Runner) Skip() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.skip != nil {
		r.skip()
	}
}

// TogglePause pauses before the next request, or resumes. It reports the new
// state.
func (r *Runner) TogglePause() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.resume != nil {
		close(r.resume)
		r.resume = nil
		return false
	}
	r.resume = make(chan struct{})
	return true
}

func (r *Runner) wait(ctx context.Context) error {
	r.mu.Lock()
	ch := r.resume
	r.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

func (r *Runner) emit(e suite.Event) {
	if e.Kind == suite.Progress {
		// Never let a slow screen delay reading the stream.
		select {
		case r.events <- e:
		default:
		}
		return
	}
	r.events <- e
}

func (r *Runner) say(format string, a ...any) {
	r.emit(suite.Event{Kind: suite.Message, Text: fmt.Sprintf(format, a...)})
}

// Run executes the suite. The returned report is usable even with an error: it
// holds everything measured before the run stopped. It is nil if a run could not
// be resumed; the saved file is then untouched.
func (r *Runner) Run(ctx context.Context) (*report.Run, error) {
	defer close(r.events)
	o := r.opts
	run := &report.Run{
		Schema: report.Schema, Version: o.Version, Started: time.Now().UTC().Truncate(time.Second),
		Target: o.Target, Suite: o.Suite, Repeat: o.Repeat,
	}
	prior := o.Resume
	if prior != nil {
		if err := sameSuite(prior, o.Tests); err != nil {
			return nil, err
		}
		run.Started = prior.Started
		run.Resumed = append(slices.Clone(prior.Resumed), time.Now().UTC().Truncate(time.Second))
		run.Tests = slices.Clone(prior.Tests)
		if prior.Version != o.Version {
			run.Warnings = append(run.Warnings, fmt.Sprintf("parts were measured by different builds: %s and %s", prior.Version, o.Version))
		}
		for _, at := range run.Resumed {
			run.Warnings = append(run.Warnings, "run resumed on "+at.Format("2006-01-02 15:04 UTC")+": tests were measured at different times")
		}
	}
	watch := newWatcher(o.GPU, run, prior)
	save := func() {
		watch.update()
		if o.Out == "" || !r.saveOK {
			return
		}
		if err := run.Save(o.Out); err != nil {
			r.saveOK = false
			r.say("cannot save %s: %v", o.Out, err)
		}
	}

	// What the server says about itself; all of it optional.
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	if models, err := o.Client.Models(probeCtx); err == nil {
		run.Server.Models = models
	}
	if props, err := o.Client.Props(probeCtx); err == nil && props.ContextPerSlot > 0 {
		run.Server.Props = &props
	}
	cancel()
	run.Server.Context = o.Context
	if run.Server.Context == 0 && run.Server.Props != nil {
		run.Server.Context = run.Server.Props.ContextPerSlot
	}

	r.say("calibrating prompt length")
	calibration, served, err := calibrate(ctx, o.Client, o.Timeout)
	if err != nil {
		if prior != nil {
			run = nil
		}
		return run, fmt.Errorf("server did not answer the first request: %w", err)
	}
	if prior != nil {
		if prior.Server.ServedModel != served {
			return nil, fmt.Errorf("the server now serves %q, the saved run measured %q", served, prior.Server.ServedModel)
		}
		if was, now := prior.Server.Props, run.Server.Props; was != nil && now != nil && was.ContextPerSlot != now.ContextPerSlot {
			return nil, fmt.Errorf("the server's context is now %d tokens, in the saved run it was %d", now.ContextPerSlot, was.ContextPerSlot)
		}
		// The same calibration gives the same prompts as before.
		if prior.Calibration.Measured {
			calibration = prior.Calibration
		}
	}
	run.Calibration, run.Server.ServedModel = calibration, served
	if !calibration.Measured {
		run.Warnings = append(run.Warnings, "no usage from the server: prompt lengths are approximate")
	}

	env := &suite.Env{
		Client: o.Client, Calibration: calibration, Context: run.Server.Context,
		Repeat: o.Repeat, Pause: o.Pause, Timeout: o.Timeout,
		Emit: r.emit, Wait: r.wait, Changed: save,
	}
	for i, t := range o.Tests {
		if ctx.Err() != nil {
			break
		}
		if i < len(run.Tests) && run.Tests[i].Done {
			continue
		}
		r.cool(ctx, watch)
		testCtx, skip := context.WithCancel(ctx)
		r.mu.Lock()
		r.skip = skip
		r.mu.Unlock()
		out := &report.Test{ID: t.ID, Title: t.Title}
		if i < len(run.Tests) {
			run.Tests[i] = out
		} else {
			run.Tests = append(run.Tests, out)
		}
		t.Run(testCtx, env, out)
		if testCtx.Err() != nil && ctx.Err() == nil {
			out.Note = "skipped by the user"
		}
		failed := slices.ContainsFunc(out.Points, func(p *report.Point) bool { return p.Error != "" })
		out.Done = ctx.Err() == nil && !failed
		skip()
		watch.settle(ctx) // the last readings of the test are still on their way
		save()
	}
	if ctx.Err() != nil {
		run.Warnings = append(run.Warnings, "run interrupted: results are partial")
	}
	run.Finished = time.Now().UTC().Truncate(time.Second)
	save()
	if !r.saveOK {
		return run, errors.New("the report could not be saved")
	}
	return run, ctx.Err()
}

// sameSuite checks that the saved tests are the first ones of the suite.
func sameSuite(prior *report.Run, tests []suite.Test) error {
	if len(prior.Tests) > len(tests) {
		return errors.New("the saved run has more tests than the suite")
	}
	for i, t := range prior.Tests {
		if t.ID != tests[i].ID {
			return fmt.Errorf("the saved run has test %q where the suite has %q", t.ID, tests[i].ID)
		}
	}
	return nil
}

func calibrate(ctx context.Context, c *client.Client, timeout time.Duration) (prompt.Calibration, string, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	sizes := [2]int{2000, 12000}
	var tokens [2]int
	served := ""
	for i, n := range sizes {
		user := fmt.Sprintf("[%016x]\n%s", rand.Uint64(), prompt.Filler(n, uint64(i+1)))
		res, err := c.Chat(ctx, client.Request{User: user, MaxTokens: 1}, nil)
		if err != nil {
			return prompt.Calibration{}, "", err
		}
		served = res.Model
		if res.Usage != nil {
			tokens[i] = res.Usage.PromptTokens
		}
	}
	return prompt.Fit(sizes[0], tokens[0], sizes[1], tokens[1]), served, nil
}
