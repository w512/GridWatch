package report

import (
	"fmt"
	"slices"
)

// column is one figure of a test's table. The same columns make the text,
// Markdown and HTML tables and the comparison.
type column struct {
	name   string
	better int // +1: higher is better, -1: lower is better, 0: not a score
	value  func(t *Test, p *Point) float64
	text   func(t *Test, p *Point) string // default: Num of value
}

func (c column) format(t *Test, p *Point) string {
	if c.text != nil {
		return c.text(t, p)
	}
	return Num(c.value(t, p))
}

// testInfo says how a test is presented.
type testInfo struct {
	about   string // what it does, for a reader of the report
	axis    string // what the points are
	chart   int    // the column that is drawn
	columns []column
}

func med(get func(*Point) float64) func(*Test, *Point) float64 {
	return func(_ *Test, p *Point) float64 { return get(p) }
}

// count shows a number that is meaningful when zero.
func count(name string, get func(*Point) float64) column {
	return column{name: name, value: med(get), text: func(_ *Test, p *Point) string { return fmt.Sprintf("%.0f", get(p)) }}
}

// relative shows a figure against the same figure of the first point.
func relative(name string, get func(*Point) float64, format func(ratio float64) string) column {
	ratio := func(t *Test, p *Point) float64 {
		if len(t.Points) == 0 || get(t.Points[0]) <= 0 || get(p) <= 0 {
			return 0
		}
		return get(p) / get(t.Points[0])
	}
	return column{name: name, value: ratio, text: func(t *Test, p *Point) string {
		if r := ratio(t, p); r > 0 {
			return format(r)
		}
		return "–"
	}}
}

func asPercent(r float64) string { return fmt.Sprintf("%.0f%%", 100*r) }
func asTimes(r float64) string   { return fmt.Sprintf("%.2f", r) }

var (
	ttftOf   = func(p *Point) float64 { return p.TTFT.Median }
	decodeOf = func(p *Point) float64 { return p.DecodeTPS.Median }
	answerOf = func(p *Point) float64 { return p.AnswerTPS.Median }
	promptOf = func(p *Point) float64 { return p.PromptTokens.Median }

	ttft    = column{name: "TTFT ms", better: -1, value: med(ttftOf)}
	decode  = column{name: "decode t/s", better: +1, value: med(decodeOf)}
	prefill = column{name: "prefill t/s", better: +1, value: med(func(p *Point) float64 { return p.PrefillTPS.Median })}
	srvPre  = column{name: "srv prefill", better: +1, value: med(func(p *Point) float64 { return p.ServerPrefill.Median })}
	srvDec  = column{name: "srv decode", better: +1, value: med(func(p *Point) float64 { return p.ServerDecode.Median })}
	total   = column{name: "total t/s", better: +1, value: med(func(p *Point) float64 { return p.AggregateTPS.Median })}
	tokens  = count("prompt", promptOf)
	cached  = count("cached", func(p *Point) float64 { return p.CachedTokens })
)

var rates = []column{ttft, prefill, decode, srvPre, srvDec, total}

