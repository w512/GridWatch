package report

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"
)

// The charts are plain SVG without scripts: colors come from the page's style
// sheet (classes s1–s8, one per run), values from native tooltips and the
// tables next to them.
const (
	chartWidth  = 720
	chartHeight = 230
	marginLeft  = 52
	marginRight = 8
	marginTop   = 18
	marginBase  = 24
)

// scale returns a round upper bound and tick step for values up to top.
func scale(top float64) (bound, step float64) {
	if top <= 0 {
		return 1, 0.25
	}
	raw := top / 4
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step = 10 * mag
	for _, m := range []float64{1, 2, 2.5, 5} {
		if raw <= m*mag {
			step = m * mag
			break
		}
	}
	return step * math.Ceil(top/step-1e-9), step
}

func tick(v float64) string {
	if v >= 10000 {
		return fmt.Sprintf("%gK", v/1000)
	}
	return fmt.Sprintf("%g", math.Round(v*100)/100)
}

type canvas struct {
	strings.Builder
	bound float64
}

func newCanvas(label string, top float64) *canvas {
	c := &canvas{}
	var step float64
	c.bound, step = scale(top)
	fmt.Fprintf(c, `<svg viewBox="0 0 %d %d" role="img" aria-label="%s">`, chartWidth, chartHeight, html.EscapeString(label))
	for i := 0; float64(i)*step <= c.bound*1.001; i++ {
		v := float64(i) * step
		fmt.Fprintf(c, `<line class="grid" x1="%d" x2="%d" y1="%.1f" y2="%.1f"/><text class="axis" x="%d" y="%.1f" text-anchor="end">%s</text>`,
			marginLeft, chartWidth-marginRight, c.y(v), c.y(v), marginLeft-6, c.y(v)+4, tick(v))
	}
	return c
}

func (c *canvas) y(v float64) float64 {
	return marginTop + (chartHeight-marginTop-marginBase)*(1-v/c.bound)
}

func (c *canvas) done() template.HTML {
	c.WriteString(`</svg>`)
	return template.HTML(c.String()) // all text in it is escaped above
}

// barChart draws one group of columns per category, one column per series.
// A value of zero is a gap.
func barChart(label string, categories, names []string, values [][]float64) template.HTML {
	top := 0.0
	for _, s := range values {
		for _, v := range s {
			top = max(top, v)
		}
	}
	if top <= 0 || len(categories) == 0 {
		return ""
	}
	c := newCanvas(label, top)
	n := float64(len(values))
	band := float64(chartWidth-marginLeft-marginRight) / float64(len(categories))
	const gap = 2.0
	width := min(24, (band*0.8-gap*(n-1))/n)
	base := c.y(0)
	for i, category := range categories {
		x := marginLeft + band*float64(i) + (band-(width*n+gap*(n-1)))/2
		for j, s := range values {
			v := s[i]
			if v <= 0 {
				continue
			}
			left := x + float64(j)*(width+gap)
			y := min(c.y(v), base-1)
			r := min(4, width/2, base-y)
			fmt.Fprintf(c, `<path class="bar s%d" d="M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ"><title>%s</title></path>`,
				j+1, left, base, y+r, left, y, left+r, y, left+width-r, left+width, y, left+width, y+r, base,
				html.EscapeString(fmt.Sprintf("%s · %s: %s", names[j], category, Num(v))))
			// With one series and few columns the values fit on the caps.
			if len(values) == 1 && (len(categories) <= 7 || v == top) {
				fmt.Fprintf(c, `<text class="value" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, left+width/2, y-4, Num(v))
			}
		}
		fmt.Fprintf(c, `<text class="axis" x="%.1f" y="%d" text-anchor="middle">%s</text>`,
			marginLeft+band*(float64(i)+0.5), chartHeight-7, html.EscapeString(category))
	}
	return c.done()
}

type xy struct{ x, y float64 }

// thin averages a line into at most n points per its whole span, keeping gaps
// (a zero value, or a pause in the samples).
func thin(points []xy, span float64, n int) [][]xy {
	var lines [][]xy
	var line []xy
	var sumX, sumY, count, last float64
	bucket := -1
	width := span / float64(n)
	flush := func() {
		if count > 0 {
			line = append(line, xy{sumX / count, sumY / count})
		}
		sumX, sumY, count = 0, 0, 0
	}
	cut := func() {
		flush()
		if len(line) > 0 {
			lines = append(lines, line)
		}
		line = nil
	}
	for _, p := range points {
		if p.y <= 0 || (count+float64(len(line)) > 0 && p.x-last > max(5, 3*width)) {
			cut()
		}
		last = p.x
		if p.y <= 0 {
			continue
		}
		if b := int(p.x / max(width, 1e-9)); b != bucket {
			flush()
			bucket = b
		}
		sumX, sumY, count = sumX+p.x, sumY+p.y, count+1
	}
	cut()
	return lines
}

// lineChart draws series over seconds.
func lineChart(label, unit string, names []string, series [][]xy) template.HTML {
	top, span := 0.0, 0.0
	for _, s := range series {
		for _, p := range s {
			top, span = max(top, p.y), max(span, p.x)
		}
	}
	if top <= 0 || span <= 0 {
		return ""
	}
	c := newCanvas(label, top)
	x := func(v float64) float64 { return marginLeft + (chartWidth-marginLeft-marginRight)*v/span }
	clock := func(s float64) string { return fmt.Sprintf("%d:%02d", int(s)/60, int(s)%60) }
	for i := 0; i <= 4; i++ {
		at := span * float64(i) / 4
		anchor := []string{"start", "middle", "middle", "middle", "end"}[i]
		fmt.Fprintf(c, `<text class="axis" x="%.1f" y="%d" text-anchor="%s">%s</text>`, x(at), chartHeight-7, anchor, clock(at))
	}
	for j, s := range series {
		for _, line := range thin(s, span, 360) {
			fmt.Fprintf(c, `<polyline class="line s%d" points="`, j+1)
			for _, p := range line {
				fmt.Fprintf(c, "%.1f,%.1f ", x(p.x), c.y(p.y))
			}
			c.WriteString(`"/>`)
			for _, p := range line {
				fmt.Fprintf(c, `<circle class="dot s%d" cx="%.1f" cy="%.1f" r="4"><title>%s</title></circle>`, j+1, x(p.x), c.y(p.y),
					html.EscapeString(fmt.Sprintf("%s · %s: %s %s", names[j], clock(p.x), Num(p.y), unit)))
			}
		}
	}
	return c.done()
}
