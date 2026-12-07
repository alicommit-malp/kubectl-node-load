package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/pager"
	resourcehelper "k8s.io/component-helpers/resource"
)

const (
	metricsNodesPath   = "/apis/metrics.k8s.io/v1beta1/nodes"
	kubeletParallelism = 16
	kubeletTimeout     = 10 * time.Second
	// kubeletDeadline bounds the whole round of kubelet requests, so that a
	// cluster full of unreachable kubelets cannot hold up a frame for minutes.
	kubeletDeadline = 20 * time.Second
)

// rawGetter reads an absolute API server path and returns the response body.
type rawGetter func(ctx context.Context, path string) ([]byte, error)

type usage struct {
	cpuMilli int64
	memBytes int64
}

type diskUsage struct {
	usedBytes     int64
	capacityBytes int64
}

// kubeletReading is what one kubelet reports about its node. Either part can
// be missing.
type kubeletReading struct {
	usage    usage
	hasUsage bool
	disk     diskUsage
	hasDisk  bool
}

// scope says what a snapshot covers.
type scope struct {
	// selector limits the nodes by label; empty means all nodes.
	selector string
	// includeControlPlane shows dedicated control-plane nodes, which are left
	// out otherwise.
	includeControlPlane bool
	// includeDaemonSets counts DaemonSet pods as pods of a node. Otherwise
	// they only count towards its requests and its pod limit.
	includeDaemonSets bool
}

var controlPlaneKeys = []string{"node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master"}

// nodeRole tells the kinds of node apart. A dedicated control-plane node has
// the control-plane label and a control-plane taint that stops scheduling. A
// control-plane node without that taint also takes normal pods.
func nodeRole(n corev1.Node) string {
	labelled := false
	for _, key := range controlPlaneKeys {
		if _, ok := n.Labels[key]; ok {
			labelled = true
		}
	}
	if !labelled {
		return roleWorker
	}
	for _, taint := range n.Spec.Taints {
		if !slices.Contains(controlPlaneKeys, taint.Key) {
			continue
		}
		if taint.Effect == corev1.TaintEffectNoSchedule || taint.Effect == corev1.TaintEffectNoExecute {
			return roleControlPlane
		}
	}
	return roleBoth
}

func isDedicatedControlPlane(n corev1.Node) bool { return nodeRole(n) == roleControlPlane }

func isDaemonSetPod(pod *corev1.Pod) bool {
	for _, owner := range pod.OwnerReferences {
		if owner.Kind == "DaemonSet" {
			return true
		}
	}
	return false
}

// collect reads the nodes in scope, their pods and their usage.
func collect(ctx context.Context, cs kubernetes.Interface, get rawGetter, sc scope) (Snapshot, error) {
	nodeList, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: sc.selector})
	if err != nil {
		return Snapshot{}, fmt.Errorf("list nodes: %w", err)
	}

	var notes []string
	controlPlanes := 0
	for _, n := range nodeList.Items {
		if isDedicatedControlPlane(n) {
			controlPlanes++
		}
	}
	hideControlPlane := !sc.includeControlPlane && controlPlanes > 0
	if hideControlPlane && controlPlanes == len(nodeList.Items) {
		// Leaving them out would leave nothing to show.
		hideControlPlane = false
		notes = append(notes, "every node is a dedicated control-plane node, so they are shown")
	}

	var hidden Hidden
	nodes := make([]Node, 0, len(nodeList.Items))
	index := make(map[string]int, len(nodeList.Items))
	for _, n := range nodeList.Items {
		if hideControlPlane && isDedicatedControlPlane(n) {
			hidden.ControlPlaneNodes++
			continue
		}
		index[n.Name] = len(nodes)
		nodes = append(nodes, newNode(n))
	}

	if err := addPods(ctx, cs, nodes, index, sc.includeDaemonSets, &hidden); err != nil {
		return Snapshot{}, err
	}

	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	used, disks, source, usageNotes := readUsage(ctx, get, names)
	notes = append(notes, usageNotes...)
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	missing := 0
	for i := range nodes {
		if d, ok := disks[nodes[i].Name]; ok {
			nodes[i].Disk = Resource{Allocatable: d.capacityBytes, Used: d.usedBytes, HasUsage: true}
		}
		u, ok := used[nodes[i].Name]
		if !ok {
			missing++
			continue
		}
		nodes[i].CPU.Used, nodes[i].CPU.HasUsage = u.cpuMilli, true
		nodes[i].Memory.Used, nodes[i].Memory.HasUsage = u.memBytes, true
	}
	if source == "metrics-server" && missing > 0 {
		notes = append(notes, fmt.Sprintf("metrics-server has no reading for %d of %d nodes", missing, len(nodes)))
	}

	return Snapshot{Nodes: nodes, UsageSource: source, Notes: notes, Hidden: hidden}, nil
}

