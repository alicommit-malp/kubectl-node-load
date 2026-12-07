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

func TestSortNodes(t *testing.T) {
	res := func(used int64) Resource { return Resource{Allocatable: 100, Used: used, HasUsage: true} }
	nodes := func() []Node {
		return []Node{
			{Name: "b", Running: 5, CPU: res(70), Memory: res(10)},
			{Name: "c", Running: 40, CPU: res(20), Memory: res(10)},
			{Name: "a", Running: 5, CPU: res(20), Memory: res(90)},
			{Name: "d", Running: 0, CPU: res(5), Memory: res(50)},
		}
	}
	for key, want := range map[string][]string{
		"pods":   {"c", "a", "b", "d"},
		"cpu":    {"b", "a", "c", "d"},
		"memory": {"a", "d", "b", "c"},
		"name":   {"a", "b", "c", "d"},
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
