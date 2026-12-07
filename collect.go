package main

import (
	"context"
	"encoding/json"
	"fmt"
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
)

// rawGetter reads an absolute API server path and returns the response body.
type rawGetter func(ctx context.Context, path string) ([]byte, error)

type usage struct {
	cpuMilli int64
	memBytes int64
}

// collect reads the nodes matching the label selector (all nodes when it is
// empty), their pods and their usage.
func collect(ctx context.Context, cs kubernetes.Interface, get rawGetter, selector string) (Snapshot, error) {
	nodeList, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return Snapshot{}, fmt.Errorf("list nodes: %w", err)
	}

	nodes := make([]Node, 0, len(nodeList.Items))
	index := make(map[string]int, len(nodeList.Items))
	for _, n := range nodeList.Items {
		index[n.Name] = len(nodes)
		nodes = append(nodes, newNode(n))
	}

	if err := addPods(ctx, cs, nodes, index); err != nil {
		return Snapshot{}, err
	}

	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	used, source, note := readUsage(ctx, get, names)
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	missing := 0
	for i := range nodes {
		u, ok := used[nodes[i].Name]
		if !ok {
			missing++
			continue
		}
		nodes[i].CPU.Used, nodes[i].CPU.HasUsage = u.cpuMilli, true
		nodes[i].Memory.Used, nodes[i].Memory.HasUsage = u.memBytes, true
	}
	if source != "" && missing > 0 && note == "" {
		note = fmt.Sprintf("%s has no reading for %d of %d nodes", source, missing, len(nodes))
	}

	return Snapshot{Nodes: nodes, UsageSource: source, UsageNote: note}, nil
}

func newNode(n corev1.Node) Node {
	node := Node{
		Name:        n.Name,
		Cordoned:    n.Spec.Unschedulable,
		PodCapacity: n.Status.Allocatable.Pods().Value(),
		CPU:         Resource{Allocatable: n.Status.Allocatable.Cpu().MilliValue()},
		Memory:      Resource{Allocatable: n.Status.Allocatable.Memory().Value()},
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			node.Ready = c.Status == corev1.ConditionTrue
			continue
		}
		switch c.Type {
		case corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure:
			if c.Status == corev1.ConditionTrue {
				node.Conditions = append(node.Conditions, string(c.Type))
			}
		}
	}
	return node
}

// addPods counts the pods on every node and sums up their requests.
func addPods(ctx context.Context, cs kubernetes.Interface, nodes []Node, index map[string]int) error {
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
		nodes[i].Assigned++
		if pod.Status.Phase == corev1.PodRunning {
			nodes[i].Running++
		}
		req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
		nodes[i].CPU.Requested += req.Cpu().MilliValue()
		nodes[i].Memory.Requested += req.Memory().Value()
		return nil
	})
	if err != nil {
		return fmt.Errorf("list pods: %w", err)
	}
	return nil
}

// readUsage reads real usage per node. It asks the metrics API first and the
// kubelets second, and reports which one answered. A node missing from the
// result has no usage reading; note says why.
func readUsage(ctx context.Context, get rawGetter, names []string) (used map[string]usage, source, note string) {
	used, metricsErr := metricsUsage(ctx, get)
	if metricsErr == nil {
		return used, "metrics-server", ""
	}

	used, kubeletErr, failed := kubeletUsage(ctx, get, names)
	if len(used) == 0 {
		note = fmt.Sprintf("no usage data, bars show requests (metrics API: %v", metricsErr)
		if kubeletErr != nil {
			note += fmt.Sprintf("; kubelet: %v", kubeletErr)
		}
		return nil, "", note + ")"
	}
	if failed > 0 {
		note = fmt.Sprintf("no kubelet reading for %d of %d nodes: %v", failed, len(names), kubeletErr)
	}
	return used, "kubelet", note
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

// kubeletUsage asks every node's kubelet through the API server proxy. It
// returns the readings it got, the first error, and how many nodes failed.
func kubeletUsage(ctx context.Context, get rawGetter, names []string) (map[string]usage, error, int) {
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		used     = make(map[string]usage, len(names))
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
			u, err := kubeletSummary(ctx, get, name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				if firstErr == nil {
					firstErr = fmt.Errorf("node %s: %w", name, err)
				}
				return
			}
			used[name] = u
		}()
	}
	wg.Wait()
	return used, firstErr, failed
}

func kubeletSummary(ctx context.Context, get rawGetter, node string) (usage, error) {
	ctx, cancel := context.WithTimeout(ctx, kubeletTimeout)
	defer cancel()
	body, err := get(ctx, "/api/v1/nodes/"+node+"/proxy/stats/summary")
	if err != nil {
		return usage{}, err
	}
	var summary struct {
		Node struct {
			CPU struct {
				UsageNanoCores *uint64 `json:"usageNanoCores"`
			} `json:"cpu"`
			Memory struct {
				WorkingSetBytes *uint64 `json:"workingSetBytes"`
			} `json:"memory"`
		} `json:"node"`
	}
	if err := json.Unmarshal(body, &summary); err != nil {
		return usage{}, fmt.Errorf("decode kubelet summary: %w", err)
	}
	if summary.Node.CPU.UsageNanoCores == nil || summary.Node.Memory.WorkingSetBytes == nil {
		return usage{}, fmt.Errorf("kubelet summary has no cpu or memory usage")
	}
	return usage{
		cpuMilli: int64(*summary.Node.CPU.UsageNanoCores / 1_000_000),
		memBytes: int64(*summary.Node.Memory.WorkingSetBytes),
	}, nil
}
