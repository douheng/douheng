package compute

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	policy "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

func testWorker(name string) v1.Node {
	return v1.Node{ObjectMeta: meta.ObjectMeta{Name: name, UID: types.UID(name)}, Status: v1.NodeStatus{Conditions: []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}}, Allocatable: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1"), v1.ResourcePods: resource.MustParse("10")}}}
}
func testWork(name string) v1.Pod {
	ctrl := true
	return v1.Pod{ObjectMeta: meta.ObjectMeta{Name: name, Namespace: "demo", UID: types.UID(name), OwnerReferences: []meta.OwnerReference{{Kind: "ReplicaSet", Name: "app", Controller: &ctrl}}}, Spec: v1.PodSpec{NodeName: "a", Containers: []v1.Container{{Name: "worker", Resources: v1.ResourceRequirements{Requests: v1.ResourceList{v1.ResourceCPU: resource.MustParse("600m")}}}}}}
}
func TestPreviewCapacityAndBudget(t *testing.T) {
	nodes := []v1.Node{testWorker("a"), testWorker("b")}
	pods := []v1.Pod{testWork("one"), testWork("two")}
	a := planMaintenance("a", nodes, pods, nil)
	if len(a) != 2 || len(a[0].Block) != 0 || a[0].Candidate != "b" || len(a[1].Block) == 0 {
		t.Fatal(a)
	}
	budget := policy.PodDisruptionBudget{ObjectMeta: meta.ObjectMeta{Name: "protect", Namespace: "demo"}, Spec: policy.PodDisruptionBudgetSpec{Selector: &meta.LabelSelector{}}}
	if len(planMaintenance("a", nodes, pods, []policy.PodDisruptionBudget{budget})[0].Block) == 0 {
		t.Fatal("ignored budget")
	}
	nodes[1].Spec.Taints = []v1.Taint{{Key: "reserved", Effect: v1.TaintEffectNoSchedule}}
	if planMaintenance("a", nodes, pods, nil)[0].Candidate != "" {
		t.Fatal("ignored taint")
	}
	pods[0].OwnerReferences[0].Kind = "DaemonSet"
	pods[1].Spec.Volumes = []v1.Volume{{Name: "tmp", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{}}}}
	a = planMaintenance("a", nodes, pods, nil)
	if !a[0].Skip || !strings.Contains(a[1].Block[0], "tmp") {
		t.Fatal(a)
	}
}
func TestOperationsAPI(t *testing.T) {
	n := testWorker("a")
	n.Labels = map[string]string{"node-role.kubernetes.io/control-plane": ""}
	p := testWork("one")
	p.Spec.Volumes = []v1.Volume{{VolumeSource: v1.VolumeSource{PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{ClaimName: "db"}}}}
	p.Status.ContainerStatuses = []v1.ContainerStatus{{Name: "worker", State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}, LastTerminationState: v1.ContainerState{Terminated: &v1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}}}
	old := &v1.Event{ObjectMeta: meta.ObjectMeta{Name: "old", Namespace: "demo"}, InvolvedObject: v1.ObjectReference{UID: "old"}, Reason: "stale", Type: v1.EventTypeWarning}
	current := old.DeepCopy()
	current.Name = "current"
	current.InvolvedObject.UID = p.UID
	current.Reason = "FailedMount"
	claim := &v1.PersistentVolumeClaim{ObjectMeta: meta.ObjectMeta{Name: "db", Namespace: "demo"}, Spec: v1.PersistentVolumeClaimSpec{VolumeName: "pv"}}
	volume := &v1.PersistentVolume{ObjectMeta: meta.ObjectMeta{Name: "pv"}, Spec: v1.PersistentVolumeSpec{PersistentVolumeSource: v1.PersistentVolumeSource{Local: &v1.LocalVolumeSource{Path: "/data"}}}}
	k := fake.NewSimpleClientset(&n, &p, claim, volume, old, current)
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	if err := idx.Add(&p); err != nil {
		t.Fatal(err)
	}
	c := restful.NewContainer()
	Register(c, k, listers.NewPodLister(idx))
	get := func(path string) string {
		w := httptest.NewRecorder()
		c.ServeHTTP(w, httptest.NewRequest("GET", "/kapis/compute.douheng.cn/v1alpha1/"+path, nil))
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	summary := get("operations?full=true")
	if !strings.Contains(summary, "PVC 未绑定") || !strings.Contains(summary, "worker/memory") || !strings.Contains(summary, `"cpu": 600`) && !strings.Contains(summary, `"cpu":600`) {
		t.Fatal(summary)
	}
	healthy := testWork("healthy")
	healthy.Status.Phase = v1.PodRunning
	healthy.Status.Conditions = []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}}
	if err := idx.Add(&healthy); err != nil {
		t.Fatal(err)
	}
	var compact struct {
		Total  int
		Health clusterHealth
		Pods   []podReport
	}
	if err := json.Unmarshal([]byte(get("operations?summary=true")), &compact); err != nil || compact.Health.Pods != (availability{Ready: 1, Total: 2}) || compact.Total != 2 || len(compact.Pods) != 1 || compact.Pods[0].Name != "one" {
		t.Fatal(err, compact)
	}
	diag := get("diagnoses/demo/one")
	if !strings.Contains(diag, "OOMKilled") || !strings.Contains(diag, "FailedMount") || strings.Contains(diag, "stale") {
		t.Fatal(diag)
	}
	var result struct {
		Protected bool
		Pods      []relocation
	}
	if err := json.Unmarshal([]byte(get("maintenance/a")), &result); err != nil || !result.Protected || len(result.Pods) != 1 || !strings.Contains(strings.Join(result.Pods[0].Block, ","), "本地卷") {
		t.Fatal(err, result)
	}
	for _, action := range k.Actions() {
		if action.GetVerb() != "list" && action.GetVerb() != "get" {
			t.Fatal(action)
		}
	}
}

func TestMixedSchedulingDiagnosis(t *testing.T) {
	msg := "0/3 nodes are available: 1 node(s) didn't match Pod's node affinity/selector, 1 node(s) had untolerated taint(s), 1 Insufficient cpu."
	got := diagnosis("FailedScheduling", msg)
	for _, want := range []string{"节点选择器", "污点", "CPU"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
}

func TestHealthSnapshot(t *testing.T) {
	var h clusterHealth
	for _, p := range []podReport{
		{Phase: "Running", State: "Ready"}, {Phase: "Running", State: "CrashLoopBackOff"},
		{Phase: "Failed", State: "Evicted"}, {Phase: "Succeeded"}, {Phase: "Running", State: "Terminating"},
	} {
		h.observePod(p)
	}
	if h.Pods != (availability{Ready: 1, Total: 2}) || h.Failed != 1 || h.Terminating != 1 {
		t.Fatal(h)
	}
}
