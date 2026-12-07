package main

import (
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
	want := []string{"NotReady", "MemoryPressure", "cpu high", "memory high", "cpu booked", "pod limit"}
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

func TestSortByPods(t *testing.T) {
	nodes := []Node{{Name: "b", Running: 5}, {Name: "c", Running: 40}, {Name: "a", Running: 5}, {Name: "d", Running: 0}}
	sortByPods(nodes)
	var got []string
	for _, n := range nodes {
		got = append(got, n.Name)
	}
	if want := []string{"c", "a", "b", "d"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
