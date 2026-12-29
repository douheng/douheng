package compute

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"kubesphere.io/kubesphere/pkg/computeagent"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func TestAdmission(t *testing.T) {
	cm := &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: prefix + "training", Namespace: namespace, Labels: map[string]string{ownerKey: "pool"}}, Data: map[string]string{"enabled": "true", "maxCards": "2", "projects": "dev", "workspaces": "research"}}
	ns := &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: "demo", Labels: map[string]string{"kubesphere.io/workspace": "research"}}}
	dev := &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: "dev"}}
	denied := &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: "test"}}
	a := PoolAdmission{Reader: clientfake.NewClientBuilder().WithObjects(cm, ns, dev, denied).Build()}
	for _, tc := range []struct {
		ns, pool, node, amount string
		ok                     bool
	}{
		{"demo", "training", "", "2", true}, {"dev", "training", "", "1", true}, {"test", "training", "", "1", false}, {"demo", "training", "", "3", false}, {"dev", "training", "worker", "1", false}, {"demo", "", "", "1", false}, {"test", "", "", "0", true},
	} {
		p := v1.Pod{Spec: v1.PodSpec{NodeName: tc.node, NodeSelector: map[string]string{poolKey: tc.pool}, Containers: []v1.Container{{Resources: v1.ResourceRequirements{Requests: v1.ResourceList{"nvidia.com/gpu": resource.MustParse(tc.amount)}}}}}}
		req := admission.Request{}
		req.Namespace = tc.ns
		req.Object.Raw, _ = json.Marshal(p)
		if r := a.Handle(context.Background(), req); r.Allowed != tc.ok {
			t.Errorf("%+v got %+v", tc, r.Result)
		}
	}
}

