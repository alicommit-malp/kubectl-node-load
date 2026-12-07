package main

import (
	"math"
	"reflect"
	"testing"
)

func TestProblems(t *testing.T) {
	healthy := Node{Name: "ok", Ready: true, Assigned: 10, PodCapacity: 110,
		CPU:    Resource{Allocatable: 4000, Requested: 1000, Used: 800, HasUsage: true},
		Memory: Resource{Allocatable: 8 << 30, Requested: 2 << 30, Used: 3 << 30, HasUsage: true}}
	if got := healthy.Problems(80); len(got) != 0 {
		t.Fatalf("healthy node has problems: %v", got)
	}

	bad := Node{Name: "bad", Ready: false, Conditions: []string{"MemoryPressure"}, Assigned: 105, PodCapacity: 110,
		CPU:    Resource{Allocatable: 4000, Requested: 3900, Used: 3600, HasUsage: true},
		Memory: Resource{Allocatable: 8 << 30, Requested: 2 << 30, Used: 7 << 30, HasUsage: true}}
	want := []string{"NotReady", "MemoryPressure", "cpu high", "memory high", "cpu 98% booked", "pod limit"}
	if got := bad.Problems(80); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestProblemsWithoutUsageIgnoresUsedValues(t *testing.T) {
	n := Node{Ready: true, PodCapacity: 110, CPU: Resource{Allocatable: 1000, Used: 990}}
	if got := n.Problems(80); len(got) != 0 {
		t.Fatalf("usage without a reading must not raise a problem: %v", got)
	}
}

func TestLoadPctFallsBackToRequests(t *testing.T) {
	r := Resource{Allocatable: 1000, Requested: 400, Used: 900}
	if got := r.LoadPct(); got != 40 {
		t.Fatalf("without usage got %d, want 40", got)
	}
	r.HasUsage = true
	if got := r.LoadPct(); got != 90 {
		t.Fatalf("with usage got %d, want 90", got)
	}
	if got := (Resource{}).LoadPct(); got != 0 {
		t.Fatalf("zero allocatable got %d, want 0", got)
	}
}

func TestSortNodes(t *testing.T) {
	res := func(used int64) Resource { return Resource{Allocatable: 100, Used: used, HasUsage: true} }
	nodes := func() []Node {
		return []Node{
			{Name: "b", Ready: true, Running: 5, CPU: res(70), Memory: res(10)},
			{Name: "c", Ready: true, Running: 40, FairPods: 20, CPU: res(20), Memory: res(10)},
			{Name: "a", Ready: true, Running: 5, FairPods: 1, CPU: res(20), Memory: res(90)},
			{Name: "d", Ready: true, Running: 0, CPU: res(5), Memory: res(50), Disk: res(60)},
		}
	}
	for key, want := range map[string][]string{
		"disk":    {"d", "a", "b", "c"},
		"balance": {"c", "b", "a", "d"},
		"pods":    {"c", "a", "b", "d"},
		"cpu":     {"b", "a", "c", "d"},
		"memory":  {"a", "d", "b", "c"},
		"name":    {"a", "b", "c", "d"},
	} {
		list := nodes()
		if err := sortNodes(list, key); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, n := range list {
			got = append(got, n.Name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("sort %s: got %v, want %v", key, got, want)
		}
	}
	if err := sortNodes(nodes(), "load"); err == nil {
		t.Error("unknown sort key must be an error")
	}
}

func TestSize(t *testing.T) {
	n := Node{Cores: 16, MemoryBytes: 28592956 << 10}
	if cores, gib := n.Size(); cores != 16 || gib != 28 {
		t.Errorf("size: got %dc %dG, want 16c 28G", cores, gib)
	}
}

func TestFairPods(t *testing.T) {
	// 12 cores and 24 GiB in total, 60 pods: the big node has two thirds of
	// the hardware, each small node one sixth.
	nodes := []Node{
		{Name: "big", Ready: true, Cores: 8, MemoryBytes: 16 << 30, Running: 30},
		{Name: "small-1", Ready: true, Cores: 2, MemoryBytes: 4 << 30, Running: 25},
		{Name: "small-2", Ready: true, Cores: 2, MemoryBytes: 4 << 30, Running: 5},
	}
	setFairPods(nodes)
	for i, want := range []struct {
		fair  float64
		over  int
		ratio float64
	}{{40, -10, 0.75}, {10, 15, 2.5}, {10, -5, 0.5}} {
		n := nodes[i]
		if math.Abs(n.FairPods-want.fair) > 1e-9 || n.PodsOverFair() != want.over || math.Abs(n.FairRatio()-want.ratio) > 1e-9 {
			t.Errorf("%s: fair %v over %d ratio %v, want %+v", n.Name, n.FairPods, n.PodsOverFair(), n.FairRatio(), want)
		}
	}
}

func TestFairPodsAveragesCoresAndMemory(t *testing.T) {
	// Half of the cores but a quarter of the memory is three eighths of the hardware.
	nodes := []Node{
		{Name: "a", Ready: true, Cores: 4, MemoryBytes: 4 << 30, Running: 80},
		{Name: "b", Ready: true, Cores: 4, MemoryBytes: 12 << 30},
	}
	setFairPods(nodes)
	if nodes[0].FairPods != 30 || nodes[1].FairPods != 50 {
		t.Errorf("got %v and %v, want 30 and 50", nodes[0].FairPods, nodes[1].FairPods)
	}
}

func TestFairPodsWithoutHardwareOrPods(t *testing.T) {
	nodes := []Node{{Name: "a", Ready: true, Running: 3}, {Name: "b", Ready: true}}
	setFairPods(nodes)
	if nodes[0].FairPods != 0 || nodes[0].FairRatio() != 0 || nodes[0].PodsOverFair() != 3 {
		t.Errorf("got %+v", nodes[0])
	}
}

func TestNodesThatTakeNoShare(t *testing.T) {
	nodes := []Node{
		{Name: "a", Ready: true, Cores: 4, MemoryBytes: 8 << 30, Running: 20},
		{Name: "b", Ready: true, Cores: 4, MemoryBytes: 8 << 30, Running: 20},
		{Name: "drained", Ready: true, Cordoned: true, Cores: 4, MemoryBytes: 8 << 30, Running: 1},
		{Name: "down", Cores: 4, MemoryBytes: 8 << 30, Running: 3},
	}
	setFairPods(nodes)
	if nodes[0].FairPods != 20 || nodes[1].FairPods != 20 {
		t.Errorf("a drained or broken node must not lower the share of the others: %v and %v", nodes[0].FairPods, nodes[1].FairPods)
	}
	if nodes[2].FairPods != 0 || nodes[3].FairPods != 0 {
		t.Errorf("nodes that take no share must have none: %v and %v", nodes[2].FairPods, nodes[3].FairPods)
	}
	if err := sortNodes(nodes, "balance"); err != nil {
		t.Fatal(err)
	}
	if nodes[2].Name != "down" || nodes[3].Name != "drained" {
		t.Errorf("nodes that take no share must sort last, got %s and %s", nodes[2].Name, nodes[3].Name)
	}
}

func TestSortPutsNodesWithoutReadingLast(t *testing.T) {
	nodes := []Node{
		{Name: "silent", CPU: Resource{Allocatable: 100, Requested: 90}},
		{Name: "busy", CPU: Resource{Allocatable: 100, Used: 60, HasUsage: true}},
		{Name: "calm", CPU: Resource{Allocatable: 100, Used: 5, HasUsage: true}},
	}
	if err := sortNodes(nodes, "cpu"); err != nil {
		t.Fatal(err)
	}
	if got := []string{nodes[0].Name, nodes[1].Name, nodes[2].Name}; !reflect.DeepEqual(got, []string{"busy", "calm", "silent"}) {
		t.Errorf("got %v", got)
	}
	// With no readings at all, the bars show requests and the order follows them.
	requestsOnly := []Node{
		{Name: "low", CPU: Resource{Allocatable: 100, Requested: 10}},
		{Name: "high", CPU: Resource{Allocatable: 100, Requested: 90}},
	}
	if err := sortNodes(requestsOnly, "cpu"); err != nil {
		t.Fatal(err)
	}
	if requestsOnly[0].Name != "high" {
		t.Errorf("got %s first", requestsOnly[0].Name)
	}
}
