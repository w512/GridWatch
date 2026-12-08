// Package gpu samples a graphics card while a run goes on: power, temperature,
// clocks, load and memory. It runs nvidia-smi or macmon, or reads sysfs, on this
// machine or over SSH.
package gpu

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed sample.sh
var script string

// Reading is the state of one GPU at a moment. Zero means unknown.
type Reading struct {
	At          time.Time
	Index       int
	Name        string
	PowerW      float64
	TempC       float64
	CoreMHz     float64
	MemMHz      float64
	UtilPct     float64
	VRAMUsedMB  float64
	VRAMTotalMB float64
	Throttled   bool // the driver reports a thermal slowdown
}

// Source is where readings come from.
type Source interface {
	// Describe says where the readings are taken: "local" or an SSH address.
	Describe() string
	// Between returns the readings after from, up to and including to.
	Between(from, to time.Time) []Reading
	Latest() (Reading, bool)
}

// macmon is the part of "macmon pipe" output that matters.
type macmon struct {
	GPUPower    float64 `json:"gpu_power"`
	GPURAMPower float64 `json:"gpu_ram_power"`
	GPUFreqMHz  float64 `json:"gpu_freq_mhz"`
	GPUActive   float64 `json:"gpu_active_ratio"` // 0 to 1
	GPUMemory   float64 `json:"gpu_mem_in_use"`   // bytes
	Temp        struct {
		GPU float64 `json:"gpu_temp_avg"`
	} `json:"temp"`
	Memory struct {
		Total float64 `json:"ram_total"` // shared with the CPU
	} `json:"memory"`
	SoC struct {
		Chip string `json:"chip_name"`
	} `json:"soc"`
}

// parse reads a line of sample.sh.
func parse(line string) (Reading, error) {
	if strings.HasPrefix(line, "{") {
		var m macmon
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			return Reading{}, fmt.Errorf("macmon output: %w", err)
		}
		const mib = 1 << 20
		return Reading{Name: m.SoC.Chip, PowerW: m.GPUPower + m.GPURAMPower, TempC: m.Temp.GPU, CoreMHz: m.GPUFreqMHz,
			UtilPct: 100 * m.GPUActive, VRAMUsedMB: m.GPUMemory / mib, VRAMTotalMB: m.Memory.Total / mib}, nil
	}
	f := strings.Split(line, ",")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	num := func(s string) float64 {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v < 0 {
			return 0 // "[N/A]" or empty
		}
		return v
	}
	var r Reading
	var index string
	switch {
	case len(f) == 10 && f[0] == "amd":
		const mib = 1 << 20
		index = f[1]
		r = Reading{Name: f[2], PowerW: num(f[3]) / 1e6, TempC: num(f[4]) / 1e3, CoreMHz: num(f[5]) / 1e6,
			MemMHz: num(f[6]) / 1e6, UtilPct: num(f[7]), VRAMUsedMB: num(f[8]) / mib, VRAMTotalMB: num(f[9]) / mib}
	case len(f) == 9 || len(f) == 11:
		index = f[0]
		r = Reading{Name: f[1], PowerW: num(f[2]), TempC: num(f[3]), CoreMHz: num(f[4]), MemMHz: num(f[5]),
			UtilPct: num(f[6]), VRAMUsedMB: num(f[7]), VRAMTotalMB: num(f[8])}
		if len(f) == 11 {
			r.Throttled = f[9] == "Active" || f[10] == "Active"
		}
	default:
		return Reading{}, fmt.Errorf("unexpected line %q", line)
	}
	n, err := strconv.Atoi(index)
	if err != nil {
		return Reading{}, fmt.Errorf("unexpected line %q", line)
	}
	r.Index = n
	return r, nil
}

// Sampler collects the readings of one GPU.
type Sampler struct {
	where  string
	cancel context.CancelFunc
	done   chan struct{} // closed when the command has ended
	ready  chan struct{} // closed at the first kept reading

	mu       sync.Mutex
	readings []Reading
	err      error
}

// command turns a spec into the process that runs the script, and the wanted
// GPU index, or -1 for the one with the most memory.
func command(spec string) (argv []string, index int, err error) {
	if spec == "local" {
		return []string{"sh", "-s"}, -1, nil
	}
	bad := fmt.Errorf("gpu must be local, none or ssh://[user@]host[:port][?gpu=N], got %q", spec)
	u, err := url.Parse(spec)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
		return nil, 0, bad
	}
	index = -1
	if v := u.Query().Get("gpu"); v != "" {
		if index, err = strconv.Atoi(v); err != nil || index < 0 {
			return nil, 0, bad
		}
	}
	host := u.Hostname()
	if u.User != nil {
		host = u.User.Username() + "@" + host
	}
	argv = []string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if p := u.Port(); p != "" {
		argv = append(argv, "-p", p)
	}
	// "--" keeps a host that starts with a dash from being read as an option.
	return append(argv, "--", host, "sh -s"), index, nil
}

