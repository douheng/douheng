/*
Copyright 2019 The KubeSphere Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package node

import (
	"encoding/json"
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAscend950DTAllocation(t *testing.T) {
	resources := v1.ResourceList{"huawei.com/npu": resource.MustParse("8"), "huawei.com/ub_rdma": resource.MustParse("1")}
	host := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: v1.NodeStatus{Allocatable: resources}}
	pod := &v1.Pod{Spec: v1.PodSpec{NodeName: host.Name, Containers: []v1.Container{{Resources: v1.ResourceRequirements{Requests: resources}}}}}
	(&nodesGetter{}).annotateNode(host, []*v1.Pod{pod})
	var devices []acceleratorAllocation
	if err := json.Unmarshal([]byte(host.Annotations[nodeAccelerators]), &devices); err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0] != (acceleratorAllocation{Resource: "huawei.com/npu", Kind: "NPU", Allocated: 8, Allocatable: 8}) {
		t.Fatalf("unexpected devices: %+v", devices)
	}
}

func TestAcceleratorAllocations(t *testing.T) {
	gpu := v1.ResourceName("nvidia.com/gpu")
	mig := v1.ResourceName("nvidia.com/mig-1g.5gb")
	npu := v1.ResourceName("huawei.com/Ascend910")
	host := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node1"},
		Status: v1.NodeStatus{Allocatable: v1.ResourceList{
			gpu: resource.MustParse("4"), mig: resource.MustParse("7"),
			npu: resource.MustParse("2"), v1.ResourceCPU: resource.MustParse("16"),
		}},
	}
	pod := func(node string, phase v1.PodPhase, requests v1.ResourceList) *v1.Pod {
		return &v1.Pod{
			Spec: v1.PodSpec{NodeName: node, Containers: []v1.Container{
				{Name: "workload", Resources: v1.ResourceRequirements{Requests: requests}},
			}},
			Status: v1.PodStatus{Phase: phase},
		}
	}
	pods := []*v1.Pod{
		pod("node1", v1.PodRunning, v1.ResourceList{gpu: resource.MustParse("2")}),
		pod("node1", v1.PodSucceeded, v1.ResourceList{gpu: resource.MustParse("4")}),
		pod("node2", v1.PodRunning, v1.ResourceList{gpu: resource.MustParse("3")}),
		pod("node1", v1.PodPending, v1.ResourceList{mig: resource.MustParse("1")}),
	}
	(&nodesGetter{}).annotateNode(host, pods)
	var resources []acceleratorAllocation
	if err := json.Unmarshal([]byte(host.Annotations[nodeAccelerators]), &resources); err != nil {
		t.Fatal(err)
	}
	if len(resources) != 3 ||
		resources[0] != (acceleratorAllocation{Resource: npu, Kind: "NPU", Allocatable: 2}) ||
		resources[1] != (acceleratorAllocation{Resource: gpu, Kind: "GPU", Allocated: 2, Allocatable: 4}) ||
		resources[2] != (acceleratorAllocation{Resource: mig, Kind: "GPU", Allocated: 1, Allocatable: 7, Partitioned: true}) {
		t.Fatalf("unexpected allocations: %+v", resources)
	}
}

func TestSharedRegistration(t *testing.T) {
	const key = "hami.io/node-nvidia-register"
	n := &v1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}}, Status: v1.NodeStatus{Allocatable: v1.ResourceList{"nvidia.com/gpu": resource.MustParse("8")}}}
	for raw, want := range map[string]bool{
		`[{"id":"a","count":4},{"id":"b","count":4}]`: true,
		`[{"id":"a","count":4},{"id":"a","count":4}]`: false,
		`[{"id":"a","count":10}]`:                     false,
		`[{"id":"a","count":1}]`:                      false,
		"invalid":                                     false,
	} {
		n.Annotations[key] = raw
		got, ok := acceleratorResource(n, "nvidia.com/gpu", nil)
		if !ok || got.Partitioned != want || got.Allocatable != 8 {
			t.Fatalf("%s: %+v", raw, got)
		}
	}
}
