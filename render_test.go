package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestResourceCell(t *testing.T) {
	s := style{ascii: true, threshold: 80}
	cases := []struct {
		r          Resource
		usageKnown bool
		want       string
	}{
		{Resource{Allocatable: 100, Used: 0, HasUsage: true}, true, "----------   0%"},
		{Resource{Allocatable: 100, Used: 1, HasUsage: true}, true, "=---------   1%"},
		{Resource{Allocatable: 100, Used: 50, HasUsage: true}, true, "=====-----  50%"},
		{Resource{Allocatable: 100, Used: 250, HasUsage: true}, true, "========== 250%"},
		{Resource{Allocatable: 100, Requested: 40}, false, "====------  40%"},
		{Resource{Allocatable: 100, Requested: 40}, true, "----------  n/a"},
	}
	for _, c := range cases {
		if got := s.resourceCell(c.r, c.usageKnown, 10); got != c.want {
			t.Errorf("resourceCell(%+v, %v) = %q, want %q", c.r, c.usageKnown, got, c.want)
		}
	}
}

func testSnapshot() Snapshot {
	return Snapshot{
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
}

func TestRender(t *testing.T) {
	var out bytes.Buffer
	render(&out, testSnapshot(), style{ascii: true, threshold: 80})
	want := strings.Join([]string{
		"NODE    PODS                             CPU                   MEMORY",
		"node-1  ====================  30   75%   =============-  90%   =======-------  50%   ! MemoryPressure, cpu high",
		"n2      =======               10   25%   ===-----------  20%   ====----------  30%   cordoned",
		"",
		"40 pods on 2 nodes - 1 node under pressure",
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
	render(&out, snap, style{ascii: true, threshold: 80})
	want := strings.Join([]string{
		"NODE  PODS                            CPU REQUESTS          MEMORY REQUESTS",
		"a     ====================  1  100%   ======--------  40%   =-------------  10%",
		"",
		"1 pod on 1 node - no node under pressure",
		"no usage data, bars show requests (metrics API: not found)",
		"",
	}, "\n")
	if got := out.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderMarksNodeWithoutReading(t *testing.T) {
	snap := testSnapshot()
	snap.UsageSource = "kubelet"
	snap.UsageNote = "no kubelet reading for 1 of 2 nodes: node n2: forbidden"
	snap.Nodes[1].CPU.HasUsage, snap.Nodes[1].Memory.HasUsage = false, false
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	for _, want := range []string{
		"n2      =======               10   25%   --------------  n/a   --------------  n/a   cordoned\n",
		"\nusage read from the kubelets\nno kubelet reading for 1 of 2 nodes: node n2: forbidden\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("got:\n%s\nwant part:\n%s", out.String(), want)
		}
	}
}

func TestRenderNarrowsBarsToFitTerminal(t *testing.T) {
	for termWidth, want := range map[int]string{
		60:  "n2      ===         10   25%   ==------  20%   ==------  30%   cordoned\n",
		200: "n2      =======               10   25%   ===-----------  20%   ====----------  30%   cordoned\n",
	} {
		var out bytes.Buffer
		render(&out, testSnapshot(), style{ascii: true, termWidth: termWidth, threshold: 80})
		if !strings.Contains(out.String(), want) {
			t.Errorf("terminal width %d: got\n%s", termWidth, out.String())
		}
	}
}

func TestRenderNoNodes(t *testing.T) {
	var out bytes.Buffer
	render(&out, Snapshot{}, style{threshold: 80})
	if got := out.String(); got != "No nodes found.\n" {
		t.Fatalf("got %q", got)
	}
}

func TestColorOnlyWhenEnabled(t *testing.T) {
	hot := Resource{Allocatable: 100, Used: 90, HasUsage: true}
	if got := (style{threshold: 80}).resourceCell(hot, true, 4); strings.Contains(got, "\x1b") {
		t.Fatalf("plain style emitted an escape code: %q", got)
	}
	if got := (style{threshold: 80, color: true}).resourceCell(hot, true, 4); !strings.Contains(got, ansiRed) {
		t.Fatalf("load over the threshold is not red: %q", got)
	}
}

func TestBarThickness(t *testing.T) {
	half := Resource{Allocatable: 100, Used: 50, HasUsage: true}
	for bar, want := range map[string]string{
		"":       "━━──  50%",
		"thin":   "━━──  50%",
		"medium": "▄▄▁▁  50%",
		"thick":  "██░░  50%",
	} {
		if got := (style{bar: bar, threshold: 80}).resourceCell(half, true, 4); got != want {
			t.Errorf("bar %q: got %q, want %q", bar, got, want)
		}
	}
	if got := (style{bar: "thick", ascii: true, threshold: 80}).resourceCell(half, true, 4); got != "==--  50%" {
		t.Errorf("--ascii must win over --bar: got %q", got)
	}
}
