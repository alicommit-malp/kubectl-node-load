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
	snap := testSnapshotWithoutFairPods()
	setFairPods(snap.Nodes)
	return snap
}

func testSnapshotWithoutFairPods() Snapshot {
	return Snapshot{
		UsageSource: "metrics-server",
		Nodes: []Node{
			{Name: "node-1", Role: roleWorker, Cores: 8, MemoryBytes: 16 << 30, Ready: true, Running: 30, Assigned: 30, PodCapacity: 110, Conditions: []string{"MemoryPressure"},
				CPU:    Resource{Allocatable: 1000, Requested: 800, Used: 900, HasUsage: true},
				Memory: Resource{Allocatable: 1000, Requested: 700, Used: 500, HasUsage: true}},
			{Name: "n2", Role: roleBoth, Cores: 4, MemoryBytes: 7<<30 + 1, Ready: true, Running: 10, Assigned: 10, PodCapacity: 110,
				CPU:    Resource{Allocatable: 1000, Requested: 500, Used: 200, HasUsage: true},
				Memory: Resource{Allocatable: 1000, Requested: 500, Used: 300, HasUsage: true}},
		},
	}
}

func TestRender(t *testing.T) {
	var out bytes.Buffer
	render(&out, testSnapshot(), style{ascii: true, threshold: 80})
	want := strings.Join([]string{
		"NODE    ROLE  BALANCE                          PODS       SIZE     CPU                   MEMORY",
		"               fair share v",
		"node-1  w     ============|=         +3 pods   30   75%   8c 16G   =============-  90%   =======-------  50%   ! MemoryPressure, cpu high",
		"n2      cp+w  =========   |          -3 pods   10   25%   4c  8G   ===-----------  20%   ====----------  30%",
		"",
		"40 pods on 2 nodes - pods balanced - 1 node under pressure",
		"",
	}, "\n")
	if got := out.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderUneven(t *testing.T) {
	snap := Snapshot{UsageSource: "metrics-server", Nodes: []Node{
		{Name: "big", Role: roleWorker, Ready: true, PodCapacity: 110, Cores: 8, MemoryBytes: 16 << 30, Running: 30},
		{Name: "full", Role: roleWorker, Ready: true, PodCapacity: 110, Cores: 2, MemoryBytes: 4 << 30, Running: 25},
		{Name: "one", Role: roleWorker, Ready: true, PodCapacity: 110, Cores: 2, MemoryBytes: 4 << 30, Running: 1},
	}}
	setFairPods(snap.Nodes)
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	for _, want := range []string{
		"big   w     ==========  |           -7 pods   30   54%   8c 16G   ",
		"full  w     ============|========  +16 pods   25   45%   2c  4G   ",
		"one   w     =           |           -8 pods    1    2%   2c  4G   ",
		"\n56 pods on 3 nodes - uneven: full has 16 pods more than its share - no node under pressure\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("got:\n%s\nwant part:\n%s", out.String(), want)
		}
	}
}