func newNode(n corev1.Node) Node {
	node := Node{
		Name:        n.Name,
		Role:        nodeRole(n),
		Cordoned:    n.Spec.Unschedulable,
		PodCapacity: n.Status.Allocatable.Pods().Value(),
		Cores:       float64(n.Status.Capacity.Cpu().MilliValue()) / 1000,
		MemoryBytes: n.Status.Capacity.Memory().Value(),
		CPU:         Resource{Allocatable: n.Status.Allocatable.Cpu().MilliValue()},
		Memory:      Resource{Allocatable: n.Status.Allocatable.Memory().Value()},
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			node.Ready = c.Status == corev1.ConditionTrue
			continue
		}
		switch c.Type {
		case corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure, corev1.NodeNetworkUnavailable:
			if c.Status == corev1.ConditionTrue {
				node.Conditions = append(node.Conditions, string(c.Type))
			}
		}
	}
	return node
}

// addPods counts the pods on every node and sums up their requests. Unless
// included, DaemonSet pods are only counted in hidden.
func addPods(ctx context.Context, cs kubernetes.Interface, nodes []Node, index map[string]int, includeDaemonSets bool, hidden *Hidden) error {
	p := pager.New(func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return cs.CoreV1().Pods(metav1.NamespaceAll).List(ctx, opts)
	})
	opts := metav1.ListOptions{
		FieldSelector: "status.phase!=Succeeded,status.phase!=Failed",
		// Version 0 lets the API server answer from its cache instead of etcd.
		ResourceVersion: "0",
	}
	err := p.EachListItem(ctx, opts, func(obj runtime.Object) error {
		pod, ok := obj.(*corev1.Pod)
		if !ok {
			return fmt.Errorf("unexpected object %T in pod list", obj)
		}
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			return nil
		}
		i, ok := index[pod.Spec.NodeName]
		if !ok {
			return nil
		}
		// Every pod takes a slot and reserves resources on its node, whether
		// it is counted as one of the node's pods or not.
		nodes[i].Assigned++
		req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
		nodes[i].CPU.Requested += req.Cpu().MilliValue()
		nodes[i].Memory.Requested += req.Memory().Value()
		if pod.Status.Phase != corev1.PodRunning {
			return nil
		}
		if !includeDaemonSets && isDaemonSetPod(pod) {
			hidden.DaemonSetPods++
			return nil
		}
		nodes[i].Running++
		return nil
	})
	if err != nil {
		return fmt.Errorf("list pods: %w", err)
	}
	return nil
}

// readUsage reads real CPU and memory usage and disk usage per node. CPU and
// memory come from the metrics API when it answers and from the kubelets
// otherwise; source says which. Disk usage is only known to the kubelets. A
// node missing from a result has no reading; notes say why.
func readUsage(ctx context.Context, get rawGetter, names []string) (used map[string]usage, disks map[string]diskUsage, source string, notes []string) {
	readings, kubeletErr, failed := kubeletReadings(ctx, get, names)
	disks = make(map[string]diskUsage, len(readings))
	fromKubelet := make(map[string]usage, len(readings))
	for name, r := range readings {
		if r.hasDisk {
			disks[name] = r.disk
		}
		if r.hasUsage {
			fromKubelet[name] = r.usage
		}
	}

	used, metricsErr := metricsUsage(ctx, get)
	switch {
	case metricsErr == nil:
		source = "metrics-server"
	case len(fromKubelet) > 0:
		used, source = fromKubelet, "kubelet"
		if missing := len(names) - len(fromKubelet); missing > 0 {
			notes = append(notes, withCause(fmt.Sprintf("no kubelet reading for %d of %d nodes", missing, len(names)), kubeletErr))
		}
		return used, disks, source, notes
	default:
		note := fmt.Sprintf("no usage data, bars show requests (metrics API: %v", metricsErr)
		if kubeletErr != nil {
			note += fmt.Sprintf("; kubelet: %v", kubeletErr)
		}
		return nil, disks, "", append(notes, note+")")
	}

	if missing := len(names) - len(disks); missing > 0 {
		cause := kubeletErr
		if failed < missing {
			cause = nil
		}
		notes = append(notes, withCause(fmt.Sprintf("no disk reading for %d of %d nodes", missing, len(names)), cause))
	}
	return used, disks, source, notes
}

