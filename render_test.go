package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestBar(t *testing.T) {
	s := style{ascii: true, threshold: 80}
	cases := []struct {
		load, tick int
		hasTick    bool
		want       string
	}{
		{0, 0, false, "----------"},
		{1, 0, false, "#---------"},
		{50, 0, false, "#####-----"},
		{100, 0, false, "##########"},
		{250, 0, false, "##########"},
		{50, 80, true, "#####---|-"},
		{90, 30, true, "###|#####-"},
		{50, 100, true, "#####----|"},
		{50, 400, true, "#####----|"},
		{5, 3, true, "#|--------"},
		{0, 3, true, "|---------"},
	}
	for _, c := range cases {
		if got := s.bar(c.load, c.tick, c.hasTick, 10); got != c.want {
			t.Errorf("bar(%d, %d, %v) = %q, want %q", c.load, c.tick, c.hasTick, got, c.want)
		}
	}
}

func TestRender(t *testing.T) {
	snap := Snapshot{
		UsageSource: "metrics-server",
		Nodes: []Node{
			{Name: "node-1", Ready: true, Running: 30, Assigned: 30, PodCapacity: 110, Conditions: []string{"MemoryPressure"},
				CPU:    Resource{Allocatable: 1000, Requested: 800, Used: 900, HasUsage: true},
				Memory: Resource{Allocatable: 1000, Requested: 700, Used: 500, HasUsage: true}},
			{Name: "n2", Ready: true, Cordoned: true, Running: 10, Assigned: 10, PodCapacity: 110,
				CPU:    Resource{Allocatable: 1000, Requested: 500, Used: 200, HasUsage: true},
				Memory: Resource{Allocatable: 1000, Requested: 500, Used: 300, HasUsage: true}},
		},
	}
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, barWidth: 10, threshold: 80})
	want := strings.Join([]string{
		"NODE    PODS               CPU              MEMORY",
		"node-1  30   75% ########  ########|-  90%  #####--|--  50%  ! MemoryPressure, cpu high",
		"n2      10   25% ###       ##---|----  20%  ###--|----  30%  cordoned",
		"",
		"40 pods on 2 nodes - 1 node under pressure",
		"# used  | requested  (usage from metrics-server)",
		"",
	}, "\n")
	if got := out.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderWithoutUsageShowsRequests(t *testing.T) {
	snap := Snapshot{
		UsageNote: "no usage data, bars show requests (metrics API: not found)",
		Nodes: []Node{{Name: "a", Ready: true, Running: 1, Assigned: 1, PodCapacity: 110,
			CPU:    Resource{Allocatable: 1000, Requested: 400},
			Memory: Resource{Allocatable: 1000, Requested: 100}}},
	}
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, barWidth: 10, threshold: 80})
	want := strings.Join([]string{
		"NODE  PODS              CPU REQUESTS     MEMORY REQUESTS",
		"a     1  100% ########  ####------  40%  #---------  10%",
		"",
		"1 pod on 1 node - no node under pressure",
		"# requested",
		"no usage data, bars show requests (metrics API: not found)",
		"",
	}, "\n")
	if got := out.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderNoNodes(t *testing.T) {
	var out bytes.Buffer
	render(&out, Snapshot{}, style{barWidth: 10, threshold: 80})
	if got := out.String(); got != "No nodes found.\n" {
		t.Fatalf("got %q", got)
	}
}

func TestColorOnlyWhenEnabled(t *testing.T) {
	if got := (style{threshold: 80}).bar(50, 0, false, 4); strings.Contains(got, "\x1b") {
		t.Fatalf("plain style emitted an escape code: %q", got)
	}
	if got := (style{threshold: 80, color: true}).bar(90, 0, false, 4); !strings.Contains(got, ansiRed) {
		t.Fatalf("load over the threshold is not red: %q", got)
	}
}

func TestRenderMarksNodeWithoutReading(t *testing.T) {
	snap := Snapshot{
		UsageSource: "metrics-server",
		UsageNote:   "metrics-server has no reading for 1 of 1 nodes",
		Nodes: []Node{{Name: "a", Ready: true, Running: 1, Assigned: 1, PodCapacity: 110,
			CPU:    Resource{Allocatable: 1000, Requested: 400},
			Memory: Resource{Allocatable: 1000, Requested: 100}}},
	}
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, barWidth: 10, threshold: 80})
	if want := "a     1  100% ########  ----|-----  n/a  -|--------  n/a\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("got:\n%s\nwant line:\n%s", out.String(), want)
	}
}

func TestRenderNarrowsBarsToFitTerminal(t *testing.T) {
	node := Node{Name: strings.Repeat("n", 44), Ready: true, Running: 1, Assigned: 1, PodCapacity: 110,
		CPU: Resource{Allocatable: 1000, Requested: 400}, Memory: Resource{Allocatable: 1000, Requested: 100}}
	for termWidth, wantBar := range map[int]string{110: "####------  40%", 130: "########------------  40%", 0: "########------------  40%"} {
		var out bytes.Buffer
		render(&out, Snapshot{Nodes: []Node{node}}, style{ascii: true, barWidth: 20, termWidth: termWidth, threshold: 80})
		if !strings.Contains(out.String(), "  "+wantBar+"  ") {
			t.Errorf("terminal width %d: got\n%s", termWidth, out.String())
		}
	}
}