// Start begins sampling and returns once the first reading has arrived.
func Start(ctx context.Context, spec string) (*Sampler, error) {
	argv, index, err := command(spec)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(script)
	cmd.WaitDelay = time.Second
	var stderr tail
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	where, _, _ := strings.Cut(spec, "?")
	s := &Sampler{where: where, cancel: cancel, done: make(chan struct{}), ready: make(chan struct{})}
	go func() {
		defer close(s.done)
		readErr := s.collect(out, index, time.Now)
		waitErr := cmd.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		switch msg := strings.TrimSpace(string(stderr)); {
		case msg != "":
			s.err = errors.New(msg)
		case readErr != nil:
			s.err = readErr
		default:
			s.err = waitErr
		}
	}()
	select {
	case <-s.ready:
		return s, nil
	case <-s.done:
		cancel()
		return nil, fmt.Errorf("no readings: %v", s.Err())
	case <-time.After(20 * time.Second):
		s.Stop()
		return nil, errors.New("no readings within 20 seconds")
	}
}

// collect keeps the readings of one GPU. With index -1 it looks at the first
// round of lines and takes the card with the most memory.
func (s *Sampler) collect(r io.Reader, index int, now func() time.Time) error {
	var round []Reading
	keep := func(v Reading) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.readings = append(s.readings, v); len(s.readings) == 1 {
			close(s.ready)
		}
	}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		v, err := parse(lines.Text())
		if err != nil {
			return err
		}
		v.At = now()
		if index < 0 {
			if !slices.ContainsFunc(round, func(o Reading) bool { return o.Index == v.Index }) {
				round = append(round, v)
				continue
			}
			best := slices.MaxFunc(round, func(a, b Reading) int { return int(a.VRAMTotalMB - b.VRAMTotalMB) })
			index = best.Index
			keep(best)
		}
		if v.Index == index {
			keep(v)
		}
	}
	return lines.Err()
}

// Stop ends the sampling; the readings stay.
func (s *Sampler) Stop() {
	s.cancel()
	<-s.done
}

// Err is why the sampling ended, if it did.
func (s *Sampler) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Describe implements Source.
func (s *Sampler) Describe() string { return s.where }

// Latest implements Source.
func (s *Sampler) Latest() (Reading, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.readings) == 0 {
		return Reading{}, false
	}
	return s.readings[len(s.readings)-1], true
}

// Between implements Source.
func (s *Sampler) Between(from, to time.Time) []Reading {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Slice(s.readings, from, to)
}

// Slice returns a copy of the readings after from, up to and including to, of a
// list in time order.
func Slice(readings []Reading, from, to time.Time) []Reading {
	after := func(t time.Time) int {
		i, _ := slices.BinarySearchFunc(readings, t, func(r Reading, t time.Time) int {
			if r.At.After(t) {
				return 1
			}
			return -1
		})
		return i
	}
	i, j := after(from), after(to)
	if i >= j {
		return nil
	}
	return slices.Clone(readings[i:j])
}

// Stats summarises the readings of a time window.
type Stats struct {
	N         int
	PowerW    float64 // mean
	TempMaxC  float64
	CoreMHz   float64 // mean
	Throttled bool
}

// Summarise averages readings, leaving unknown values out.
func Summarise(readings []Reading) Stats {
	st := Stats{N: len(readings)}
	var power, clock float64
	var np, nc int
	for _, r := range readings {
		if r.PowerW > 0 {
			power, np = power+r.PowerW, np+1
		}
		if r.CoreMHz > 0 {
			clock, nc = clock+r.CoreMHz, nc+1
		}
		st.TempMaxC = max(st.TempMaxC, r.TempC)
		st.Throttled = st.Throttled || r.Throttled
	}
	if np > 0 {
		st.PowerW = power / float64(np)
	}
	if nc > 0 {
		st.CoreMHz = clock / float64(nc)
	}
	return st
}

// tail keeps the end of what a command writes to its error output.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if n := len(*t); n > 500 {
		*t = (*t)[n-500:]
	}
	return len(p), nil
}
