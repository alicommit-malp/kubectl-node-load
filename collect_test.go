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

func TestCollectWithMetricsServer(t *testing.T) {
	get := func(_ context.Context, path string) ([]byte, error) {
		if path != metricsNodesPath {
			t.Errorf("unexpected request %s", path)
		}
		return []byte(metricsBody), nil
	}
	snap, err := collect(context.Background(), testCluster(), get, "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "metrics-server" || snap.UsageNote != "" {
		t.Fatalf("source %q note %q", snap.UsageSource, snap.UsageNote)
	}
	a, b := snap.Nodes[0], snap.Nodes[1]
	if a.Running != 2 || a.Assigned != 3 || a.PodCapacity != 110 {
		t.Errorf("node a pods: running %d assigned %d capacity %d", a.Running, a.Assigned, a.PodCapacity)
	}
	if a.CPU.Requested != 1750 || a.Memory.Requested != 2<<30+512<<20 {
		t.Errorf("node a requests: cpu %d mem %d", a.CPU.Requested, a.Memory.Requested)
	}
	if !a.CPU.HasUsage || a.CPU.Used != 1500 || a.Memory.Used != 2<<30 {
		t.Errorf("node a usage: %+v %+v", a.CPU, a.Memory)
	}
	if b.CPU.Used != 250 || b.Memory.Used != 1<<30 || b.Running != 0 {
		t.Errorf("node b: %+v %+v running %d", b.CPU, b.Memory, b.Running)
	}
	if !a.Ready || len(a.Conditions) != 1 || a.Conditions[0] != "DiskPressure" {
		t.Errorf("node a conditions: ready %v %v", a.Ready, a.Conditions)
	}
}

func TestCollectFallsBackToKubelet(t *testing.T) {
	get := func(_ context.Context, path string) ([]byte, error) {
		switch path {
		case metricsNodesPath:
			return nil, errors.New("the server could not find the requested resource")
		case "/api/v1/nodes/a/proxy/stats/summary":
			return []byte(`{"node":{"cpu":{"usageNanoCores":2000000000},"memory":{"workingSetBytes":1073741824}}}`), nil
		default:
			return nil, errors.New("forbidden")
		}
	}
	snap, err := collect(context.Background(), testCluster(), get, "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "kubelet" {
		t.Fatalf("source %q", snap.UsageSource)
	}
	if !strings.Contains(snap.UsageNote, "1 of 2 nodes") || !strings.Contains(snap.UsageNote, "forbidden") {
		t.Errorf("note %q", snap.UsageNote)
	}
	a, b := snap.Nodes[0], snap.Nodes[1]
	if !a.CPU.HasUsage || a.CPU.Used != 2000 || a.Memory.Used != 1<<30 {
		t.Errorf("node a usage: %+v %+v", a.CPU, a.Memory)
	}
	if b.CPU.HasUsage || b.Memory.HasUsage {
		t.Errorf("node b must have no usage reading")
	}
}

func TestCollectWithoutAnyUsage(t *testing.T) {
	get := func(context.Context, string) ([]byte, error) { return nil, errors.New("forbidden") }
	snap, err := collect(context.Background(), testCluster(), get, "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageSource != "" || !strings.Contains(snap.UsageNote, "bars show requests") {
		t.Fatalf("source %q note %q", snap.UsageSource, snap.UsageNote)
	}
	if snap.Nodes[0].CPU.HasUsage {
		t.Error("node a must have no usage reading")
	}
	if snap.Nodes[0].CPU.Requested != 1750 {
		t.Errorf("requests must still be collected, got %d", snap.Nodes[0].CPU.Requested)
	}
}

func TestCollectNotesNodesMissingFromMetrics(t *testing.T) {
	get := func(context.Context, string) ([]byte, error) {
		return []byte(`{"items":[{"metadata":{"name":"a"},"usage":{"cpu":"1","memory":"1Gi"}}]}`), nil
	}
	snap, err := collect(context.Background(), testCluster(), get, "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.UsageNote != "metrics-server has no reading for 1 of 2 nodes" {
		t.Errorf("note %q", snap.UsageNote)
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
	if _, err := collect(ctx, testCluster(), get, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestCollectWithSelector(t *testing.T) {
	batch := testNode("a")
	batch.Labels = map[string]string{"pool": "batch"}
	cs := fake.NewClientset(batch, testNode("b"),
		testPod("on-a", "a", corev1.PodRunning, "1", "1Gi"),
		testPod("on-b", "b", corev1.PodRunning, "1", "1Gi"))
	get := func(context.Context, string) ([]byte, error) { return []byte(metricsBody), nil }
	snap, err := collect(context.Background(), cs, get, "pool=batch")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].Name != "a" || snap.Nodes[0].Running != 1 {
		t.Fatalf("got %+v", snap.Nodes)
	}
	if snap.UsageNote != "" {
		t.Errorf("metrics of nodes outside the selection must not raise a note: %q", snap.UsageNote)
	}
}
