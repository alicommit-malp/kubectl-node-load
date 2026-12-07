package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func testNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
				corev1.ResourcePods:   resource.MustParse("110"),
			},
			Conditions: []corev1.NodeCondition{
				{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
				{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse},
				{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue},
			},
		},
	}
}

func testPod(name, node string, phase corev1.PodPhase, cpu, mem string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: corev1.PodSpec{
			NodeName: node,
			Containers: []corev1.Container{{
				Name: "c",
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(cpu),
					corev1.ResourceMemory: resource.MustParse(mem),
				}},
			}},
		},
		Status: corev1.PodStatus{Phase: phase},
	}
}

func testCluster() *fake.Clientset {
	return fake.NewClientset(
		testNode("a"), testNode("b"),
		testPod("run1", "a", corev1.PodRunning, "500m", "1Gi"),
		testPod("run2", "a", corev1.PodRunning, "1", "1Gi"),
		testPod("starting", "a", corev1.PodPending, "250m", "512Mi"),
		testPod("done", "a", corev1.PodSucceeded, "2", "4Gi"),
		testPod("unscheduled", "", corev1.PodPending, "2", "4Gi"),
		testPod("orphan", "gone", corev1.PodRunning, "2", "4Gi"),
	)
}

const metricsBody = `{"items":[
 {"metadata":{"name":"a"},"usage":{"cpu":"1500m","memory":"2Gi"}},
 {"metadata":{"name":"b"},"usage":{"cpu":"250000000n","memory":"1048576Ki"}}]}`

const summaryBody = `{"node":{"cpu":{"usageNanoCores":2000000000},"memory":{"workingSetBytes":1073741824},"fs":{"capacityBytes":1000,"usedBytes":530}}}`

var everything = scope{includeControlPlane: true, includeDaemonSets: true}

func summaryPath(node string) string { return "/api/v1/nodes/" + node + "/proxy/stats/summary" }

// cluster answers API paths from a fixed table; a missing path is an error.
func answers(table map[string]string) rawGetter {
	return func(_ context.Context, path string) ([]byte, error) {
		if body, ok := table[path]; ok {
			return []byte(body), nil
		}
		return nil, errors.New("forbidden")
	}
}

func TestCollectWithMetricsServer(t *testing.T) {
	get := answers(map[string]string{metricsNodesPath: metricsBody, summaryPath("a"): summaryBody, summaryPath("b"): summaryBody})
	snap, err := collect(context.Background(), testCluster(), get, everything)
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "metrics-server" || len(snap.Notes) != 0 {
		t.Fatalf("source %q notes %q", snap.UsageSource, snap.Notes)
	}
	a, b := snap.Nodes[0], snap.Nodes[1]
	if a.Running != 2 || a.Assigned != 3 || a.PodCapacity != 110 {
		t.Errorf("node a pods: running %d assigned %d capacity %d", a.Running, a.Assigned, a.PodCapacity)
	}
	if a.CPU.Requested != 1750 || a.Memory.Requested != 2<<30+512<<20 {
		t.Errorf("node a requests: cpu %d mem %d", a.CPU.Requested, a.Memory.Requested)
	}
	if !a.CPU.HasUsage || a.CPU.Used != 1500 || a.Memory.Used != 2<<30 {
		t.Errorf("cpu and memory must come from the metrics API: %+v %+v", a.CPU, a.Memory)
	}
	if b.CPU.Used != 250 || b.Memory.Used != 1<<30 || b.Running != 0 {
		t.Errorf("node b: %+v %+v running %d", b.CPU, b.Memory, b.Running)
	}
	if !a.Disk.HasUsage || a.Disk.UsedPct() != 53 || !b.Disk.HasUsage {
		t.Errorf("disk: a %+v b %+v", a.Disk, b.Disk)
	}
	if !a.Ready || len(a.Conditions) != 1 || a.Conditions[0] != "DiskPressure" {
		t.Errorf("node a conditions: ready %v %v", a.Ready, a.Conditions)
	}
}

func TestCollectWithMetricsServerButNoKubeletAccess(t *testing.T) {
	snap, err := collect(context.Background(), testCluster(), answers(map[string]string{metricsNodesPath: metricsBody}), everything)
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "metrics-server" || !snap.Nodes[0].CPU.HasUsage || snap.Nodes[0].Disk.HasUsage {
		t.Fatalf("source %q node a %+v", snap.UsageSource, snap.Nodes[0])
	}
	if len(snap.Notes) != 1 || !strings.Contains(snap.Notes[0], "no disk reading for 2 of 2 nodes") || !strings.Contains(snap.Notes[0], "forbidden") {
		t.Errorf("notes %q", snap.Notes)
	}
}

