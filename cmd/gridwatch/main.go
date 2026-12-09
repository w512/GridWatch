// Command gridwatch measures local LLM servers through their OpenAI-compatible
// API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/config"
	"github.com/w512/gridwatch/internal/gpu"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
	"github.com/w512/gridwatch/internal/runner"
	"github.com/w512/gridwatch/internal/suite"
	"github.com/w512/gridwatch/internal/tui"
)

var version = "dev"

const usage = `gridwatch measures local LLM servers through their OpenAI-compatible API.

Usage:
  gridwatch bench   [-target NAME | -url URL] [-suite quick|standard|full|LIST] [-headless]
  gridwatch bench   -resume RUN.json            measure what an unfinished run lacks
  gridwatch bench   -resume RUN.json -suite S   add the tests of a larger suite to a run
  gridwatch probe   [-target NAME | -url URL]   one short request: what the server offers
  gridwatch report  [-html] [-md] RUN.json      print a saved run, or write its pages
  gridwatch compare [-out FILE.html] [-md] [NAME=]A.json B.json …
  gridwatch pin     https://host:port           certificate fingerprint for tls_pin
  gridwatch targets                             list targets from the config
  gridwatch version

Run "gridwatch bench -h" for the flags. A URL, API key variable and pin can be
given on the command line instead of a config file.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "gridwatch:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	switch args[0] {
	case "bench":
		return bench(ctx, args[1:])
	case "probe":
		return probe(ctx, args[1:])
	case "pin":
		return pin(ctx, args[1:])
	case "report":
		return showReport(args[1:])
	case "compare":
		return compare(args[1:])
	case "targets":
		return targets(args[1:])
	case "version":
		fmt.Println("gridwatch", version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q (see gridwatch help)", args[0])
}

type targetFlags struct {
	config, target, url, model, keyEnv, pin, class, gpu string
	insecure                                            bool
}

func (f *targetFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.config, "config", "", "config file (default ./gridwatch.yaml, then ~/.config/gridwatch/config.yaml)")
	fs.StringVar(&f.target, "target", "", "target name from the config")
	fs.StringVar(&f.url, "url", "", "base URL, e.g. http://127.0.0.1:8080/v1")
	fs.StringVar(&f.model, "model", "", "model id to request")
	fs.StringVar(&f.keyEnv, "api-key-env", "", "environment variable holding the API key")
	fs.StringVar(&f.pin, "pin", "", "SHA-256 fingerprint of the server certificate")
	fs.BoolVar(&f.insecure, "insecure", false, "do not verify TLS (recorded in the report)")
	fs.StringVar(&f.gpu, "gpu", "", "sample the card: local, ssh://[user@]host[:port][?gpu=N] or none")
	fs.StringVar(&f.class, "class", "", "GridCore request class: interactive, background or batch")
}

type resolved struct {
	client  *client.Client
	target  report.Target
	context int
	gpu     string // empty: do not sample
}

func (f *targetFlags) resolve() (*resolved, error) {
	cfg, err := config.Load(config.Find(f.config))
	if err != nil {
		return nil, err
	}
	var t config.Target
	name := f.target
	switch {
	case name != "" && f.url != "":
		return nil, errors.New("give either -target or -url, not both")
	case name != "":
		var ok bool
		if t, ok = cfg.Targets[name]; !ok {
			return nil, fmt.Errorf("no target %q in %q (have: %s)", name, cfg.Path, strings.Join(cfg.Names(), ", "))
		}
	case f.url != "":
		t.URL, name = f.url, "adhoc"
	default:
		return nil, errors.New("give -target NAME or -url URL")
	}
	if f.model != "" {
		t.Model = f.model
	}
	if f.keyEnv != "" {
		t.APIKeyEnv = f.keyEnv
	}
	if f.pin != "" {
		t.TLSPin = f.pin
	}
	t.Insecure = t.Insecure || f.insecure
	key, err := cfg.Key(t.APIKeyEnv)
	if err != nil {
		return nil, err
	}
	o := client.Options{BaseURL: t.URL, APIKey: key, Model: t.Model, Pin: t.TLSPin, Insecure: t.Insecure && t.TLSPin == ""}
	switch f.class {
	case "":
	case "interactive", "background", "batch":
		o.Headers = map[string]string{client.ClassHeader: f.class}
	default:
		return nil, fmt.Errorf("unknown class %q", f.class)
	}
	c, err := client.New(o)
	if err != nil {
		return nil, err
	}
	tls := "system"
	switch {
	case strings.HasPrefix(t.URL, "http://"):
		tls = "none"
	case t.TLSPin != "":
		tls = "pinned"
	case t.Insecure:
		tls = "NOT VERIFIED"
	}
	if f.gpu != "" {
		t.GPU = f.gpu
	}
	if t.GPU == "none" {
		t.GPU = ""
	}
	return &resolved{client: c, context: t.Context, gpu: t.GPU,
		target: report.Target{Name: name, URL: c.SafeURL(), Model: t.Model, Class: f.class, TLS: tls, Notes: t.Notes}}, nil
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func bench(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	var tf targetFlags
	tf.register(fs)
	preset := fs.String("suite", "quick", "quick, standard, full or a list of tests: prefill,decode,spec,cache,vision,tools,concurrency,replay,slots,contention,idle,thermal")
	repeat := fs.Int("repeat", 3, "measured repetitions of every point")
	ctxTokens := fs.Int("ctx", 0, "context tokens per request, if the server does not report it")
	out := fs.String("out", "runs", "directory for the JSON report")
	headless := fs.Bool("headless", false, "plain log instead of the terminal UI")
	pause := fs.Duration("pause", time.Second, "pause between requests")
	timeout := fs.Duration("timeout", 20*time.Minute, "limit for one request")
	resume := fs.String("resume", "", "continue an unfinished run: its JSON report, which is updated in place")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *repeat < 1 {
		return errors.New("-repeat must be at least 1")
	}
	var prior *report.Run
	if *resume != "" {
		var err error
		if prior, err = report.Load(*resume); err != nil {
			return err
		}
		given := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
		for _, name := range []string{"repeat", "ctx", "out"} {
			if given[name] {
				return fmt.Errorf("-%s comes from the saved run, do not give it with -resume", name)
			}
		}
		*repeat = prior.Repeat
		if !given["suite"] {
			*preset = prior.Suite
		} else if err := suite.Extends(*preset, prior.Suite); err != nil {
			return err
		}
		if tf.target == "" && tf.url == "" {
			if prior.Target.Name == "adhoc" {
				tf.url = prior.Target.URL
			} else {
				tf.target = prior.Target.Name
			}
		}
		if tf.class == "" {
			tf.class = prior.Target.Class
		}
		if tf.model == "" {
			tf.model = prior.Target.Model
		}
	}
	tests, err := suite.Select(*preset)
	if err != nil {
		return err
	}
	if prior != nil && prior.Unfinished(len(tests)) == 0 {
		return fmt.Errorf("%s: every test is finished, nothing to resume", *resume)
	}
	r, err := tf.resolve()
	if err != nil {
		return err
	}
	if prior != nil {
		was, now := prior.Target, r.target
		if was.URL != now.URL || was.Model != now.Model || was.Class != now.Class {
			return fmt.Errorf("the saved run measured %s (model %q, class %q), not %s (model %q, class %q)",
				was.URL, was.Model, was.Class, now.URL, now.Model, now.Class)
		}
		r.context = prior.Server.Context
	}
	if *ctxTokens > 0 {
		r.context = *ctxTokens
	}
	path := filepath.Join(*out, fmt.Sprintf("run-%s-%s.json", unsafeName.ReplaceAllString(r.target.Name, "_"), time.Now().Format("20060102-150405")))
	if prior != nil {
		path = *resume
	}
	opts := runner.Options{
		Resume: prior,
		Client: r.client, Target: r.target, Version: version, Suite: *preset, Tests: tests,
		Repeat: *repeat, Context: r.context, Pause: *pause, Timeout: *timeout, Out: path,
	}
	if r.gpu != "" {
		// A run is worth having without the card's numbers too.
		if sampler, err := gpu.Start(ctx, r.gpu); err != nil {
			fmt.Fprintf(os.Stderr, "gridwatch: not sampling the GPU (%s): %v\n", r.gpu, err)
		} else {
			defer sampler.Stop()
			opts.GPU = sampler
		}
	}
	run := runner.New(opts)
	var result *report.Run
	if *headless || !isTerminal(os.Stdout) {
		result, err = headlessRun(ctx, run)
	} else {
		result, err = tui.Bench(ctx, run, opts)
	}
	if result != nil && len(result.Tests) > 0 {
		fmt.Println()
		result.WriteText(os.Stdout)
		fmt.Println("\nsaved", path)
		pages, pageErr := writePages(path, []report.Input{{Run: result}}, true, true)
		for _, f := range pages {
			fmt.Println("saved", f)
		}
		if pageErr != nil && err == nil {
			err = pageErr
		}
		if result.Unfinished(len(tests)) > 0 {
			fmt.Printf("continue with: gridwatch bench -resume %s\n", path)
		}
	}
	return err
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func headlessRun(ctx context.Context, run *runner.Runner) (*report.Run, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range run.Events() {
			switch e.Kind {
			case suite.TestStarted:
				fmt.Println("==", e.Test)
			case suite.SampleDone:
				s := e.Sample
				rep := fmt.Sprintf("%d/%d", e.Rep, e.Reps)
				if e.Reps == 0 { // as many as fit into a period
					rep = fmt.Sprint(e.Rep)
				}
				fmt.Printf("  %-6s %s  prompt %d  cached %d  ttft %s ms  prefill %s  decode %s  total %s t/s", e.Point, rep,
					s.PromptTokens, s.CachedTokens, report.Num(s.TTFTms), report.Num(s.PrefillTPS), report.Num(s.DecodeTPS), report.Num(s.AggregateTPS))
				if s.DraftN > 0 {
					fmt.Printf("  drafts %d/%d", s.DraftAccepted, s.DraftN)
				}
				fmt.Println()
			case suite.Message:
				fmt.Println("  " + e.Text)
			}
		}
	}()
	result, err := run.Run(ctx)
	<-done
	return result, err
}

func probe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	var tf targetFlags
	tf.register(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	r, err := tf.resolve()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	fmt.Printf("target    %s  %s  (TLS: %s)\n", r.target.Name, r.target.URL, r.target.TLS)
	if models, err := r.client.Models(ctx); err != nil {
		fmt.Println("models    unavailable:", err)
	} else {
		fmt.Println("models   ", strings.Join(models, ", "))
	}
	if p, err := r.client.Props(ctx); err != nil || p.ContextPerSlot == 0 {
		fmt.Println("props     not a llama-server /props")
	} else {
		fmt.Printf("props     %s, context %d per slot, %d slots, build %s\n", p.Model, p.ContextPerSlot, p.Slots, p.Build)
	}
	res, err := r.client.Chat(ctx, client.Request{
		User: prompt.Build(prompt.Default, 0, uint64(time.Now().UnixNano()), 0, "Count from 1 to 30."), MaxTokens: 64}, nil)
	if err != nil {
		return err
	}
	s := suite.Measure(res, 64, false)
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	if r.gpu != "" {
		if sampler, err := gpu.Start(ctx, r.gpu); err != nil {
			fmt.Println("gpu       unavailable:", err)
		} else {
			g, _ := sampler.Latest()
			sampler.Stop()
			fmt.Printf("gpu       %s, %s W, %s °C, memory %.1f of %.1f GB\n", g.Name, report.Num(g.PowerW), report.Num(g.TempC),
				g.VRAMUsedMB/1024, g.VRAMTotalMB/1024)
		}
	}
	fmt.Println("served   ", res.Model)
	fmt.Printf("usage     %s (prompt %d, completion %d)\n", yes(res.Usage != nil), s.PromptTokens, s.CompletionTokens)
	fmt.Printf("timings   %s\n", yes(res.Timings != nil))
	fmt.Printf("reasoning %s\n", yes(res.Reasoning != ""))
	fmt.Printf("speed     ttft %s ms, decode %s t/s, %d chunks\n", report.Num(s.TTFTms), report.Num(s.DecodeTPS), len(res.TokenTimes))
	return nil
}

func pin(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: gridwatch pin https://host:port")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := client.FetchCertificate(ctx, args[0])
	if err != nil {
		return err
	}
	fmt.Printf("subject  %s\nexpires  %s\ntls_pin  %q\n", c.Subject, c.NotAfter, c.Pin)
	fmt.Println("\nTrust this only if you fetched it over a network you control.")
	return nil
}

func targets(args []string) error {
	fs := flag.NewFlagSet("targets", flag.ContinueOnError)
	path := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	cfg, err := config.Load(config.Find(*path))
	if err != nil {
		return err
	}
	if len(cfg.Targets) == 0 {
		return errors.New("no targets: copy gridwatch.example.yaml to gridwatch.yaml")
	}
	for _, n := range cfg.Names() {
		fmt.Printf("%-20s %s  %s\n", n, cfg.Targets[n].URL, cfg.Targets[n].Notes)
	}
	return nil
}
