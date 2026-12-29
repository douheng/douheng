package compute

import (
	"context"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"testing"
)

func TestMembership(t *testing.T) {
	ctx := context.Background()
	gpu := v1.ResourceList{"nvidia.com/gpu": resource.MustParse("1")}
	n := &v1.Node{ObjectMeta: meta.ObjectMeta{Name: "worker", Labels: map[string]string{"keep": "ok"}}, Status: v1.NodeStatus{Allocatable: gpu}}
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	h := handler{client: fake.NewSimpleClientset(n), pods: listers.NewPodLister(index)}
	if err := h.membership(ctx, "train", "worker", "T4", false); err != nil {
		t.Fatal(err)
	}
	if h.membership(ctx, "other", "worker", "T4", false) == nil {
		t.Fatal("node joined two pools")
	}
	p := &v1.Pod{ObjectMeta: meta.ObjectMeta{Name: "train"}, Spec: v1.PodSpec{NodeName: "worker", Containers: []v1.Container{{Resources: v1.ResourceRequirements{Requests: gpu}}}}}
	if err := index.Add(p); err != nil {
		t.Fatal(err)
	}
	if h.membership(ctx, "train", "worker", "", true) == nil {
		t.Fatal("busy node removed")
	}
	done := p.DeepCopy()
	done.Status.Phase = v1.PodSucceeded
	if err := index.Update(done); err != nil {
		t.Fatal(err)
	}
	if err := h.membership(ctx, "train", "worker", "", true); err != nil {
		t.Fatal(err)
	}
	result, err := h.client.CoreV1().Nodes().Get(ctx, "worker", meta.GetOptions{})
	if err != nil || len(result.Labels) != 1 || result.Labels["keep"] != "ok" {
		t.Fatal("unrelated labels changed", err)
	}
}
func TestWhole(t *testing.T) {
	for _, k := range []string{"nvidia.com/gpu.shared", "nvidia.com/mig-1g", "huawei.com/Ascend910-2c", "huawei.com/npu.shared", "huawei.com/ub_rdma", "cpu"} {
		if whole(k) {
			t.Fatal(k)
		}
	}
	if !whole("huawei.com/Ascend910") || !whole("huawei.com/npu") || !whole("nvidia.com/gpu") {
		t.Fatal("whole resource rejected")
	}
}
