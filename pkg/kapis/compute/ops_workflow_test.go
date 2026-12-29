package compute

import (
	"context"
	v1 "k8s.io/api/core/v1"
	policy "k8s.io/api/policy/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"testing"
	"time"
)

func TestObservationWindow(t *testing.T) {
	var s opsState
	p := testWork("one")
	p.Status.ContainerStatuses = []v1.ContainerStatus{{RestartCount: 240}}
	list := []*v1.Pod{&p}
	now := time.Now()
	counts, _, _ := s.snapshot(list, now)
	if counts[p.UID] != 0 {
		t.Fatal("historical restarts")
	}
	p.Status.ContainerStatuses[0].RestartCount += 5
	p.Status.Phase = v1.PodRunning
	p.Status.Conditions = []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}}
	counts, res, _ := s.snapshot(list, now.Add(time.Minute))
	if counts[p.UID] != 5 || len(res) != 1 {
		t.Fatal(counts, res)
	}
	counts, res, _ = s.snapshot(list, now.Add(12*time.Minute))
	if counts[p.UID] != 0 || len(res) != 1 {
		t.Fatal("stale counts or duplicate recovery")
	}
	_, res, _ = s.snapshot(nil, now.Add(25*time.Hour))
	if len(res) > 0 {
		t.Fatal("stale history")
	}
}
func TestMaintenanceJournalAndAccess(t *testing.T) {
	ctx := context.Background()
	a := testWorker("a")
	k := fake.NewSimpleClientset(&a)
	h := handler{client: k}
	u := &user.DefaultInfo{Name: "operator"}
	if h.checkJob(u, "a", nil) == nil {
		t.Fatal("missing authorizer")
	}
	h.access = auth.AuthorizerFunc(func(a auth.Attributes) (auth.Decision, string, error) {
		if a.GetResource() == "nodes" && a.GetVerb() == "patch" && a.GetName() == "a" {
			return auth.DecisionAllow, "", nil
		}
		return auth.DecisionDeny, "", nil
	})
	if h.checkJob(u, "a", []relocation{{Namespace: "demo", Name: "pod"}}) == nil {
		t.Fatal("eviction not authorized")
	}
	j := job{ID: "1", Node: "a", Start: time.Now(), Status: "执行中", Action: "cordon"}
	if err := h.saveJob(ctx, j, true); err != nil {
		t.Fatal(err)
	}
	if h.saveJob(ctx, j, true) == nil {
		t.Fatal("concurrent submission")
	}
	plan, e := h.buildPlan(ctx, "a")
	if e != nil {
		t.Fatal(e)
	}
	h.runJob(j, u, plan, nil)
	_, rows, e := h.readJobs(ctx)
	if e != nil || len(rows) != 1 || rows[0].Status != "已完成" {
		t.Fatal(rows, e)
	}
	node, _ := k.CoreV1().Nodes().Get(ctx, "a", meta.GetOptions{})
	if !node.Spec.Unschedulable || node.Annotations[maintenanceKey] != "1" {
		t.Fatal("cordon failed")
	}
	plan, e = h.buildPlan(ctx, "a")
	if e != nil {
		t.Fatal(e)
	}
	j.ID = "2"
	j.Action = "resume"
	if e = h.saveJob(ctx, j, true); e != nil {
		t.Fatal(e)
	}
	h.runJob(j, u, plan, nil)
	node, _ = k.CoreV1().Nodes().Get(ctx, "a", meta.GetOptions{})
	if node.Spec.Unschedulable {
		t.Fatal("resume failed")
	}
}

func TestMaintenanceDrain(t *testing.T) {
	a, b := testWorker("a"), testWorker("b")
	p := testWork("one")
	p.OwnerReferences[0].UID = "controller"
	k := fake.NewSimpleClientset(&a, &b, &p)
	h := handler{client: k, access: auth.AuthorizerFunc(func(a auth.Attributes) (auth.Decision, string, error) { return auth.DecisionAllow, "", nil })}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	plan, e := h.buildPlan(ctx, "a")
	if e != nil || len(plan.Pods) != 1 || len(plan.Pods[0].Notes) == 0 {
		t.Fatal(plan, e)
	}
	j := job{ID: "drain", Node: "a", Status: "执行中", Action: "drain", Start: time.Now(), Total: 1}
	if e = h.saveJob(ctx, j, true); e != nil {
		t.Fatal(e)
	}
	k.PrependReactor("create", "pods", func(act kt.Action) (bool, runtime.Object, error) {
		ev := act.(kt.CreateAction).GetObject().(*policy.Eviction)
		if act.GetSubresource() != "eviction" || *ev.DeleteOptions.Preconditions.UID != p.UID {
			t.Fatal("missing UID guard")
		}
		res := v1.SchemeGroupVersion.WithResource("pods")
		if e := k.Tracker().Delete(res, p.Namespace, p.Name); e != nil {
			t.Fatal(e)
		}
		q := p.DeepCopy()
		q.Name = "replacement"
		q.UID = "replacement"
		q.Spec.NodeName = "b"
		q.Status.Phase = v1.PodRunning
		q.Status.Conditions = []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}}
		return true, nil, k.Tracker().Create(res, q, q.Namespace)
	})
	if e = h.execute(ctx, &j, &user.DefaultInfo{Name: "alice"}, plan, plan.Pods); e != nil || j.Done != 1 {
		t.Fatal(e, j)
	}
}
