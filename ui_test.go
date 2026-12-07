package main

import (
	"bytes"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// uiNode builds a healthy node with usage readings.
func uiNode(name, role string, cores float64, memGiB int64, running int) Node {
	half := func(total int64) Resource { return Resource{Allocatable: total, Used: total / 2, HasUsage: true} }
	return Node{Name: name, Role: role, Ready: true, Cores: cores, MemoryBytes: memGiB << 30,
		Running: running, Assigned: int64(running), PodCapacity: 110,
		CPU: half(int64(cores * 1000)), Memory: half(memGiB << 30), Disk: half(100 << 30)}
}

func uiSnapshot(nodes ...Node) Snapshot {
	setFairPods(nodes)
	return Snapshot{Nodes: nodes, UsageSource: "metrics-server"}
}

// uiScenarios are cluster shapes that stress the layout.
func uiScenarios() map[string]Snapshot {
	aws := func(i int) string { return fmt.Sprintf("ip-10-0-%d-%d.eu-central-1.compute.internal", 100+i, 10+i) }
	gke := func(i int) string { return fmt.Sprintf("gke-production-cluster-default-pool-1a2b3c4d-%04d", i) }

	var many []Node
	for i := 0; i < 300; i++ {
		many = append(many, uiNode(fmt.Sprintf("node-%03d", i), roleWorker, 8, 32, 10+i%40))
	}
	warned := uiNode("troubled", roleWorker, 8, 32, 20)
	warned.Ready = false
	warned.Cordoned = true
	warned.Conditions = []string{"MemoryPressure", "DiskPressure", "PIDPressure", "NetworkUnavailable"}
	warned.CPU.Used, warned.Memory.Used, warned.Disk.Used = warned.CPU.Allocatable, warned.Memory.Allocatable, warned.Disk.Allocatable
	warned.CPU.Requested, warned.Memory.Requested = warned.CPU.Allocatable, warned.Memory.Allocatable
	warned.Assigned = 110

	overloaded := uiNode("runaway", roleWorker, 2, 4, 30)
	overloaded.CPU.Used = overloaded.CPU.Allocatable * 12
	overloaded.Memory.Used = overloaded.Memory.Allocatable * 3

	noReading := uiNode("silent", roleWorker, 8, 32, 12)
	noReading.CPU.HasUsage, noReading.Memory.HasUsage, noReading.Disk.HasUsage = false, false, false

	requestsOnly := uiSnapshot(uiNode("a", roleWorker, 8, 32, 12), uiNode("b", roleBoth, 8, 32, 30))
	requestsOnly.UsageSource = ""
	for i := range requestsOnly.Nodes {
		requestsOnly.Nodes[i].CPU.HasUsage, requestsOnly.Nodes[i].Memory.HasUsage = false, false
	}

	return map[string]Snapshot{
		"small cluster":       uiSnapshot(uiNode("a", roleWorker, 8, 32, 12), uiNode("b", roleBoth, 4, 16, 30), uiNode("c", roleControlPlane, 4, 16, 3)),
		"single node":         uiSnapshot(uiNode("only", roleBoth, 4, 8, 17)),
		"aws names":           uiSnapshot(uiNode(aws(1), roleWorker, 8, 32, 12), uiNode(aws(2), roleWorker, 8, 32, 40), uiNode(aws(3), roleWorker, 16, 64, 9)),
		"gke names":           uiSnapshot(uiNode(gke(1), roleWorker, 8, 32, 12), uiNode(gke(2), roleWorker, 8, 32, 40)),
		"63 character name":   uiSnapshot(uiNode(strings.Repeat("n", 63), roleWorker, 8, 32, 12), uiNode("short", roleWorker, 8, 32, 5)),
		"253 character name":  uiSnapshot(uiNode(strings.Repeat("abcdefghi.", 25)+"xyz", roleWorker, 8, 32, 12), uiNode("short", roleWorker, 8, 32, 5)),
		"huge machines":       uiSnapshot(uiNode("big", roleWorker, 448, 12288, 9500), uiNode("small", roleWorker, 2, 4, 3)),
		"no pods":             uiSnapshot(uiNode("a", roleWorker, 8, 32, 0), uiNode("b", roleWorker, 8, 32, 0)),
		"no hardware":         uiSnapshot(uiNode("virtual", roleWorker, 0, 0, 25), uiNode("real", roleWorker, 8, 32, 5)),
		"fractional cores":    uiSnapshot(uiNode("tiny", roleWorker, 0.4, 1, 3), uiNode("real", roleWorker, 8, 32, 5)),
		"every warning":       uiSnapshot(warned, uiNode("fine", roleWorker, 8, 32, 5)),
		"usage over capacity": uiSnapshot(overloaded, uiNode("fine", roleWorker, 8, 32, 5)),
		"node without usage":  uiSnapshot(noReading, uiNode("fine", roleWorker, 8, 32, 5)),
		"requests only":       requestsOnly,
		"300 nodes":           uiSnapshot(many...),
	}
}

var uiWidths = []int{60, 80, 100, 120, 140, 200}

func renderLines(snap Snapshot, s style) []string {
	var out bytes.Buffer
	render(&out, snap, s)
	return strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
}

// tableLines returns the header, the fair share line and the node rows.
func tableLines(lines []string) []string {
	for i, line := range lines {
		if line == "" {
			return lines[:i]
		}
	}
	return lines
}

func TestUITableFitsTerminal(t *testing.T) {
	for name, snap := range uiScenarios() {
		for _, width := range uiWidths {
			for _, line := range tableLines(renderLines(snap, style{ascii: true, termWidth: width, threshold: 80})) {
				if n := utf8.RuneCountInString(line); n > width {
					t.Errorf("%s at %d columns: line is %d wide:\n%s", name, width, n, line)
					break
				}
			}
		}
	}
}

func TestUIColumnsLineUp(t *testing.T) {
	for name, snap := range uiScenarios() {
		for _, width := range append([]int{0}, uiWidths...) {
			lines := tableLines(renderLines(snap, style{ascii: true, termWidth: width, threshold: 80}))
			// The last bar of every row ends in a percent or n/a at the same column.
			want := -1
			for _, row := range lines[2:] {
				end := lastBarEnd(row)
				if end < 0 {
					t.Errorf("%s at %d columns: no percent in row:\n%s", name, width, row)
					break
				}
				if want >= 0 && end != want {
					t.Errorf("%s at %d columns: bars end at column %d and %d:\n%s", name, width, want, end, strings.Join(lines, "\n"))
					break
				}
				want = end
			}
		}
	}
}

// lastBarEnd finds where the last percent (or n/a) of a row ends, before any
// warning. Node names never contain a "!".
func lastBarEnd(row string) int {
	if i := strings.Index(row, " !"); i >= 0 {
		row = row[:i]
	}
	end := -1
	if i := strings.LastIndex(row, "%"); i >= 0 {
		end = utf8.RuneCountInString(row[:i]) + 1
	}
	if i := strings.LastIndex(row, "n/a"); i >= 0 {
		end = max(end, utf8.RuneCountInString(row[:i])+3)
	}
	return end
}

func TestUIPipedOutputKeepsFullNames(t *testing.T) {
	for name, snap := range uiScenarios() {
		text := strings.Join(renderLines(snap, style{ascii: true, threshold: 80}), "\n")
		for _, n := range snap.Nodes {
			if !strings.Contains(text, n.Name+" ") {
				t.Errorf("%s: full name %q is missing from output that is not a terminal", name, n.Name)
				break
			}
		}
	}
}

func TestUINoEscapeCodesWithoutColor(t *testing.T) {
	for name, snap := range uiScenarios() {
		for _, bar := range barKinds {
			if text := strings.Join(renderLines(snap, style{bar: bar, termWidth: 100, threshold: 80}), "\n"); strings.Contains(text, "\x1b") {
				t.Errorf("%s with %s bars: escape code in plain output", name, bar)
			}
		}
	}
}

func TestUIWarningsStayVisible(t *testing.T) {
	snap := uiScenarios()["every warning"]
	for _, width := range uiWidths {
		lines := renderLines(snap, style{ascii: true, termWidth: width, threshold: 80})
		row := ""
		for _, line := range lines {
			if strings.HasPrefix(line, "troubled") {
				row = line
			}
		}
		if !strings.Contains(row, "!") {
			t.Errorf("at %d columns the troubled node has no warning mark:\n%s", width, row)
		}
		if !strings.Contains(strings.Join(lines, "\n"), "1 node under pressure") {
			t.Errorf("at %d columns the summary does not count the troubled node", width)
		}
	}
}

func TestUIWatchFitsScreenHeight(t *testing.T) {
	snap := uiScenarios()["300 nodes"]
	for _, height := range []int{24, 50} {
		lines := renderLines(snap, style{ascii: true, termWidth: 140, maxLines: height, threshold: 80})
		if len(lines) > height {
			t.Errorf("a %d line screen gets %d lines", height, len(lines))
		}
		text := strings.Join(lines, "\n")
		if !strings.Contains(text, "more nodes") || !strings.Contains(text, "on 300 nodes") {
			t.Errorf("a %d line screen must say how many nodes are cut off and still count all of them:\n%s", height, strings.Join(lines[len(lines)-4:], "\n"))
		}
	}
}

func TestUIRandomClustersNeverBreakTheLayout(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	roles := []string{roleWorker, roleControlPlane, roleBoth}
	for round := 0; round < 300; round++ {
		var nodes []Node
		for i := 0; i < 1+rng.Intn(12); i++ {
			n := uiNode(strings.Repeat("x", 1+rng.Intn(70))+fmt.Sprint(i), roles[rng.Intn(3)], float64(rng.Intn(200))/2, int64(rng.Intn(2000)), rng.Intn(3000))
			n.CPU.Used = rng.Int63n(n.CPU.Allocatable*3 + 1)
			n.Memory.Used = rng.Int63n(n.Memory.Allocatable*2 + 1)
			n.Disk.HasUsage = rng.Intn(4) > 0
			n.CPU.HasUsage = rng.Intn(6) > 0
			n.Ready = rng.Intn(8) > 0
			n.Cordoned = rng.Intn(8) == 0
			nodes = append(nodes, n)
		}
		snap := uiSnapshot(nodes...)
		width := 60 + rng.Intn(160)
		lines := tableLines(renderLines(snap, style{ascii: rng.Intn(2) == 0, bar: barKinds[rng.Intn(3)], termWidth: width, threshold: 1 + rng.Intn(100)}))
		for _, line := range lines {
			if n := utf8.RuneCountInString(line); n > width {
				t.Fatalf("round %d at %d columns: line is %d wide:\n%s", round, width, n, strings.Join(lines, "\n"))
			}
		}
	}
}