func TestCollectFallsBackToKubelet(t *testing.T) {
	snap, err := collect(context.Background(), testCluster(), answers(map[string]string{summaryPath("a"): summaryBody}), everything)
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "kubelet" {
		t.Fatalf("source %q", snap.UsageSource)
	}
	if len(snap.Notes) != 1 || !strings.Contains(snap.Notes[0], "no kubelet reading for 1 of 2 nodes") || !strings.Contains(snap.Notes[0], "forbidden") {
		t.Errorf("notes %q", snap.Notes)
	}
	a, b := snap.Nodes[0], snap.Nodes[1]
	if !a.CPU.HasUsage || a.CPU.Used != 2000 || a.Memory.Used != 1<<30 || !a.Disk.HasUsage {
		t.Errorf("node a: %+v %+v %+v", a.CPU, a.Memory, a.Disk)
	}
	if b.CPU.HasUsage || b.Memory.HasUsage || b.Disk.HasUsage {
		t.Errorf("node b must have no readings")
	}
}

func TestCollectWithoutAnyUsage(t *testing.T) {
	snap, err := collect(context.Background(), testCluster(), answers(nil), everything)
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "" || len(snap.Notes) != 1 || !strings.Contains(snap.Notes[0], "bars show requests") {
		t.Fatalf("source %q notes %q", snap.UsageSource, snap.Notes)
	}
	if snap.Nodes[0].CPU.HasUsage || snap.Nodes[0].Disk.HasUsage {
		t.Error("node a must have no readings")
	}
	if snap.Nodes[0].CPU.Requested != 1750 {
		t.Errorf("requests must still be collected, got %d", snap.Nodes[0].CPU.Requested)
	}
}

func TestCollectNotesNodesMissingFromMetrics(t *testing.T) {
	get := answers(map[string]string{
		metricsNodesPath: `{"items":[{"metadata":{"name":"a"},"usage":{"cpu":"1","memory":"1Gi"}}]}`,
		summaryPath("a"): summaryBody, summaryPath("b"): summaryBody,
	})
	snap, err := collect(context.Background(), testCluster(), get, everything)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Notes) != 1 || snap.Notes[0] != "metrics-server has no reading for 1 of 2 nodes" {
		t.Errorf("notes %q", snap.Notes)
	}
	if !snap.Nodes[0].CPU.HasUsage || snap.Nodes[1].CPU.HasUsage {
		t.Errorf("usage flags: a %v b %v", snap.Nodes[0].CPU.HasUsage, snap.Nodes[1].CPU.HasUsage)
	}
}

func TestCollectReturnsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	get := func(ctx context.Context, _ string) ([]byte, error) {
		cancel()
		return nil, ctx.Err()
	}
	if _, err := collect(ctx, testCluster(), get, everything); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestCollectWithSelector(t *testing.T) {
	batch := testNode("a")
	batch.Labels = map[string]string{"pool": "batch"}
	cs := fake.NewClientset(batch, testNode("b"),
		testPod("on-a", "a", corev1.PodRunning, "1", "1Gi"),
		testPod("on-b", "b", corev1.PodRunning, "1", "1Gi"))
	get := answers(map[string]string{metricsNodesPath: metricsBody, summaryPath("a"): summaryBody})
	snap, err := collect(context.Background(), cs, get, scope{selector: "pool=batch"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].Name != "a" || snap.Nodes[0].Running != 1 {
		t.Fatalf("got %+v", snap.Nodes)
	}
	if len(snap.Notes) != 0 {
		t.Errorf("nodes outside the selection must not raise a note: %q", snap.Notes)
	}
}

func TestNetworkUnavailableIsFlagged(t *testing.T) {
	n := testNode("a")
	n.Status.Conditions = append(n.Status.Conditions, corev1.NodeCondition{Type: corev1.NodeNetworkUnavailable, Status: corev1.ConditionTrue})
	got := newNode(*n).Problems(80)
	if len(got) != 2 || got[0] != "DiskPressure" || got[1] != "NetworkUnavailable" {
		t.Fatalf("got %v", got)
	}
}

func dedicatedControlPlane(name string) *corev1.Node {
	n := testNode(name)
	n.Labels = map[string]string{"node-role.kubernetes.io/control-plane": ""}
	n.Spec.Taints = []corev1.Taint{{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectNoSchedule}}
	return n
}

func TestNodeRole(t *testing.T) {
	labelled := func(taints ...corev1.Taint) corev1.Node {
		n := testNode("n")
		n.Labels = map[string]string{"node-role.kubernetes.io/control-plane": ""}
		n.Spec.Taints = taints
		return *n
	}
	taintedWorker := testNode("w")
	taintedWorker.Spec.Taints = []corev1.Taint{{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectNoSchedule}}
	oldMaster := testNode("m")
	oldMaster.Labels = map[string]string{"node-role.kubernetes.io/master": ""}
	oldMaster.Spec.Taints = []corev1.Taint{{Key: "node-role.kubernetes.io/master", Effect: corev1.TaintEffectNoSchedule}}

	for name, c := range map[string]struct {
		node corev1.Node
		want string
	}{
		"control plane with its taint":           {*dedicatedControlPlane("cp"), roleControlPlane},
		"old master label and taint":             {*oldMaster, roleControlPlane},
		"control plane that also runs workloads": {labelled(), roleBoth},
		"control plane with an unrelated taint":  {labelled(corev1.Taint{Key: "gpu", Effect: corev1.TaintEffectNoSchedule}), roleBoth},
		"control plane that only prefers not to": {labelled(corev1.Taint{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectPreferNoSchedule}), roleBoth},
		"worker without the label":               {*taintedWorker, roleWorker},
		"plain worker":                           {*testNode("w"), roleWorker},
	} {
		if got := nodeRole(c.node); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
		if got := isDedicatedControlPlane(c.node); got != (c.want == roleControlPlane) {
			t.Errorf("%s: dedicated %v", name, got)
		}
		if got := newNode(c.node).Role; got != c.want {
			t.Errorf("%s: node role %q, want %q", name, got, c.want)
		}
	}
}

func scopedCluster() *fake.Clientset {
	controlPlane := dedicatedControlPlane("cp")
	agent := testPod("agent-w", "w", corev1.PodRunning, "100m", "100Mi")
	agent.OwnerReferences = []metav1.OwnerReference{{Kind: "DaemonSet", Name: "agent"}}
	return fake.NewClientset(controlPlane, testNode("w"),
		testPod("api", "cp", corev1.PodRunning, "1", "1Gi"),
		testPod("etcd", "cp", corev1.PodRunning, "1", "1Gi"),
		testPod("app", "w", corev1.PodRunning, "1", "1Gi"),
		agent)
}

func TestCollectHidesControlPlaneAndDaemonSetsByDefault(t *testing.T) {
	get := answers(map[string]string{metricsNodesPath: metricsBody, summaryPath("w"): summaryBody})
	snap, err := collect(context.Background(), scopedCluster(), get, scope{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].Name != "w" {
		t.Fatalf("nodes %+v", snap.Nodes)
	}
	w := snap.Nodes[0]
	if w.Running != 1 || w.Assigned != 2 || w.CPU.Requested != 1100 {
		t.Errorf("the DaemonSet pod must not count as a pod but must count for slots and requests: running %d assigned %d cpu %d", w.Running, w.Assigned, w.CPU.Requested)
	}
	if want := (Hidden{ControlPlaneNodes: 1, DaemonSetPods: 1}); snap.Hidden != want {
		t.Errorf("hidden %+v, want %+v", snap.Hidden, want)
	}
}

func TestCollectIncludesIndividually(t *testing.T) {
	get := answers(map[string]string{metricsNodesPath: metricsBody, summaryPath("w"): summaryBody, summaryPath("cp"): summaryBody})
	snap, err := collect(context.Background(), scopedCluster(), get, scope{includeControlPlane: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 2 || snap.Hidden != (Hidden{DaemonSetPods: 1}) {
		t.Errorf("with control plane: %d nodes, hidden %+v", len(snap.Nodes), snap.Hidden)
	}
	snap, err = collect(context.Background(), scopedCluster(), get, scope{includeDaemonSets: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].Running != 2 || snap.Hidden != (Hidden{ControlPlaneNodes: 1}) {
		t.Errorf("with daemonsets: nodes %+v, hidden %+v", snap.Nodes, snap.Hidden)
	}
}

func TestCollectShowsControlPlaneWhenNothingElseExists(t *testing.T) {
	only := dedicatedControlPlane("cp")
	cs := fake.NewClientset(only, testPod("app", "cp", corev1.PodRunning, "1", "1Gi"))
	snap, err := collect(context.Background(), cs, answers(map[string]string{metricsNodesPath: metricsBody, summaryPath("cp"): summaryBody}), scope{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].Running != 1 || snap.Hidden.ControlPlaneNodes != 0 {
		t.Fatalf("nodes %+v hidden %+v", snap.Nodes, snap.Hidden)
	}
	if len(snap.Notes) == 0 || !strings.Contains(snap.Notes[0], "every node is a dedicated control-plane node") {
		t.Errorf("notes %q", snap.Notes)
	}
}
