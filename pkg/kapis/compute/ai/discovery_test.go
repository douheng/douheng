package ai

import (
	"context"
	"reflect"
	"testing"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCollectorTargets(t *testing.T) {
	ctx := context.Background()
	ds := &apps.DaemonSet{ObjectMeta: meta.ObjectMeta{Name: "dh-compute-agent", Namespace: "system"}}
	spec := &ds.Spec.Template.Spec
	spec.NodeSelector = map[string]string{"kubernetes.io/os": "linux", "nvidia.com/gpu.present": "true"}
	spec.Affinity = &v1.Affinity{NodeAffinity: &v1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{NodeSelectorTerms: emptyTargets()}}}
	n := &v1.Node{ObjectMeta: meta.ObjectMeta{Name: "added", Labels: spec.NodeSelector}, Status: v1.NodeStatus{Capacity: v1.ResourceList{"nvidia.com/gpu": resource.MustParse("2")}}}
	api := fake.NewClientBuilder().WithObjects(ds, n).Build()
	key := client.ObjectKeyFromObject(ds)
	run := func() []v1.NodeSelectorTerm {
		t.Helper()
		if err := refreshTargets(ctx, api, key, "nvidia"); err != nil {
			t.Fatal(err)
		}
		if err := api.Get(ctx, key, ds); err != nil {
			t.Fatal(err)
		}
		return ds.Spec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	}
	if !reflect.DeepEqual(run(), emptyTargets()) {
		t.Fatal("unmanaged collector updated")
	}
	ds.Annotations = map[string]string{group + "/discover": "nvidia"}
	if err := api.Update(ctx, ds); err != nil {
		t.Fatal(err)
	}
	if got := run(); len(got) != 1 || len(got[0].MatchFields) != 1 || got[0].MatchFields[0].Values[0] != "added" {
		t.Fatal(got)
	}
	version := ds.ResourceVersion
	run()
	if version != ds.ResourceVersion {
		t.Fatal("unnecessary rollout")
	}
	if err := api.Delete(ctx, n); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run(), emptyTargets()) {
		t.Fatal("stale target")
	}
	custom := emptyTargets()
	custom[0].MatchExpressions[0].Key = "custom"
	ds.Spec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms = custom
	if err := api.Update(ctx, ds); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run(), custom) {
		t.Fatal("custom constraint overwritten")
	}
}

func TestCollectorVendor(t *testing.T) {
	n := &v1.Node{ObjectMeta: meta.ObjectMeta{Labels: map[string]string{"kubernetes.io/os": "linux", "node.kubernetes.io/npu.chip.name": "Ascend950DT"}}}
	n.Status.Capacity = v1.ResourceList{"huawei.com/npu": resource.MustParse("4")}
	if collectorVendor(n) != "" {
		t.Fatal("unsupported capacity")
	}
	n.Status.Capacity["huawei.com/npu"] = resource.MustParse("8")
	if collectorVendor(n) != "ascend" {
		t.Fatal("missing Ascend")
	}
	n.Labels["kubernetes.io/os"] = "windows"
	if collectorVendor(n) != "" {
		t.Fatal("non-linux node")
	}
}
