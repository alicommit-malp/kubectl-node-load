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

// The roles a node can have.
const (
	roleWorker       = "w"
	roleControlPlane = "cp"
	roleBoth         = "cp+w"
)

type Node struct {
	Name string
	// Role is roleWorker, roleControlPlane for a dedicated control-plane
	// node, or roleBoth for a control-plane node that also takes normal pods.
	Role     string
	Ready    bool
	Cordoned bool
	// Conditions holds the kubelet pressure conditions that are currently true.
	Conditions []string
	// Running is the number of pods in phase Running on the node.
	Running int
	// Assigned is every pod that counts against the node's pod limit.
	Assigned    int64
	PodCapacity int64
	// Cores and MemoryBytes are the size of the machine.
	Cores       float64
	MemoryBytes int64
	// FairPods is the number of pods the node would run if pods were spread
	// by hardware. setFairPods fills it in.
	FairPods float64
	CPU      Resource
	Memory   Resource
	// Disk is the node's root filesystem: Allocatable is its size. It has no
	// requests, and HasUsage is false when the kubelet could not be read.
	Disk Resource
}

// Problems lists the reasons a node counts as under pressure. An empty result
// means the node is fine.
// unevenRatio is how far above its fair share the fullest node has to be
// before the cluster is called uneven.
const unevenRatio = 1.2

// unevenPods is how many pods above its fair number that node also has to
// run, so that a cluster with a handful of pods is not called uneven.
const unevenPods = 2

// maxFairRatio caps the ratio where it is turned into bar cells.
const maxFairRatio = 100

// TakesShare reports whether new pods can land on the node. A node that is
// cordoned or not ready takes no part in the balance: its hardware is not
// there to share the pods.
func (n Node) TakesShare() bool { return n.Ready && !n.Cordoned }

// setFairPods works out how many of the running pods each node would hold if
// pods were spread by hardware. A node's hardware share is the average of its
// share of all cores and its share of all memory. Only nodes that take a
// share count.
func setFairPods(nodes []Node) {
	var cores, memory float64
	pods := 0
	for _, n := range nodes {
		if !n.TakesShare() {
			continue
		}
		cores += n.Cores
		memory += float64(n.MemoryBytes)
		pods += n.Running
	}
	for i := range nodes {
		nodes[i].FairPods = 0
		if !nodes[i].TakesShare() {
			continue
		}
		var share float64
		switch {
		case cores > 0 && memory > 0:
			share = (nodes[i].Cores/cores + float64(nodes[i].MemoryBytes)/memory) / 2
		case cores > 0:
			share = nodes[i].Cores / cores
		case memory > 0:
			share = float64(nodes[i].MemoryBytes) / memory
		}
		nodes[i].FairPods = share * float64(pods)
	}
}

// FairRatio is the running pods as a fraction of the fair number: 1 is
// exactly the fair share, 1.5 is half as many again.
func (n Node) FairRatio() float64 {
	if n.FairPods <= 0 {
		return 0
	}
	return float64(n.Running) / n.FairPods
}

// PodsOverFair is how many pods the node runs above (or, negative, below) its
// fair number.
func (n Node) PodsOverFair() int {
	return n.Running - int(math.Round(n.FairPods))
}

// Size is the machine size as cores and whole gibibytes of memory.
func (n Node) Size() (cores, memoryGiB int) {
	return int(math.Round(n.Cores)), int(math.Ceil(float64(n.MemoryBytes) / (1 << 30)))
}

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
	if n.Disk.HasUsage && n.Disk.UsedPct() >= threshold {
		p = append(p, "disk high")
	}
	// Requests are not drawn once usage is known, so the warning carries the number.
	if booked := n.CPU.RequestedPct(); booked >= bookedPct {
		p = append(p, fmt.Sprintf("cpu %d%% booked", booked))
	}
	if booked := n.Memory.RequestedPct(); booked >= bookedPct {
		p = append(p, fmt.Sprintf("memory %d%% booked", booked))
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
	// Notes explain missing or partial readings.
	Notes []string
	// Hidden counts what was left out of the picture.
	Hidden Hidden
}

// Hidden is what a snapshot leaves out by default.
type Hidden struct {
	// ControlPlaneNodes are the dedicated control-plane nodes that were left out.
	ControlPlaneNodes int
	// DaemonSetPods run on the nodes shown but are not counted as their pods.
	DaemonSetPods int
}

var sortKeys = []string{"balance", "pods", "cpu", "memory", "disk", "name"}

// sortNodes orders the nodes by the given key, highest first. Ties, and the
// key "name", are ordered by node name. A node without a reading comes after
// the nodes that have one.
func sortNodes(nodes []Node, key string) error {
	// load ranks by what the bar of a resource shows. When some nodes have a
	// usage reading, the ones without go last instead of being ranked by
	// their requests.
	load := func(pick func(Node) Resource) func(Node) int {
		anyUsage := false
		for _, n := range nodes {
			anyUsage = anyUsage || pick(n).HasUsage
		}
		return func(n Node) int {
			if r := pick(n); r.HasUsage || !anyUsage {
				return r.LoadPct()
			}
			return -1
		}
	}
	var value func(Node) int
	switch key {
	case "balance":
		// The order follows the number shown next to the bar.
		value = func(n Node) int {
			if !n.TakesShare() {
				return math.MinInt
			}
			return n.PodsOverFair()
		}
	case "pods":
		value = func(n Node) int { return n.Running }
	case "cpu":
		value = load(func(n Node) Resource { return n.CPU })
	case "memory":
		value = load(func(n Node) Resource { return n.Memory })
	case "disk":
		value = load(func(n Node) Resource { return n.Disk })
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
