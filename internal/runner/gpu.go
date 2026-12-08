package runner

import (
	"context"
	"slices"
	"time"

	"github.com/w512/gridwatch/internal/gpu"
	"github.com/w512/gridwatch/internal/report"
)

const (
	flagThrottled = "GPU thermal slowdown"
	// Between tests the card may be this much warmer than at the start.
	coolMargin = 10.0
	coolLimit  = 2 * time.Minute
)

// watcher copies the card's readings into the report. It is used only from the
// goroutine that runs the tests.
type watcher struct {
	source gpu.Source // nil: nothing to do
	run    *report.Run
	seen   time.Time // readings up to here are in the timeline
	start  float64   // first temperature seen; a sleeping card reports none
}

func newWatcher(source gpu.Source, run, prior *report.Run) *watcher {
	w := &watcher{source: source, run: run, seen: time.Now()}
	if prior != nil && prior.GPU != nil {
		g := *prior.GPU
		g.Timeline = slices.Clone(g.Timeline)
		run.GPU = &g
	}
	if source == nil {
		return w
	}
	if r, ok := source.Latest(); ok {
		w.start = r.TempC
		if run.GPU == nil {
			run.GPU = &report.GPU{Source: source.Describe(), Name: r.Name, VRAMTotalMB: r.VRAMTotalMB}
		}
	}
	return w
}

// update extends the timeline and puts the card's numbers into the samples.
func (w *watcher) update() {
	if w.source == nil || w.run.GPU == nil {
		return
	}
	for _, r := range w.source.Between(w.seen, time.Now()) {
		w.run.GPU.Timeline = append(w.run.GPU.Timeline, report.GPUPoint{
			T: r.At.Sub(w.run.Started).Seconds(), PowerW: r.PowerW, TempC: r.TempC, CoreMHz: r.CoreMHz,
			MemMHz: r.MemMHz, UtilPct: r.UtilPct, VRAMMB: r.VRAMUsedMB, Throttled: r.Throttled,
		})
		w.seen = r.At
		if w.start <= 0 {
			w.start = r.TempC
		}
	}
	// Samples taken before a resume have no readings here and stay as they are.
	for _, t := range w.run.Tests {
		for _, p := range t.Points {
			changed := false
			for i := range p.Samples {
				changed = w.annotate(&p.Samples[i]) || changed
			}
			if changed {
				p.Summarise()
			}
		}
	}
}

func (w *watcher) annotate(s *report.Sample) bool {
	if s.Started.IsZero() || s.TotalMs <= 0 {
		return false
	}
	ms := func(v float64) time.Time { return s.Started.Add(time.Duration(v * float64(time.Millisecond))) }
	all := gpu.Summarise(w.source.Between(s.Started, ms(s.TotalMs)))
	if all.Throttled && !slices.Contains(s.Flags, flagThrottled) {
		s.Flags = append(slices.Clip(s.Flags), flagThrottled)
	}
	if all.N < 2 {
		return all.Throttled
	}
	s.PowerW, s.TempMaxC, s.CoreMHz = all.PowerW, all.TempMaxC, all.CoreMHz
	if decode := gpu.Summarise(w.source.Between(ms(s.TTFTms), ms(s.TotalMs))); decode.N >= 2 {
		s.DecodePowerW = decode.PowerW
	}
	return true
}

// settle waits for the readings that cover the end of the last request.
func (w *watcher) settle(ctx context.Context) {
	if w.source == nil {
		return
	}
	select {
	case <-time.After(600 * time.Millisecond):
	case <-ctx.Done():
	}
}

// cool waits for a card that is much warmer than when the run began, so that one
// test does not slow down the next.
func (r *Runner) cool(ctx context.Context, w *watcher) {
	w.update()
	if w.source == nil || w.start <= 0 {
		return
	}
	deadline := time.After(coolLimit)
	said := false
	for {
		now, ok := w.source.Latest()
		if !ok || now.TempC <= w.start+coolMargin || time.Since(now.At) > 5*time.Second {
			return
		}
		if !said {
			r.say("waiting for the GPU to cool from %.0f °C (%.0f °C at the start)", now.TempC, w.start)
			said = true
		}
		select {
		case <-time.After(time.Second):
		case <-deadline:
			return
		case <-ctx.Done():
			return
		}
	}
}