var tests = map[string]testInfo{
	"prefill": {about: "Prompts of growing length, a few tokens of answer: how fast the server reads.",
		axis: "prompt tokens", chart: 1, columns: rates},
	"decode": {about: "512 tokens generated with the context already filled to a depth.",
		axis: "context tokens", chart: 2, columns: rates},
	"spec": {about: "Different kinds of output; speculative decoding gains most where the answer repeats the input.",
		axis: "kind of output", chart: 0, columns: []column{
			{name: "answer t/s", better: +1, value: med(answerOf)},
			{name: "all t/s", better: +1, value: med(decodeOf)},
			{name: "srv all", better: +1, value: med(func(p *Point) float64 { return p.ServerDecode.Median })},
			count("drafted", func(p *Point) float64 { return float64(p.DraftN) }),
			{name: "accepted", value: med(func(p *Point) float64 {
				if p.DraftN == 0 {
					return 0
				}
				return float64(p.DraftAccepted) / float64(p.DraftN)
			}), text: func(_ *Test, p *Point) string { return p.Accepted() }},
			relative("× prose", answerOf, asTimes),
		}},
	"cache": {about: "A long prompt and four short follow-up turns: is the history read again?",
		axis: "turn", chart: 2, columns: []column{tokens, cached, ttft, relative("of turn 1", ttftOf, asPercent)}},
	"vision": {about: "The same question with pictures of growing size.",
		axis: "picture", chart: 2, columns: []column{tokens,
			{name: "picture tokens", value: func(t *Test, p *Point) float64 { return t.OverFirst(p, promptOf) }},
			ttft,
			{name: "over text ms", better: -1, value: func(t *Test, p *Point) float64 { return t.OverFirst(p, ttftOf) }}}},
	"tools": {about: "A long system prompt with 20 tools, first cold and then cached.",
		axis: "system prompt", chart: 2, columns: []column{tokens, cached, ttft,
			{name: "call ready ms", better: -1, value: med(func(p *Point) float64 { return p.ToolCall.Median })},
			{name: "valid calls", value: med(func(p *Point) float64 { return float64(p.ValidTools) }),
				text: func(_ *Test, p *Point) string { return fmt.Sprintf("%d/%d", p.ValidTools, len(p.Samples)) }}}},
	"concurrency": {about: "Several requests at once.",
		axis: "requests at once", chart: 5, columns: rates},
	"replay": {about: "The steps of a scripted coding agent session with a growing context.",
		axis: "step", chart: 4, columns: []column{tokens, cached, ttft,
			count("generated", func(p *Point) float64 { return p.Generated.Median }),
			{name: "total ms", better: -1, value: med(func(p *Point) float64 { return p.Total.Median })}}},
	"slots": {about: "Return to a dialogue after others used the server.",
		axis: "other dialogues", chart: 2, columns: []column{tokens, cached, ttft,
			{name: "of cold", value: func(_ *Test, p *Point) float64 { return ratioOf(p.TTFT.Median, p.ColdTTFT.Median) },
				text: func(_ *Test, p *Point) string { return percent(p.TTFT.Median, p.ColdTTFT.Median) }}}},
	"contention": {about: "A short request while long ones keep the server busy.",
		axis: "background streams", chart: 0, columns: []column{
			ttft, relative("TTFT × alone", ttftOf, asTimes), decode, relative("decode × alone", decodeOf, asTimes)}},
	"idle": {about: "The first request after the server was left alone.",
		axis: "pause", chart: 0, columns: rates},
	"thermal": {about: "Ten minutes of generation without a break.",
		axis: "minute", chart: 0, columns: []column{decode, srvDec, relative("× first", decodeOf, asTimes)}},
}

// info returns how to present a test, also one this build does not know.
func info(id string) testInfo {
	if i, ok := tests[id]; ok {
		return i
	}
	return testInfo{columns: rates}
}

var gpuColumns = []column{
	{name: "W", value: med(func(p *Point) float64 { return p.PowerW.Median })},
	{name: "max °C", value: med(func(p *Point) float64 { return p.TempC.Max })},
	{name: "core MHz", value: med(func(p *Point) float64 { return p.CoreMHz.Median })},
	{name: "t/s per W", better: +1, value: med(func(p *Point) float64 { return p.PerWatt.Median }),
		text: func(_ *Test, p *Point) string {
			if v := p.PerWatt.Median; v > 0 {
				return fmt.Sprintf("%.2f", v)
			}
			return "–"
		}},
}

// table is a test's figures as strings.
type table struct {
	head []string // the first one names the points
	rows [][]string
}

// tableOf lays out the measured points, leaving out columns with nothing in them.
func tableOf(t *Test, first string, columns []column) table {
	var points []*Point
	for _, p := range t.Points {
		if len(p.Samples) > 0 {
			points = append(points, p)
		}
	}
	var used []column
	for _, c := range columns {
		if slices.ContainsFunc(points, func(p *Point) bool { return c.format(t, p) != "–" }) {
			used = append(used, c)
		}
	}
	if len(points) == 0 || len(used) == 0 {
		return table{}
	}
	out := table{head: []string{first}}
	for _, c := range used {
		out.head = append(out.head, c.name)
	}
	for _, p := range points {
		row := []string{p.Label}
		for _, c := range used {
			row = append(row, c.format(t, p))
		}
		out.rows = append(out.rows, row)
	}
	return out
}

// notes lists what went wrong or could distort a test's figures.
func (t *Test) notes() []string {
	var out []string
	for _, p := range t.Points {
		if p.Skipped != "" || p.Error != "" {
			out = append(out, fmt.Sprintf("%s: %s%s", p.Label, p.Skipped, p.Error))
		}
		if f := p.Flags(); len(p.Samples) > 0 && len(f) > 0 {
			out = append(out, fmt.Sprintf("%s: %s", p.Label, join(f)))
		}
	}
	if total := t.SessionMs(); t.ID == "replay" && total > 0 {
		out = append(out, fmt.Sprintf("whole session: %.1f s of requests", total/1000))
	}
	if t.Note != "" {
		out = append(out, t.Note)
	}
	return out
}
