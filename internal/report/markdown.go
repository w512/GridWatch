package report

import (
	"fmt"
	"io"
	"strings"
)

// Server answers end up in reports: keep them from becoming markup.
var mdEscape = strings.NewReplacer("|", `\|`, "<", "&lt;", ">", "&gt;", "\n", " ", "\r", " ", "`", "'", "[", `\[`)

// WriteMarkdown writes a short summary for an issue or a letter.
func WriteMarkdown(w io.Writer, inputs []Input) error {
	p, err := buildPage(inputs)
	if err != nil {
		return err
	}
	var b strings.Builder
	esc := mdEscape.Replace
	row := func(cells []string) { b.WriteString("| " + strings.Join(cells, " | ") + " |\n") }
	head := func(names []string) {
		escaped, rule := make([]string, len(names)), make([]string, len(names))
		for i, n := range names {
			escaped[i], rule[i] = esc(n), "--:"
		}
		rule[0] = "---"
		row(escaped)
		row(rule)
	}
	text := func(c cell) string {
		switch {
		case c.Best:
			return "**" + esc(c.Text) + "**"
		case c.Ratio != "":
			return esc(c.Text) + " (" + c.Ratio + ")"
		}
		return esc(c.Text)
	}
	list := func(items []string) {
		for _, s := range items {
			fmt.Fprintf(&b, "- %s\n", esc(s))
		}
		if len(items) > 0 {
			b.WriteString("\n")
		}
	}

	// Every title starts with the program's name; the link goes on it.
	fmt.Fprintf(&b, "# [GridWatch](https://github.com/w512/GridWatch)%s\n\n", esc(strings.TrimPrefix(p.Title, "GridWatch")))
	for _, r := range p.Runs {
		if p.Compare {
			fmt.Fprintf(&b, "**%s**\n\n", esc(r.Label))
		}
		var items []string
		for _, f := range r.Facts {
			items = append(items, f.Name+": "+f.Value)
		}
		list(items)
		list(r.Warnings)
	}
	if p.Note != "" {
		fmt.Fprintf(&b, "%s\n\n", p.Note)
	}
	list(p.Notices)

	if len(p.Headlines) > 0 {
		b.WriteString("## Main figures\n\n")
		names := []string{"figure"}
		for _, r := range p.Runs {
			names = append(names, r.Label)
		}
		head(names)
		for _, h := range p.Headlines {
			cells := []string{esc(h.Name)}
			for _, c := range h.Cells {
				cells = append(cells, text(c))
			}
			row(cells)
		}
		b.WriteString("\n")
	}
	for _, s := range p.Sections {
		fmt.Fprintf(&b, "## %s\n\n", esc(s.Title))
		for _, t := range s.Tables {
			if t.Caption != "" {
				fmt.Fprintf(&b, "%s\n\n", esc(t.Caption))
			}
			head(t.Head)
			for _, r := range t.Rows {
				cells := make([]string, len(r))
				for i, c := range r {
					cells[i] = text(c)
				}
				row(cells)
			}
			b.WriteString("\n")
		}
		list(s.Notes)
	}
	_, err = io.WriteString(w, strings.TrimRight(b.String(), "\n")+"\n")
	return err
}
