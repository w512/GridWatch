package report

import (
	_ "embed"
	"html/template"
	"io"
)

//go:embed report.html.tmpl
var htmlSource string

var htmlTemplate = template.Must(template.New("report").Parse(htmlSource))

// WriteHTML writes one self-contained page: a report for one run, a comparison
// for several. It loads nothing from anywhere.
func WriteHTML(w io.Writer, inputs []Input) error {
	p, err := buildPage(inputs)
	if err != nil {
		return err
	}
	return htmlTemplate.Execute(w, p)
}
