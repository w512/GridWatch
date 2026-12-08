package report

import (
	"fmt"
	"html/template"
	"slices"
	"strings"
)

// Input is one run to present, with the name it goes by.
type Input struct {
	Label string // empty: derived from the run
	Run   *Run
}

// MaxCompared is how many runs one comparison holds: one color each.
const MaxCompared = 8

// page is what HTML and Markdown are made of.
type page struct {
	Title     string
	Compare   bool
	Models    bool   // the runs are models on one machine
	Note      string // what such a comparison does not say
	Runs      []runInfo
	Notices   []string // why a comparison may mislead
	Headlines []headline
	Sections  []section
	Timelines []figure
}

type runInfo struct {
	Label    string
	Series   int // 1-based, picks the color
	Facts    []fact
	Warnings []string
}

type fact struct{ Name, Value string }

type headline struct {
	Name  string
	Cells []cell // one per run
}

type cell struct {
	Text  string
	Best  bool
	Ratio string // against the best, when comparing
}

type section struct {
	Title, About string
	Chart        figure
	Tables       []grid
	Notes        []string
}

type figure struct {
	Caption string
	SVG     template.HTML
}

type grid struct {
	Caption string
	Head    []string
	Rows    [][]cell
}

// oneMachine reports whether the runs are different models on one machine: the
// same endpoint and the same card. Without a card's name that cannot be told, as
// tunnels give several machines one address.
func oneMachine(inputs []Input) bool {
	if len(inputs) < 2 {
		return false
	}
	first, models := inputs[0].Run, false
	for _, in := range inputs {
		r := in.Run
		if r.GPU == nil || first.GPU == nil || r.GPU.Name == "" || r.GPU.Name != first.GPU.Name || r.Target.URL != first.Target.URL {
			return false
		}
		models = models || r.ModelName() != first.ModelName()
	}
	return models
}

func labels(inputs []Input) []string {
	out := make([]string, len(inputs))
	seen := map[string]int{}
	byModel := oneMachine(inputs)
	for i, in := range inputs {
		l := in.Label
		if l == "" {
			r := in.Run
			switch {
			case byModel:
				l = r.ModelName()
			case r.Target.Name != "" && r.Target.Name != "adhoc":
				l = r.Target.Name
			case r.GPU != nil && r.GPU.Name != "":
				l = r.GPU.Name
			default:
				l = r.ModelName()
			}
		}
		if seen[l]++; seen[l] > 1 {
			l = fmt.Sprintf("%s (%d)", l, seen[l])
		}
		out[i] = l
	}
	return out
}

func facts(r *Run) []fact {
	var out []fact
	add := func(name, format string, a ...any) { out = append(out, fact{name, fmt.Sprintf(format, a...)}) }
	add("Model", "%s", r.ModelName())
	if g := r.GPU; g != nil {
		if g.VRAMTotalMB > 0 {
			add("GPU", "%s, %.0f GB", g.Name, g.VRAMTotalMB/1024)
		} else {
			add("GPU", "%s", g.Name)
		}
	}
	if r.Target.Notes != "" {
		add("Machine", "%s", r.Target.Notes)
	}
	if p := r.Server.Props; p != nil && p.Build != "" {
		add("Server", "build %s, %d slots", p.Build, p.Slots)
	}
	if r.Server.Context > 0 {
		add("Context", "%d tokens per request", r.Server.Context)
	}
	add("Endpoint", "%s (TLS: %s)", r.Target.URL, r.Target.TLS)
	if r.Target.Class != "" {
		add("Request class", "%s", r.Target.Class)
	}
	add("Suite", "%s, each point %d×", r.Suite, r.Repeat)
	add("Measured", "%s", r.Started.UTC().Format("2006-01-02 15:04 UTC"))
	add("GridWatch", "%s", r.Version)
	return out
}

func (r *Run) test(id string) *Test {
	i := slices.IndexFunc(r.Tests, func(t *Test) bool { return t.ID == id })
	if i < 0 {
		return nil
	}
	return r.Tests[i]
}

