// Package tui is the terminal interface. It only displays the runner's events;
// nothing measured passes through it.
package tui

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/w512/gridwatch/internal/gpu"
	"github.com/w512/gridwatch/internal/report"
	"github.com/w512/gridwatch/internal/runner"
	"github.com/w512/gridwatch/internal/suite"
)

var (
	accent = lipgloss.NewStyle().Foreground(lipgloss.Color("#4cc9f0")).Bold(true)
	good   = lipgloss.NewStyle().Foreground(lipgloss.Color("#80ed99"))
	warn   = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffb703"))
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("#6c757d"))
	big    = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffffff")).Bold(true)
	box    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#343a40")).Padding(0, 1)
)

type (
	eventMsg suite.Event
	doneMsg  struct{ err error }
	tickMsg  time.Time
)

type testState struct {
	t       suite.Test
	started bool
	done    bool
	points  []*report.Point
}

type model struct {
	run    *runner.Runner
	cancel context.CancelFunc
	title  string
	repeat int

	tests   []*testState
	current suite.Event // last SampleStarted or Progress
	rates   []float64
	last    *report.Sample
	message string

	weightTotal, weightDone float64
	samples                 int
	start, end              time.Time
	paused, quitting, done  bool
	err                     error
	width, height           int
	gpu                     gpu.Source
	watts                   []float64
}

func newModel(run *runner.Runner, cancel context.CancelFunc, o runner.Options) *model {
	m := &model{run: run, cancel: cancel, repeat: o.Repeat, start: time.Now(), width: 100, gpu: o.GPU,
		title: fmt.Sprintf("%s · %s · suite %s ×%d", o.Target.Name, o.Target.URL, o.Suite, o.Repeat)}
	for i, t := range o.Tests {
		state := &testState{t: t}
		m.tests = append(m.tests, state)
		// Tests finished before a resume are shown and not counted in the ETA.
		if p := o.Resume; p != nil && i < len(p.Tests) && p.Tests[i].Done {
			state.started, state.done, state.points = true, true, p.Tests[i].Points
			continue
		}
		for _, v := range t.Points {
			m.weightTotal += t.Weight(v) * float64(t.Reps(o.Repeat))
		}
	}
	return m
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) Init() tea.Cmd { return tick() }

func (m *model) state(id string) *testState {
	for _, t := range m.tests {
		if t.t.ID == id {
			return t
		}
	}
	return nil
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		if m.gpu != nil && !m.done {
			if r, ok := m.gpu.Latest(); ok {
				m.watts = append(m.watts, r.PowerW)
				if len(m.watts) > 30 {
					m.watts = m.watts[1:]
				}
			}
		}
		return m, tick()
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			if m.done || m.quitting {
				return m, tea.Quit
			}
			// Let the runner save what it has before leaving.
			m.quitting = true
			m.cancel()
		case "p", "space":
			if !m.done {
				m.paused = m.run.TogglePause()
			}
		case "s":
			if !m.done {
				if m.paused {
					m.paused = m.run.TogglePause()
				}
				m.run.Skip()
			}
		}
	case doneMsg:
		m.done, m.err, m.end = true, msg.err, time.Now()
		if m.quitting {
			return m, tea.Quit
		}
	case eventMsg:
		m.event(suite.Event(msg))
	}
	return m, nil
}

func (m *model) event(e suite.Event) {
	t := m.state(e.Test)
	switch e.Kind {
	case suite.TestStarted:
		t.started, m.message = true, ""
	case suite.TestDone:
		t.done = true
	case suite.SampleStarted:
		m.current, m.rates = e, nil
	case suite.Progress:
		m.current = e
		if e.TPS > 0 {
			m.rates = append(m.rates, e.TPS)
			if len(m.rates) > 60 {
				m.rates = m.rates[1:]
			}
		}
	case suite.SampleDone:
		m.last = e.Sample
		m.samples++
	case suite.PointDone:
		t.points = append(t.points, e.Result)
		m.weightDone += t.t.Weight(e.Result.Value) * float64(t.t.Reps(m.repeat))
	case suite.Message:
		m.message = e.Text
	}
}

var sparks = []rune("▁▂▃▄▅▆▇█")

func sparkline(v []float64) string {
	top := 0.0
	for _, x := range v {
		top = max(top, x)
	}
	var b strings.Builder
	for _, x := range v {
		i := 0
		if top > 0 {
			i = int(x / top * float64(len(sparks)-1))
		}
		b.WriteRune(sparks[i])
	}
	return b.String()
}

