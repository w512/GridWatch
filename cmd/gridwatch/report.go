package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/w512/gridwatch/internal/report"
)

// parseMixed parses flags that may stand before, between or after the
// arguments, and returns the arguments.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// writePages writes the HTML and Markdown that belong to a path, whose ".json"
// or ".html" ending is replaced.
func writePages(path string, inputs []report.Input, html, md bool) ([]string, error) {
	base := strings.TrimSuffix(strings.TrimSuffix(path, ".json"), ".html")
	var written []string
	write := func(name string, render func(io.Writer, []report.Input) error) error {
		if name == path && strings.HasSuffix(path, ".json") {
			return fmt.Errorf("%s: would overwrite the run", name)
		}
		f, err := os.Create(name)
		if err != nil {
			return err
		}
		err = render(f, inputs)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			written = append(written, name)
		}
		return err
	}
	if html {
		if err := write(base+".html", report.WriteHTML); err != nil {
			return written, err
		}
	}
	if md {
		if err := write(base+".md", report.WriteMarkdown); err != nil {
			return written, err
		}
	}
	return written, nil
}

func showReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	html := fs.Bool("html", false, "write RUN.html next to the run")
	md := fs.Bool("md", false, "write RUN.md next to the run")
	files, err := parseMixed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return errors.New("usage: gridwatch report [-html] [-md] RUN.json")
	}
	r, err := report.Load(files[0])
	if err != nil {
		return err
	}
	if !*html && !*md {
		r.WriteText(os.Stdout)
		return nil
	}
	written, err := writePages(files[0], []report.Input{{Run: r}}, *html, *md)
	for _, f := range written {
		fmt.Println("saved", f)
	}
	return err
}

func compare(args []string) error {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	out := fs.String("out", "compare.html", "the page to write")
	md := fs.Bool("md", false, "write a Markdown summary next to it")
	files, err := parseMixed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(files) < 2 {
		return errors.New("usage: gridwatch compare [-out FILE.html] [-md] [NAME=]A.json B.json …")
	}
	if !strings.HasSuffix(*out, ".html") {
		return errors.New("-out must end in .html")
	}
	var inputs []report.Input
	for _, arg := range files {
		in := report.Input{}
		path := arg
		// NAME=file names a run, unless the whole argument is a file.
		if name, rest, ok := strings.Cut(arg, "="); ok {
			if _, err := os.Stat(arg); err != nil {
				in.Label, path = name, rest
			}
		}
		if in.Run, err = report.Load(path); err != nil {
			return err
		}
		inputs = append(inputs, in)
	}
	written, err := writePages(*out, inputs, true, *md)
	for _, f := range written {
		fmt.Println("saved", f)
	}
	return err
}