// measured returns the point with a label if it has samples.
func (t *Test) measured(label string) *Point {
	if t == nil {
		return nil
	}
	for _, p := range t.Points {
		if p.Label == label && len(p.Samples) > 0 {
			return p
		}
	}
	return nil
}

// common is the measured point with the largest value that every run which has
// the test measured too, so that runs are compared at the same setting.
func common(inputs []Input, id string) string {
	label, best := "", -1
	for _, in := range inputs {
		t := in.Run.test(id)
		if t == nil {
			continue
		}
		for _, p := range t.Points {
			everywhere := !slices.ContainsFunc(inputs, func(o Input) bool {
				ot := o.Run.test(id)
				return ot != nil && ot.measured(p.Label) == nil
			})
			if everywhere && len(p.Samples) > 0 && p.Value > best {
				label, best = p.Label, p.Value
			}
		}
	}
	return label
}

// peers groups the runs whose figures may be ranked against each other: all of
// them if they are models on one machine; otherwise those of one model, and for
// figures per watt also of one kind of power reading.
func peers(inputs []Input, perWatt bool) []string {
	out := make([]string, len(inputs))
	if oneMachine(inputs) {
		return out
	}
	for i, in := range inputs {
		out[i] = in.Run.ModelName()
		if perWatt && in.Run.GPU != nil && strings.HasPrefix(in.Run.GPU.Name, "Apple") {
			out[i] += " (Apple power)"
		}
	}
	return out
}

// ranked formats a row of values and marks the best one of every group that has
// more than one.
func ranked(values []float64, texts, group []string, better int) []cell {
	best, n := map[string]float64{}, map[string]int{}
	for i, v := range values {
		if v <= 0 {
			continue
		}
		g := group[i]
		n[g]++
		if b := best[g]; b == 0 || (better > 0 && v > b) || (better < 0 && v < b) {
			best[g] = v
		}
	}
	out := make([]cell, len(values))
	for i, v := range values {
		out[i] = cell{Text: texts[i]}
		if g := group[i]; better != 0 && n[g] > 1 && v > 0 {
			if out[i].Best = v == best[g]; !out[i].Best {
				out[i].Ratio = fmt.Sprintf("%.2f×", v/best[g])
			}
		}
	}
	return out
}

// headlines are the figures a reader looks for first.
func headlines(inputs []Input) []headline {
	var out []headline
	add := func(name, unit string, better int, get func(r *Run) float64) {
		values, texts := make([]float64, len(inputs)), make([]string, len(inputs))
		found := false
		for i, in := range inputs {
			values[i] = get(in.Run)
			texts[i] = Num(values[i])
			if values[i] > 0 {
				found = true
				texts[i] += " " + unit
			}
		}
		if found {
			out = append(out, headline{name, ranked(values, texts, peers(inputs, unit == "t/s per W"), better)})
		}
	}
	at := func(r *Run, id, label string, get func(*Point) float64) float64 {
		if p := r.test(id).measured(label); p != nil {
			return get(p)
		}
		return 0
	}
	if l := common(inputs, "prefill"); l != "" {
		add("Reading a "+l+" prompt", "t/s", +1, func(r *Run) float64 {
			return at(r, "prefill", l, func(p *Point) float64 { return p.PrefillTPS.Median })
		})
	}
	add("Generation, empty context", "t/s", +1, func(r *Run) float64 { return at(r, "decode", "0", decodeOf) })
	if l := common(inputs, "decode"); l != "" && l != "0" {
		add("Generation at "+l+" of context", "t/s", +1, func(r *Run) float64 { return at(r, "decode", l, decodeOf) })
	}
	add("First turn of a long conversation, TTFT", "ms", -1, func(r *Run) float64 { return at(r, "cache", "turn 1", ttftOf) })
	add("Follow-up turn, TTFT", "ms", -1, func(r *Run) float64 { return at(r, "cache", "turn 2", ttftOf) })
	add("Tool call ready, cached system prompt", "ms", -1, func(r *Run) float64 {
		return at(r, "tools", "cached", func(p *Point) float64 { return p.ToolCall.Median })
	})
	add("Best total over parallel requests", "t/s", +1, func(r *Run) float64 {
		best := 0.0
		if t := r.test("concurrency"); t != nil {
			for _, p := range t.Points {
				best = max(best, p.AggregateTPS.Median)
			}
		}
		return best
	})
	add("Agent session", "s", -1, func(r *Run) float64 {
		if t := r.test("replay"); t != nil {
			return t.SessionMs() / 1000
		}
		return 0
	})
	add("Generation per watt, empty context", "t/s per W", +1, func(r *Run) float64 {
		return at(r, "decode", "0", func(p *Point) float64 { return p.PerWatt.Median })
	})
	add("Highest GPU temperature", "°C", 0, func(r *Run) float64 {
		top := 0.0
		if r.GPU != nil {
			for _, p := range r.GPU.Timeline {
				top = max(top, p.TempC)
			}
		}
		return top
	})
	return out
}