func bar(frac float64, width int) string {
	n := int(min(max(frac, 0), 1) * float64(width))
	return accent.Render(strings.Repeat("█", n)) + dim.Render(strings.Repeat("░", width-n))
}

func clock(d time.Duration) string {
	d = d.Round(time.Second)
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// headline is the number a point is about.
func headline(test string, p *report.Point) string {
	switch {
	case p.Skipped != "":
		return dim.Render("skipped")
	case len(p.Samples) == 0:
		return warn.Render("failed")
	}
	v := ""
	switch test {
	case "prefill":
		v = report.Num(p.PrefillTPS.Median) + dim.Render(" t/s, ttft "+report.Num(p.TTFT.Median)+" ms")
	case "cache":
		v = report.Num(p.TTFT.Median) + dim.Render(fmt.Sprintf(" ms ttft, %.0f of %.0f tokens cached", p.CachedTokens, p.PromptTokens.Median))
	case "spec":
		v = report.Num(p.AnswerTPS.Median) + dim.Render(" t/s answer, drafts accepted "+p.Accepted())
	case "tools":
		v = report.Num(p.TTFT.Median) + dim.Render(fmt.Sprintf(" ms ttft, call ready %s ms, valid %d/%d", report.Num(p.ToolCall.Median), p.ValidTools, len(p.Samples)))
	case "vision":
		v = report.Num(p.TTFT.Median) + dim.Render(fmt.Sprintf(" ms ttft, %.0f prompt tokens", p.PromptTokens.Median))
	case "replay":
		v = report.Num(p.TTFT.Median) + dim.Render(fmt.Sprintf(" ms ttft, %s ms total, %.0f prompt tokens", report.Num(p.Total.Median), p.PromptTokens.Median))
	case "slots":
		v = report.Num(p.TTFT.Median) + dim.Render(" ms ttft, cold "+report.Num(p.ColdTTFT.Median))
	case "contention":
		v = report.Num(p.TTFT.Median) + dim.Render(" ms ttft, "+report.Num(p.DecodeTPS.Median)+" t/s")
	case "idle":
		v = report.Num(p.TTFT.Median) + dim.Render(" ms ttft")
	case "concurrency":
		v = report.Num(p.AggregateTPS.Median) + dim.Render(" t/s total, "+report.Num(p.DecodeTPS.Median)+" each")
	default:
		v = report.Num(p.DecodeTPS.Median) + dim.Render(" t/s")
	}
	if len(p.Flags()) > 0 {
		v += warn.Render(" !")
	}
	return v
}

// visible says how many of each test's latest points to list in room lines. The
// running test comes first (otherwise the last one with results), then others,
// latest first, as long as they fit whole.
func visible(tests []*testState, room int) []int {
	out := make([]int, len(tests))
	room -= len(tests) // a title each
	first := slices.IndexFunc(tests, func(t *testState) bool { return t.started && !t.done && len(t.points) > 0 })
	for i := len(tests) - 1; first < 0 && i >= 0; i-- {
		if len(tests[i].points) > 0 {
			first = i
		}
	}
	if first < 0 {
		return out
	}
	out[first] = max(0, min(len(tests[first].points), room))
	room -= out[first]
	for i := len(tests) - 1; i >= 0; i-- {
		n := len(tests[i].points)
		if i == first || n == 0 {
			continue
		}
		if n > room {
			break
		}
		out[i] = n
		room -= n
	}
	return out
}

func (m *model) View() tea.View {
	inner := max(40, min(m.width, 120)-4)
	var b strings.Builder

	now := time.Now()
	if m.done {
		now = m.end
	}
	elapsed := now.Sub(m.start)
	frac := 0.0
	if m.weightTotal > 0 {
		frac = m.weightDone / m.weightTotal
	}
	eta := "…"
	if frac > 0.05 && !m.done {
		eta = clock(time.Duration(float64(elapsed) * (1 - frac) / frac))
	}
	b.WriteString(accent.Render("GridWatch bench") + "  " + dim.Render(m.title) + "\n")
	fmt.Fprintf(&b, "%s %3.0f%%  elapsed %s", bar(frac, 30), frac*100, clock(elapsed))
	if !m.done {
		fmt.Fprintf(&b, "  ETA %s", eta)
	}
	b.WriteString("\n\n")

	status := ""
	switch {
	case m.done && m.err != nil:
		status = warn.Render("stopped: " + m.err.Error())
	case m.done:
		status = good.Render("done — press q")
	case m.quitting:
		status = warn.Render("stopping, saving results…")
	case m.current.Test == "":
		status = dim.Render("starting…")
	default:
		c := m.current
		status = fmt.Sprintf("%s @ %s · run %d/%d", c.Test, c.Point, c.Rep, c.Reps)
		if c.Reps == 0 { // as many as fit into a period
			status = fmt.Sprintf("%s @ %s · request %d", c.Test, c.Point, c.Rep)
		}
		if m.paused {
			status += warn.Render("  paused before the next request")
		}
		if c.Kind == suite.Progress && c.TPS > 0 {
			status += "\n" + big.Render(report.Num(c.TPS)) + " t/s " + dim.Render("(live, approximate)") + "  " + accent.Render(sparkline(m.rates)) +
				fmt.Sprintf("\n%d chunks · %s", c.Tokens, clock(c.Elapsed))
		} else {
			status += "\n" + dim.Render("reading the prompt, waiting for tokens…") + "\n"
		}
	}
	if m.last != nil && !m.done {
		status += "\n" + dim.Render(fmt.Sprintf("last: prompt %d · ttft %s ms · prefill %s · decode %s t/s",
			m.last.PromptTokens, report.Num(m.last.TTFTms), report.Num(m.last.PrefillTPS), report.Num(m.last.DecodeTPS)))
	}
	b.WriteString(box.Width(inner+4).Render(status) + "\n")
	if m.gpu != nil && !m.done {
		if r, ok := m.gpu.Latest(); ok {
			line := fmt.Sprintf("GPU %s W %s  %s °C  %s MHz  %s%%  %.1f/%.1f GB", report.Num(r.PowerW), accent.Render(sparkline(m.watts)),
				report.Num(r.TempC), report.Num(r.CoreMHz), report.Num(r.UtilPct), r.VRAMUsedMB/1024, r.VRAMTotalMB/1024)
			if r.Throttled {
				line += warn.Render("  thermal slowdown")
			}
			b.WriteString(" " + lipgloss.NewStyle().MaxWidth(inner+2).Render(line) + "\n")
		}
	}

	// Lines left for the results: the screen minus what is above and below.
	// Lines left for results: the screen without what is above, the borders,
	// the message and the key help.
	room := math.MaxInt
	if m.height > 0 {
		room = m.height - lipgloss.Height(b.String()) - 3
	}
	shown := visible(m.tests, room)

	var res strings.Builder
	for i, t := range m.tests {
		mark := dim.Render("○")
		switch {
		case t.done:
			mark = good.Render("✓")
		case t.started:
			mark = accent.Render("▶")
		}
		if i > 0 {
			res.WriteString("\n")
		}
		fmt.Fprintf(&res, "%s %s", mark, t.t.Title)
		if hidden := len(t.points) - shown[i]; hidden > 0 {
			res.WriteString(dim.Render(fmt.Sprintf("  (%d more)", hidden)))
		}
		for _, p := range t.points[len(t.points)-shown[i]:] {
			fmt.Fprintf(&res, "\n    %7s  %s", p.Label, headline(t.t.ID, p))
		}
	}
	b.WriteString(box.Width(inner+4).Render(res.String()) + "\n")
	if m.message != "" {
		b.WriteString(warn.Render(lipgloss.NewStyle().MaxWidth(inner).Render(m.message)) + "\n")
	}
	b.WriteString(dim.Render("q stop and save · p pause · s skip test"))

	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
}

// Bench runs the suite with the terminal UI and returns the report.
func Bench(ctx context.Context, run *runner.Runner, o runner.Options) (*report.Run, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := tea.NewProgram(newModel(run, cancel, o))

	var result *report.Run
	var runErr error
	finished := make(chan struct{})
	forwarded := make(chan struct{})
	go func() {
		defer close(forwarded)
		for e := range run.Events() {
			p.Send(eventMsg(e))
		}
	}()
	go func() {
		result, runErr = run.Run(ctx)
		<-forwarded
		close(finished)
		p.Send(doneMsg{runErr})
	}()

	_, err := p.Run()
	cancel()
	<-finished
	if err != nil && runErr == nil {
		runErr = err
	}
	return result, runErr
}
