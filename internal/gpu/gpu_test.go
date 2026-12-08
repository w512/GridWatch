package gpu

import (
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	n, err := parse("0, NVIDIA GeForce RTX 4090, 62.50, 71, 2610, 14001, 98, 21721, 24467, Active, Not Active")
	if err != nil || n.PowerW != 62.5 || n.TempC != 71 || n.CoreMHz != 2610 || n.VRAMTotalMB != 24467 || !n.Throttled {
		t.Errorf("nvidia: %+v %v", n, err)
	}
	if n, err = parse("1, Old card, [N/A], 40, 300, 405, 0, 10, 8000"); err != nil || n.PowerW != 0 || n.Index != 1 {
		t.Errorf("nvidia without power: %+v %v", n, err)
	}
	a, err := parse("amd,0,Radeon Pro W7800,215000000,64000,2200000000,1124000000,99,1073741824,34342961152")
	if err != nil || a.PowerW != 215 || a.TempC != 64 || a.CoreMHz != 2200 || a.VRAMUsedMB != 1024 {
		t.Errorf("amd: %+v %v", a, err)
	}
	if a, err = parse("amd,0,Sleeping card,,,,,,27947008,34342961152"); err != nil || a.PowerW != 0 || a.VRAMTotalMB == 0 {
		t.Errorf("sleeping amd: %+v %v", a, err)
	}
	m, err := parse(`{"gpu_power":18.5,"gpu_ram_power":1.5,"gpu_freq_mhz":1380,"gpu_active_ratio":0.97,"gpu_mem_in_use":1073741824,` +
		`"temp":{"cpu_temp_avg":50,"gpu_temp_avg":62.5},"memory":{"ram_total":25769803776},"soc":{"chip_name":"Apple M4 Pro"},"fans":[]}`)
	if err != nil || m.Name != "Apple M4 Pro" || m.PowerW != 20 || m.TempC != 62.5 || m.CoreMHz != 1380 || m.UtilPct != 97 ||
		m.VRAMUsedMB != 1024 || m.VRAMTotalMB != 24576 || m.Index != 0 {
		t.Errorf("macmon: %+v %v", m, err)
	}
	if _, err = parse("command not found"); err == nil {
		t.Error("noise must not parse")
	}
}

func TestCollectTakesTheLargestCard(t *testing.T) {
	lines := "amd,1,small,,,,,,0,536870912\namd,0,big,,,,,,0,34342961152\n"
	for _, tc := range []struct {
		index int
		want  string
	}{{-1, "big"}, {1, "small"}} {
		s := &Sampler{ready: make(chan struct{})}
		start := time.Unix(100, 0)
		now := start
		err := s.collect(strings.NewReader(strings.Repeat(lines, 3)), tc.index, func() time.Time {
			now = now.Add(time.Second)
			return now
		})
		if err != nil {
			t.Fatal(err)
		}
		last, _ := s.Latest()
		if last.Name != tc.want || len(s.readings) != 3 {
			t.Errorf("index %d: %q, %d readings", tc.index, last.Name, len(s.readings))
		}
		if got := s.Between(s.readings[0].At, now); len(got) != 2 {
			t.Errorf("between: %d readings", len(got))
		}
	}
}

func TestCommand(t *testing.T) {
	argv, index, err := command("ssh://me@box:2222?gpu=1")
	if err != nil || index != 1 || strings.Join(argv, " ") != "ssh -o BatchMode=yes -o ConnectTimeout=10 -p 2222 -- me@box sh -s" {
		t.Errorf("%q %d %v", argv, index, err)
	}
	for _, bad := range []string{"", "box", "http://box", "ssh://", "ssh://box/path", "ssh://box?gpu=x"} {
		if _, _, err := command(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestSummarise(t *testing.T) {
	st := Summarise([]Reading{{PowerW: 50, TempC: 60, CoreMHz: 2000}, {TempC: 70}, {PowerW: 70, TempC: 65, CoreMHz: 1000, Throttled: true}})
	if st.N != 3 || st.PowerW != 60 || st.TempMaxC != 70 || st.CoreMHz != 1500 || !st.Throttled {
		t.Errorf("%+v", st)
	}
}