// notices says why runs may not be comparable.
func notices(inputs []Input, names []string) []string {
	var out []string
	differ := func(what string, get func(r *Run) string) {
		var parts []string
		values := map[string]bool{}
		for i, in := range inputs {
			values[get(in.Run)] = true
			parts = append(parts, names[i]+": "+get(in.Run))
		}
		if len(values) > 1 {
			out = append(out, what+" differ — "+strings.Join(parts, ", "))
		}
	}
	if !oneMachine(inputs) {
		differ("Models", (*Run).ModelName)
	}
	differ("Context sizes", func(r *Run) string { return fmt.Sprint(r.Server.Context) })
	differ("Repetitions", func(r *Run) string { return fmt.Sprint(r.Repeat) })
	differ("GridWatch builds", func(r *Run) string { return r.Version })
	differ("Test lists", func(r *Run) string {
		ids := make([]string, len(r.Tests))
		for i, t := range r.Tests {
			ids[i] = t.ID
		}
		return strings.Join(ids, " ")
	})
	apple := func(in Input) bool { return in.Run.GPU != nil && strings.HasPrefix(in.Run.GPU.Name, "Apple") }
	card := func(in Input) bool { return in.Run.GPU != nil && !apple(in) }
	if slices.ContainsFunc(inputs, apple) && slices.ContainsFunc(inputs, card) {
		out = append(out, "Watts and t/s per W of Apple silicon cover only the GPU part of the chip and are not comparable with a discrete card's")
	}
	return out
}

// testIDs lists the tests of all runs in the order they first appear.
func testIDs(inputs []Input) []string {
	var out []string
	for _, in := range inputs {
		for _, t := range in.Run.Tests {
			if !slices.Contains(out, t.ID) {
				out = append(out, t.ID)
			}
		}
	}
	return out
}