func TestQuotaAPI(t *testing.T) {
	k := fake.NewSimpleClientset()
	c := restful.NewContainer()
	Register(c, k, nil)
	query := func(method, path, body string, want int) {
		r := httptest.NewRequest(method, "/kapis/compute.douheng.cn/v1alpha1/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	query("PUT", "quotas/dev", `{"hard":{"cpu":3}}`, 400)
	query("PUT", "quotas/dev", `{"hard":{"nvidia.com/gpu":-1}}`, 400)
	query("PUT", "quotas/dev", `{"hard":{"nvidia.com/gpu":2,"huawei.com/Ascend910":0,"huawei.com/npu":8}}`, 200)
	q, err := k.CoreV1().ResourceQuotas("dev").Get(context.Background(), quotaName, meta.GetOptions{})
	if err != nil || len(q.Spec.Hard) != 3 {
		t.Fatal(q, err)
	}
	if value := q.Spec.Hard["requests.huawei.com/npu"]; value.Value() != 8 {
		t.Fatal(value)
	}
	if value := q.Spec.Hard["requests.nvidia.com/gpu"]; value.Value() != 2 {
		t.Fatal(value)
	}
	query("PUT", "quotas/dev", `{"version":"stale","hard":{"nvidia.com/gpu":4}}`, 400)
	query("GET", "quotas", "", 200)
	query("DELETE", "quotas/dev?version=stale", "", 400)
	query("DELETE", "quotas/dev", "", 200)
	query("POST", "pools", `{"name":"train","enabled":true,"projects":["a"],"maxCards":1}`, 200)
	query("POST", "pools", `{"name":"bad","projects":["*"]}`, 400)
}

func TestDeviceCorrelation(t *testing.T) {
	id := strings.Repeat("b", 64)
	a := computeagent.Allocation{Namespace: "dev", Pod: "work", Container: "main", UUID: "GPU-1"}
	pod := &v1.Pod{ObjectMeta: meta.ObjectMeta{Name: "work", Namespace: "dev"}, Spec: v1.PodSpec{NodeName: "node1"}, Status: v1.PodStatus{Phase: v1.PodRunning, ContainerStatuses: []v1.ContainerStatus{{Name: "main", ContainerID: "containerd://" + id, State: v1.ContainerState{Running: &v1.ContainerStateRunning{}}}}}}
	report := computeagent.Report{At: time.Now(), Allocations: []computeagent.Allocation{a, {Namespace: "other", Pod: "work", Container: "main"}}, Processes: []computeagent.Process{{UUID: "GPU-1", ContainerID: id}, {UUID: "GPU-1"}}}
	correlate(&report, []*v1.Pod{pod}, "node1")
	if len(report.Allocations) != 1 || report.Processes[0].Owner == nil || *report.Processes[0].Owner != a || report.Processes[1].Owner != nil || report.Processes[0].ContainerID != "" {
		t.Fatal(report)
	}
	pod.Annotations = map[string]string{"huawei.com/kltDev": "npu-0,npu-1", "huawei.com/AscendReal": "npu-1,npu-2"}
	report = computeagent.Report{At: time.Now(), Processes: []computeagent.Process{{DeviceID: "npu-1", ContainerID: id}, {DeviceID: "npu-1"}}}
	for _, device := range []string{"npu-0", "npu-1", "npu-2"} {
		a.UUID, a.DeviceID = "", device
		report.Allocations = append(report.Allocations, a)
	}
	correlate(&report, []*v1.Pod{pod}, "node1")
	if !report.AscendConflict || len(report.Allocations) != 1 || report.Allocations[0].DeviceID != "npu-1" || report.Processes[0].Owner == nil || *report.Processes[0].Owner != report.Allocations[0] || report.Processes[1].Owner != nil {
		t.Fatal(report)
	}
}

func TestInspection(t *testing.T) {
	n := &v1.Node{ObjectMeta: meta.ObjectMeta{Name: "worker", Labels: map[string]string{poolKey: "t"}}, Status: v1.NodeStatus{Conditions: []v1.NodeCondition{{Type: v1.NodeDiskPressure, Status: v1.ConditionTrue}}}}
	if len(inspectNode(n)) != 3 {
		t.Fatal(inspectNode(n))
	}
	if diagnosis("Pending", "Insufficient nvidia.com/gpu") == "" {
		t.Fatal("missing advice")
	}
}

func TestWaitingAllocation(t *testing.T) {
	now := time.Now()
	pod := &v1.Pod{ObjectMeta: meta.ObjectMeta{Name: "pending", Namespace: "dev"}, Spec: v1.PodSpec{NodeName: "worker", Containers: []v1.Container{{Name: "main"}}}, Status: v1.PodStatus{Phase: v1.PodPending}}
	for _, device := range []string{"GPU-1", "npu-0"} {
		a := computeagent.Allocation{Namespace: "dev", Pod: "pending", Container: "main", UUID: device}
		if device == "npu-0" {
			a.DeviceID = device
			a.UUID = ""
		}
		check := func(p *v1.Pod, want int) {
			r := computeagent.Report{At: now, Allocations: []computeagent.Allocation{a}, Processes: []computeagent.Process{{UUID: a.UUID, DeviceID: a.DeviceID}}}
			correlate(&r, []*v1.Pod{p}, "worker")
			if len(r.Allocations) != want || want == 1 && !r.Allocations[0].Waiting || r.Processes[0].Owner != nil {
				t.Fatal(r)
			}
		}
		check(pod, 1)
		p := pod.DeepCopy()
		p.Status.ContainerStatuses = []v1.ContainerStatus{{Name: "main", State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}}}}
		check(p, 1)
		p.Status.Phase = v1.PodSucceeded
		check(p, 0)
		p = pod.DeepCopy()
		p.Spec.NodeName = "different"
		check(p, 0)
		p = pod.DeepCopy()
		p.CreationTimestamp = meta.NewTime(now.Add(time.Minute))
		check(p, 0)
		p = pod.DeepCopy()
		p.Spec.Containers[0].Name = "other"
		check(p, 0)
	}
}
