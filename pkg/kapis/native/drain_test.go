package native

import (
	"context"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
	"testing"
)

func TestGuardedDrain(t *testing.T) {
	n := &core.Node{ObjectMeta: meta.ObjectMeta{Name: "worker", UID: "node1"}}
	other := &core.Node{ObjectMeta: meta.ObjectMeta{Name: "spare", UID: "node2"}}
	other.Status.Conditions = []core.NodeCondition{{Type: core.NodeReady, Status: core.ConditionTrue}}
	if drainBlock(n, nil) == "" {
		t.Fatal("single node")
	}
	yes := true
	pod := &core.Pod{ObjectMeta: meta.ObjectMeta{Name: "app", UID: "pod1", Namespace: "demo", OwnerReferences: []meta.OwnerReference{{Kind: "ReplicaSet", Controller: &yes}}}, Spec: core.PodSpec{NodeName: "worker"}}
	pod.Spec.NodeSelector = map[string]string{"zone": "missing"}
	if candidate(n, []core.Node{*other}, pod) {
		t.Fatal("selector mismatch")
	}
	pod.Spec.NodeSelector = nil
	other.Spec.Taints = []core.Taint{{Key: "dedicated", Effect: core.TaintEffectNoSchedule}}
	if candidate(n, []core.Node{*other}, pod) {
		t.Fatal("untolerated taint")
	}
	other.Spec.Taints = nil
	k := fake.NewSimpleClientset(n, other, pod)
	evicted := false
	k.PrependReactor("create", "pods", func(a kt.Action) (bool, runtime.Object, error) {
		evicted = a.GetSubresource() == "eviction"
		return true, nil, nil
	})
	in := drainRequest{UID: "node1", Confirm: "worker"}
	run := func(ok bool) *problem {
		_, p := runDrain(context.Background(), k, n.Name, in, func(string) bool { return ok })
		return p
	}
	if run(true) == nil || run(false) == nil {
		t.Fatal("must check identity and permission")
	}
	in.Remaining = []string{"pod1"}
	if run(true) != nil || evicted {
		t.Fatal("cordon before eviction")
	}
	if run(true) != nil || !evicted {
		t.Fatal("must use eviction API")
	}
}