// pointLabels lists the measured points of a test over all runs, by value.
func pointLabels(inputs []Input, id string) []string {
	values := map[string]int{}
	var out []string
	for _, in := range inputs {
		if t := in.Run.test(id); t != nil {
			for _, p := range t.Points {
				if _, ok := values[p.Label]; !ok && len(p.Samples) > 0 {
					values[p.Label] = p.Value
					out = append(out, p.Label)
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b string) int { return values[a] - values[b] })
	return out
}

func plain(t table) grid {
	g := grid{Head: t.head}
	for _, row := range t.rows {
		cells := make([]cell, len(row))
		for i, s := range row {
			cells[i] = cell{Text: s}
		}
		g.Rows = append(g.Rows, cells)
	}
	return g
}

func buildSection(inputs []Input, names []string, id string) section {
	i := info(id)
	var s section
	s.About = i.about
	first := i.axis
	if first == "" {
		first = "point"
	}
	points := pointLabels(inputs, id)
	for _, in := range inputs {
		if t := in.Run.test(id); t != nil {
			s.Title = t.Title
			break
		}
	}
	value := func(r *Run, c column, label string) (float64, string) {
		t := r.test(id)
		if p := t.measured(label); p != nil {
			return c.value(t, p), c.format(t, p)
		}
		return 0, "–"
	}

	if i.chart < len(i.columns) {
		c := i.columns[i.chart]
		values := make([][]float64, len(inputs))
		for j, in := range inputs {
			for _, label := range points {
				v, _ := value(in.Run, c, label)
				values[j] = append(values[j], v)
			}
		}
		s.Chart = figure{c.name + " by " + first, barChart(s.Title+": "+c.name, points, names, values)}
	}

	if len(inputs) == 1 {
		t := inputs[0].Run.test(id)
		for _, g := range []struct {
			caption string
			t       table
		}{{"", tableOf(t, first, i.columns)}, {"GPU", tableOf(t, first, gpuColumns)}} {
			if len(g.t.rows) > 0 {
				out := plain(g.t)
				out.Caption = g.caption
				s.Tables = append(s.Tables, out)
			}
		}
	} else {
		// One table per score: the points down, the runs across.
		for _, c := range append(slices.Clone(i.columns), gpuColumns[3]) {
			if c.better == 0 || strings.HasPrefix(c.name, "srv") {
				continue
			}
			g := grid{Caption: c.name, Head: append([]string{first}, names...)}
			found := false
			for _, label := range points {
				values, texts := make([]float64, len(inputs)), make([]string, len(inputs))
				for j, in := range inputs {
					values[j], texts[j] = value(in.Run, c, label)
					found = found || texts[j] != "–"
				}
				g.Rows = append(g.Rows, append([]cell{{Text: label}}, ranked(values, texts, peers(inputs, c.name == "t/s per W"), c.better)...))
			}
			if found {
				s.Tables = append(s.Tables, g)
			}
		}
	}

	for j, in := range inputs {
		if t := in.Run.test(id); t != nil {
			for _, n := range t.notes() {
				if len(inputs) > 1 {
					n = names[j] + " — " + n
				}
				s.Notes = append(s.Notes, n)
			}
		}
	}
	return s
}

func timelines(inputs []Input, names []string) []figure {
	var out []figure
	for _, m := range []struct {
		caption, unit string
		get           func(GPUPoint) float64
	}{
		{"GPU power, W", "W", func(p GPUPoint) float64 { return p.PowerW }},
		{"GPU temperature, °C", "°C", func(p GPUPoint) float64 { return p.TempC }},
		{"GPU core clock, MHz", "MHz", func(p GPUPoint) float64 { return p.CoreMHz }},
	} {
		series := make([][]xy, len(inputs))
		for j, in := range inputs {
			if g := in.Run.GPU; g != nil {
				for _, p := range g.Timeline {
					series[j] = append(series[j], xy{p.T, m.get(p)})
				}
			}
		}
		if svg := lineChart(m.caption, m.unit, names, series); svg != "" {
			out = append(out, figure{m.caption, svg})
		}
	}
	return out
}

func buildPage(inputs []Input) (page, error) {
	if len(inputs) == 0 || len(inputs) > MaxCompared {
		return page{}, fmt.Errorf("a report takes 1 to %d runs, got %d", MaxCompared, len(inputs))
	}
	names := labels(inputs)
	p := page{Compare: len(inputs) > 1, Title: "GridWatch: " + names[0]}
	if p.Compare {
		p.Title = "GridWatch comparison: " + strings.Join(names, ", ")
		p.Notices = notices(inputs, names)
		if p.Models = oneMachine(inputs); p.Models {
			p.Note = "One machine, different models: this compares speed, not the quality of the answers."
		}
	}
	for j, in := range inputs {
		p.Runs = append(p.Runs, runInfo{Label: names[j], Series: j + 1, Facts: facts(in.Run), Warnings: in.Run.Warnings})
		if in.Run.Target.TLS == "NOT VERIFIED" {
			p.Runs[j].Warnings = append([]string{"TLS certificate was not verified"}, p.Runs[j].Warnings...)
		}
	}
	p.Headlines = headlines(inputs)
	for _, id := range testIDs(inputs) {
		p.Sections = append(p.Sections, buildSection(inputs, names, id))
	}
	p.Timelines = timelines(inputs, names)
	return p, nil
}
