package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// bookedPct is the share of a node's capacity that has to be reserved by pod
// requests (or taken by pods, for the pod limit) before the node counts as full.
const bookedPct = 95

// Resource is one resource of one node. CPU is in millicores, memory in bytes.
type Resource struct {
	Allocatable int64
	Requested   int64
	Used        int64
	HasUsage    bool
}

func pct(part, whole int64) int {
	if whole <= 0 {
		return 0
	}
	return int(math.Round(float64(part) * 100 / float64(whole)))
}

func (r Resource) RequestedPct() int { return pct(r.Requested, r.Allocatable) }

func (r Resource) UsedPct() int { return pct(r.Used, r.Allocatable) }

// LoadPct is what the bar shows: real usage when it is known, requests otherwise.
func (r Resource) LoadPct() int {
	if r.HasUsage {
		return r.UsedPct()
	}
	return r.RequestedPct()
}

type Node struct {
	Name     string
	Ready    bool
	Cordoned bool
	// Conditions holds the kubelet pressure conditions that are currently true.
	Conditions []string
	// Running is the number of pods in phase Running on the node.
	Running int
	// Assigned is every pod that counts against the node's pod limit.
	Assigned    int64
	PodCapacity int64
	CPU         Resource
	Memory      Resource
}

// Problems lists the reasons a node counts as under pressure. An empty result
// means the node is fine.
func (n Node) Problems(threshold int) []string {
	var p []string
	if !n.Ready {
		p = append(p, "NotReady")
	}
	p = append(p, n.Conditions...)
	if n.CPU.HasUsage && n.CPU.UsedPct() >= threshold {
		p = append(p, "cpu high")
	}
	if n.Memory.HasUsage && n.Memory.UsedPct() >= threshold {
		p = append(p, "memory high")
	}
	if n.CPU.RequestedPct() >= bookedPct {
		p = append(p, "cpu booked")
	}
	if n.Memory.RequestedPct() >= bookedPct {
		p = append(p, "memory booked")
	}
	if pct(n.Assigned, n.PodCapacity) >= bookedPct {
		p = append(p, "pod limit")
	}
	return p
}

// Snapshot is one reading of the cluster.
type Snapshot struct {
	Nodes []Node
	// UsageSource names where real usage came from: "metrics-server",
	// "kubelet", or "" when no usage could be read.
	UsageSource string
	// UsageNote explains a missing or partial usage reading.
	UsageNote string
}

var sortKeys = []string{"pods", "cpu", "memory", "name"}

// sortNodes orders the nodes by the given key, highest first. Ties, and the
// key "name", are ordered by node name.
func sortNodes(nodes []Node, key string) error {
	var value func(Node) int
	switch key {
	case "pods":
		value = func(n Node) int { return n.Running }
	case "cpu":
		value = func(n Node) int { return n.CPU.LoadPct() }
	case "memory":
		value = func(n Node) int { return n.Memory.LoadPct() }
	case "name":
		value = func(Node) int { return 0 }
	default:
		return fmt.Errorf("unknown sort key %q, use one of: %s", key, strings.Join(sortKeys, ", "))
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if value(nodes[i]) != value(nodes[j]) {
			return value(nodes[i]) > value(nodes[j])
		}
		return nodes[i].Name < nodes[j].Name
	})
	return nil
}
