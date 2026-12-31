package compute

import (
	"strings"
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAscend950DTCapacity(t *testing.T) {
	resources := v1.ResourceList{"huawei.com/npu": resource.MustParse("8"), "huawei.com/ub_rdma": resource.MustParse("1")}
	n := v1.Node{ObjectMeta: meta.ObjectMeta{Name: "worker"}, Status: v1.NodeStatus{Allocatable: resources}}
	p := &v1.Pod{Spec: v1.PodSpec{NodeName: n.Name, Containers: []v1.Container{{Resources: v1.ResourceRequirements{Requests: resources, Limits: resources}}}}}
	rows := capacityRows([]v1.Node{n}, []*v1.Pod{p}, nil)
	if len(rows) != 1 || rows[0].Resource != "huawei.com/npu" || rows[0].Total != 8 || rows[0].Allocated != 8 || rows[0].Remaining != 0 {
		t.Fatalf("unexpected NPU capacity: %+v", rows)
	}
	n.Labels = map[string]string{"node.kubernetes.io/npu.chip.name": "Ascend950DT"}
	n.Status.Conditions = []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}}
	delete(n.Status.Allocatable, "huawei.com/npu")
	if findings := inspectNode(&n); len(findings) != 1 || findings[0].Check != "未注册整卡" {
		t.Fatalf("missing NPU not detected: %+v", findings)
	}
	if strings.Contains(diagnosis("Pending", "Insufficient huawei.com/ub_rdma"), "空闲卡") {
		t.Fatal("RDMA shortage reported as missing NPU capacity")
	}
}

func TestCapacityAndTaskReasons(t *testing.T) {
	const gpu = "nvidia.com/gpu"
	n := v1.Node{ObjectMeta: meta.ObjectMeta{Name: "node1", Labels: map[string]string{poolKey: "dev", modelKey: "A100"}}, Status: v1.NodeStatus{Conditions: []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}}, Allocatable: v1.ResourceList{gpu: resource.MustParse("4")}}}
	p := &v1.Pod{Spec: v1.PodSpec{NodeName: n.Name, Containers: []v1.Container{{Resources: v1.ResourceRequirements{Requests: v1.ResourceList{gpu: resource.MustParse("1")}}}}}}
	done := p.DeepCopy()
	done.Status.Phase = v1.PodSucceeded
	rows := func(enabled bool) capacityRow {
		return capacityRows([]v1.Node{n}, []*v1.Pod{p, done}, map[string]pool{"dev": {Enabled: enabled, Title: "训练池"}})[0]
	}
	if row := rows(true); row.Allocated != 1 || row.Eligible != 3 || row.PoolTitle != "训练池" || rows(false).Eligible != 0 {
		t.Fatal(row)
	}
	limited := capacityRows([]v1.Node{n}, []*v1.Pod{p}, map[string]pool{"dev": {Enabled: true, MaxCards: 2}})[0]
	if limited.SinglePodMax != 2 || limited.Eligible != 3 || limited.Remaining != 3 {
		t.Fatal(limited)
	}
	delete(n.Labels, poolKey)
	if r := rows(true); r.Eligible != 0 || r.Remaining != 3 || len(r.Reasons) == 0 {
		t.Fatal(r)
	}
	n.Labels[poolKey] = "dev"
	n.Labels[group+"/isolated"] = "true"
	if rows(true).Eligible != 0 {
		t.Fatal("isolated")
	}
	delete(n.Labels, group+"/isolated")
	n.Spec.Unschedulable = true
	if rows(true).Eligible != 0 {
		t.Fatal("cordon")
	}
	n.Spec.Unschedulable = false
	n.Spec.Taints = []v1.Taint{{Key: "dedicated", Effect: v1.TaintEffectNoSchedule}}
	if rows(true).Eligible != 0 {
		t.Fatal("taint")
	}
	now := time.Now()
	p.CreationTimestamp = meta.NewTime(now.Add(-70 * time.Second))
	p.Status.Phase = v1.PodPending
	p.Status.InitContainerStatuses = []v1.ContainerStatus{{Name: "init", State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}
	p.Status.ContainerStatuses = []v1.ContainerStatus{{State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}}}}
	if s, m, a, d := taskState(p, now); s != "ImagePullBackOff" || m != "init" || a == "" || d != 70 {
		t.Fatal(s, m, a, d)
	}
	p.Status.Conditions = []v1.PodCondition{{Type: v1.PodScheduled, Status: v1.ConditionFalse, Message: "Insufficient nvidia.com/gpu"}}
	if s, _, a, _ := taskState(p, now); s != "Pending" || !strings.Contains(a, "空闲卡") {
		t.Fatal(s, a)
	}
	p.DeletionTimestamp = &p.CreationTimestamp
	if s, _, _, d := taskState(p, now); s != "Terminating" || d != 0 {
		t.Fatal(s, d)
	}
}

func TestStudioOptions(t *testing.T) {
	n := v1.Node{ObjectMeta: meta.ObjectMeta{Name: "a", Labels: map[string]string{poolKey: "dev", modelKey: "950DT", "kubernetes.io/arch": "arm64"}}, Status: v1.NodeStatus{Conditions: []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}}, Allocatable: v1.ResourceList{"huawei.com/npu": resource.MustParse("8")}}}
	n.Spec.Taints = []v1.Taint{{Key: "huawei.com/npu", Effect: v1.TaintEffectNoSchedule}}
	other := n.DeepCopy()
	other.Name = "b"
	other.Labels[poolKey] = "other"
	got := studioOptions([]v1.Node{n, *other}, nil, []pool{{Name: "dev", Enabled: true, MaxCards: 2}})
	if len(got) != 1 || got[0]["arch"] != "arm64" || got[0]["max"] != int64(2) || got[0]["node"] != nil {
		t.Fatalf("unexpected options %+v", got)
	}
}

func TestRegisteredSharesAreNotWholeCards(t *testing.T) {
	n := v1.Node{ObjectMeta: meta.ObjectMeta{Name: "shared", Labels: map[string]string{poolKey: "p", modelKey: "gpu"}, Annotations: map[string]string{
		"hami.io/node-nvidia-register": `[{"id":"GPU-1","count":8}]`,
	}}, Status: v1.NodeStatus{Allocatable: v1.ResourceList{"nvidia.com/gpu": resource.MustParse("8")}, Conditions: []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}}}}
	rows := capacityRows([]v1.Node{n}, nil, map[string]pool{"p": {Enabled: true}})
	if !shared(&n) || len(rows) != 1 || rows[0].Eligible != 0 || rows[0].SinglePodMax != 0 {
		t.Fatal(rows)
	}
	delete(n.Annotations, "hami.io/node-nvidia-register")
	if shared(&n) || capacityRows([]v1.Node{n}, nil, map[string]pool{"p": {Enabled: true}})[0].Eligible != 8 {
		t.Fatal("ordinary node affected")
	}
}