func withCause(text string, cause error) string {
	if cause == nil {
		return text
	}
	return fmt.Sprintf("%s: %v", text, cause)
}

func metricsUsage(ctx context.Context, get rawGetter) (map[string]usage, error) {
	body, err := get(ctx, metricsNodesPath)
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Usage struct {
				CPU    resource.Quantity `json:"cpu"`
				Memory resource.Quantity `json:"memory"`
			} `json:"usage"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("decode node metrics: %w", err)
	}
	used := make(map[string]usage, len(list.Items))
	for _, it := range list.Items {
		used[it.Metadata.Name] = usage{
			cpuMilli: it.Usage.CPU.MilliValue(),
			memBytes: it.Usage.Memory.Value(),
		}
	}
	return used, nil
}

// kubeletReadings asks every node's kubelet through the API server proxy. It
// returns the readings it got, the first error, and how many nodes failed.
func kubeletReadings(ctx context.Context, get rawGetter, names []string) (map[string]kubeletReading, error, int) {
	ctx, cancel := context.WithTimeout(ctx, kubeletDeadline)
	defer cancel()
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		readings = make(map[string]kubeletReading, len(names))
		firstErr error
		failed   int
		slots    = make(chan struct{}, kubeletParallelism)
	)
	for _, name := range names {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			r, err := kubeletSummary(ctx, get, name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				if firstErr == nil {
					firstErr = fmt.Errorf("node %s: %w", name, err)
				}
				return
			}
			readings[name] = r
		}()
	}
	wg.Wait()
	return readings, firstErr, failed
}

func kubeletSummary(ctx context.Context, get rawGetter, node string) (kubeletReading, error) {
	ctx, cancel := context.WithTimeout(ctx, kubeletTimeout)
	defer cancel()
	body, err := get(ctx, "/api/v1/nodes/"+node+"/proxy/stats/summary")
	if err != nil {
		return kubeletReading{}, err
	}
	var summary struct {
		Node struct {
			CPU struct {
				UsageNanoCores *uint64 `json:"usageNanoCores"`
			} `json:"cpu"`
			Memory struct {
				WorkingSetBytes *uint64 `json:"workingSetBytes"`
			} `json:"memory"`
			Fs struct {
				CapacityBytes *uint64 `json:"capacityBytes"`
				UsedBytes     *uint64 `json:"usedBytes"`
			} `json:"fs"`
		} `json:"node"`
	}
	if err := json.Unmarshal(body, &summary); err != nil {
		return kubeletReading{}, fmt.Errorf("decode kubelet summary: %w", err)
	}
	var r kubeletReading
	n := summary.Node
	if n.CPU.UsageNanoCores != nil && n.Memory.WorkingSetBytes != nil {
		r.usage = usage{cpuMilli: int64(*n.CPU.UsageNanoCores / 1_000_000), memBytes: int64(*n.Memory.WorkingSetBytes)}
		r.hasUsage = true
	}
	if n.Fs.CapacityBytes != nil && n.Fs.UsedBytes != nil && *n.Fs.CapacityBytes > 0 {
		r.disk = diskUsage{usedBytes: int64(*n.Fs.UsedBytes), capacityBytes: int64(*n.Fs.CapacityBytes)}
		r.hasDisk = true
	}
	return r, nil
}
