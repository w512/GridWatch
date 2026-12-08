package report

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// Num formats a measurement, or "–" when there is none.
func Num(v float64) string {
	switch {
	case v <= 0:
		return "–"
	case v < 100:
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

func join(s []string) string { return strings.Join(s, "; ") }

func ratioOf(v, of float64) float64 {
	if v <= 0 || of <= 0 {
		return 0
	}
	return v / of
}

func percent(v, of float64) string {
	if r := ratioOf(v, of); r > 0 {
		return asPercent(r)
	}
	return "–"
}

// WriteText prints the run as plain tables: medians, client side unless marked.
func (r *Run) WriteText(w io.Writer) {
	fmt.Fprintf(w, "%s  %s  model %s  suite %s ×%d\n", r.Target.Name, r.Target.URL, r.ModelName(), r.Suite, r.Repeat)
	if g := r.GPU; g != nil {
		fmt.Fprintf(w, "GPU  %s  (%s)\n", g.Name, g.Source)
	}
	for _, t := range r.Tests {
		fmt.Fprintf(w, "\n%s\n", t.Title)
		writeTable(w, tableOf(t, "point", info(t.ID).columns))
		for _, n := range t.notes() {
			fmt.Fprintln(w, "  "+n)
		}
		if g := tableOf(t, "GPU", gpuColumns); len(g.rows) > 0 {
			fmt.Fprintln(w)
			writeTable(w, g)
		}
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, s := range r.Warnings {
			fmt.Fprintln(w, "  "+s)
		}
	}
}

func writeTable(w io.Writer, t table) {
	if len(t.rows) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	for _, row := range append([][]string{t.head}, t.rows...) {
		fmt.Fprintln(tw, strings.Join(row, "\t")+"\t")
	}
	tw.Flush()
}
