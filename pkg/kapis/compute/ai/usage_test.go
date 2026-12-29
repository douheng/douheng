package ai

import (
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"testing"
)

func TestProjectCardUsage(t *testing.T) {
	key := v1.ResourceName("huawei.com/Ascend910")
	p := v1.Pod{}
	p.Name = "train"
	p.Status.Phase = v1.PodPending
	p.Spec.Containers = []v1.Container{{Resources: v1.ResourceRequirements{Requests: v1.ResourceList{key: resource.MustParse("2"), "huawei.com/Ascend910-2c": resource.MustParse("4")}}}}
	p.Spec.InitContainers = []v1.Container{{Resources: v1.ResourceRequirements{Requests: v1.ResourceList{key: resource.MustParse("4")}}}}
	bound := p
	bound.Name = "bound"
	bound.Spec.NodeName = "node"
	done := p
	done.Status.Phase = v1.PodSucceeded
	got := projectTasks([]v1.Pod{p, done, bound})
	if len(got) != 2 || got[0].Queued || !got[1].Queued || len(got[1].Resources) != 1 || got[1].Resources[string(key)] != 4 {
		t.Fatalf("wrong usage %+v", got)
	}
}