func TestRenderWithoutUsageShowsRequests(t *testing.T) {
	snap := Snapshot{
		Notes: []string{"no usage data, bars show requests (metrics API: not found)"},
		Nodes: []Node{{Name: "a", Role: roleControlPlane, Cores: 2, MemoryBytes: 4 << 30, Ready: true, Running: 1, Assigned: 1, PodCapacity: 110,
			CPU:    Resource{Allocatable: 1000, Requested: 400},
			Memory: Resource{Allocatable: 1000, Requested: 100}}},
	}
	setFairPods(snap.Nodes)
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	want := strings.Join([]string{
		"NODE  ROLE  BALANCE                       PODS      SIZE    CPU REQ               MEMORY REQ",
		"             fair share v",
		"a     cp    ============|          even   1  100%   2c 4G   ======--------  40%   =-------------  10%",
		"",
		"1 pod on 1 node - pods balanced - usage unknown",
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
	snap.Notes = []string{"no kubelet reading for 1 of 2 nodes: node n2: forbidden"}
	snap.Nodes[1].CPU.HasUsage, snap.Nodes[1].Memory.HasUsage = false, false
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	for _, want := range []string{
		"n2      cp+w  =========   |          -3 pods   10   25%   4c  8G   --------------  n/a   --------------  n/a\n",
		"\nusage read from the kubelets\nno kubelet reading for 1 of 2 nodes: node n2: forbidden\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("got:\n%s\nwant part:\n%s", out.String(), want)
		}
	}
}

func TestRenderNarrowsBarsToFitTerminal(t *testing.T) {
	for termWidth, want := range map[int]string{
		60:  "n2      ===== |     -3 pods   =----  20%   ==---  30%\n",
		200: "n2      cp+w  =========   |          -3 pods   10   25%   4c  8G   ===-----------  20%   ====----------  30%\n",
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

func TestRenderDiskColumn(t *testing.T) {
	snap := testSnapshot()
	snap.Nodes[0].Disk = Resource{Allocatable: 100, Used: 85, HasUsage: true}
	snap.Notes = []string{"no disk reading for 1 of 2 nodes"}
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	want := strings.Join([]string{
		"NODE    ROLE  BALANCE                          PODS       SIZE     CPU                   MEMORY                DISK",
		"               fair share v",
		"node-1  w     ============|=         +3 pods   30   75%   8c 16G   =============-  90%   =======-------  50%   ============--  85%   ! MemoryPressure, cpu high, disk high",
		"n2      cp+w  =========   |          -3 pods   10   25%   4c  8G   ===-----------  20%   ====----------  30%   --------------  n/a",
		"",
		"40 pods on 2 nodes - pods balanced - 1 node under pressure",
		"no disk reading for 1 of 2 nodes",
		"",
	}, "\n")
	if got := out.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestHiddenHint(t *testing.T) {
	for want, h := range map[string]Hidden{
		"": {},
		"hidden: 3 cp nodes (--all shows them, see --help)":                   {ControlPlaneNodes: 3},
		"hidden: 1 DaemonSet pod (--all shows them, see --help)":              {DaemonSetPods: 1},
		"hidden: 1 cp node, 12 DaemonSet pods (--all shows them, see --help)": {ControlPlaneNodes: 1, DaemonSetPods: 12},
	} {
		if got := hiddenHint(h); got != want {
			t.Errorf("hiddenHint(%+v) = %q, want %q", h, got, want)
		}
	}
}

func TestRenderShowsHiddenHint(t *testing.T) {
	snap := testSnapshot()
	snap.Hidden = Hidden{DaemonSetPods: 7}
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	if want := "under pressure\nhidden: 7 DaemonSet pods (--all shows them, see --help)\n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("got:\n%s", out.String())
	}
}

func TestRenderNodeThatTakesNoShare(t *testing.T) {
	snap := testSnapshotWithoutFairPods()
	snap.Nodes[1].Cordoned = true
	setFairPods(snap.Nodes)
	var out bytes.Buffer
	render(&out, snap, style{ascii: true, threshold: 80})
	for _, want := range []string{
		"node-1  w     ============|              even   30   75%   8c 16G   ",
		"n2      cp+w              |          cordoned   10   25%   4c  8G   ===-----------  20%   ====----------  30%\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("got:\n%s\nwant part:\n%s", out.String(), want)
		}
	}
}

func TestSummaryNamesTheNodeWithMostPodsTooMany(t *testing.T) {
	// The tiny node is far over its share in relation, the big one in pods.
	snap := uiSnapshot(uiNode("tiny", roleWorker, 0.5, 2, 4), uiNode("big", roleWorker, 32, 128, 150), uiNode("idle", roleWorker, 32, 128, 60))
	text := strings.Join(renderLines(snap, style{ascii: true, threshold: 80}), "\n")
	if !strings.Contains(text, "uneven: big has 44 pods more than its share") {
		t.Errorf("got:\n%s", text)
	}
}

func TestFewPodsAreNotCalledUneven(t *testing.T) {
	snap := uiSnapshot(uiNode("a", roleWorker, 4, 8, 2), uiNode("b", roleWorker, 4, 8, 1), uiNode("c", roleWorker, 4, 8, 1))
	text := strings.Join(renderLines(snap, style{ascii: true, threshold: 80}), "\n")
	if !strings.Contains(text, "pods balanced") {
		t.Errorf("one pod too many is not uneven:\n%s", text)
	}
}

func TestBookedWarningCarriesItsNumber(t *testing.T) {
	n := uiNode("a", roleWorker, 4, 8, 2)
	n.Memory.Requested = n.Memory.Allocatable * 97 / 100
	text := strings.Join(renderLines(uiSnapshot(n), style{ascii: true, threshold: 80}), "\n")
	if !strings.Contains(text, "! memory 97% booked") {
		t.Errorf("got:\n%s", text)
	}
}

func TestRequestBarsHaveNoTrafficLightColours(t *testing.T) {
	full := Resource{Allocatable: 100, Requested: 95}
	got := (style{color: true, threshold: 80}).resourceCell(full, false, 4)
	for _, code := range []string{ansiRed, ansiYellow, ansiGreen} {
		if strings.Contains(got, code) {
			t.Errorf("a bar of requests is coloured like usage: %q", got)
		}
	}
}

func TestWatchStampIsTheLastLine(t *testing.T) {
	lines := renderLines(testSnapshot(), style{ascii: true, stamp: "14:03:22, every 5s", threshold: 80})
	if lines[len(lines)-1] != "14:03:22, every 5s" {
		t.Errorf("got %q", lines[len(lines)-1])
	}
}

func TestNamesShortenedToFit(t *testing.T) {
	snap := uiSnapshot(
		uiNode("ip-10-0-101-11.eu-central-1.compute.internal", roleWorker, 8, 32, 12),
		uiNode("ip-10-0-102-12.eu-central-1.compute.internal", roleWorker, 8, 32, 40))
	text := strings.Join(renderLines(snap, style{ascii: true, termWidth: 120, threshold: 80}), "\n")
	for _, want := range []string{
		"\nip-10-0-102-12  w  ",
		"uneven: ip-10-0-102-12 has 14 pods more than its share",
		"node names are shortened to fit the terminal, all end in .eu-central-1.compute.internal",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("got:\n%s\nwant part:\n%s", text, want)
		}
	}
	if got := shorten("gke-production-cluster-default-pool-1a2b3c4d-0001", 20, "~"); got != "gke-produc~3c4d-0001" {
		t.Errorf("shorten keeps both ends: got %q", got)
	}
}
