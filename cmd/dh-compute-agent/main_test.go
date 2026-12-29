package main

import (
	api "k8s.io/kubelet/pkg/apis/podresources/v1"
	"strings"
	"testing"
)

func TestCollector(t *testing.T) {
	list := &api.ListPodResourcesResponse{PodResources: []*api.PodResources{{Name: "job", Namespace: "ai", Containers: []*api.ContainerResources{{Name: "train", Devices: []*api.ContainerDevices{{ResourceName: "nvidia.com/gpu", DeviceIds: []string{"GPU-123", "0", "GPU-456"}}}}}}}}
	if a := allocations(list); len(a) != 2 || a[0].Pod != "job" || a[1].UUID != "GPU-456" {
		t.Fatal(a)
	}
	p, err := processes([]byte("GPU-123, 99999999, /opt/python, 123\nGPU-456, 88888888, test, [N/A]\n"))
	if err != nil || len(p) != 2 || p[0].Name != "python" || *p[0].MemoryMiB != 123 || p[1].MemoryMiB != nil {
		t.Fatal(p, err)
	}
	if !containerID.MatchString("0::/kubepods.slice/cri-containerd-" + strings.Repeat("a", 64) + ".scope\n") {
		t.Fatal("cgroup")
	}
}

func TestAscend(t *testing.T) {
	list := &api.ListPodResourcesResponse{PodResources: []*api.PodResources{{Name: "job", Containers: []*api.ContainerResources{{Name: "main", Devices: []*api.ContainerDevices{
		{ResourceName: "huawei.com/npu", DeviceIds: []string{"npu-0", "npu-1", "GPU-1", "0", "npu-1x"}},
		{ResourceName: "huawei.com/ub_rdma", DeviceIds: []string{"npu-4"}},
	}}}}}}
	if a := allocations(list); len(a) != 2 || a[0].DeviceID != "npu-0" || a[1].UUID != "" {
		t.Fatal(a)
	}
	const header = "| NPU ID | Process id | Process name | Process memory(MB) | Process id in container |\n"
	const rows = "+====+\n| No running processes found in NPU 0 |\n| 1 | 99999999 | /bin/python --flag | 124 | 1 |\n| 1 | 88888888 | train | N/A | 2 |\n"
	items, seen := ascendProcesses([]byte(header + rows))
	if !seen["npu-0"] || !seen["npu-1"] || seen["npu-2"] || len(items) != 2 || items[0].PID != 99999999 || items[0].DeviceID != "npu-1" || items[0].Name != "python" || *items[0].MemoryMiB != 124 || items[1].MemoryMiB != nil {
		t.Fatal(items, seen)
	}
	for _, invalid := range []string{rows, header + rows + "| invalid |", header + "| 0 | -1 | test | 100 | 1 |"} {
		if items, seen := ascendProcesses([]byte(invalid)); len(items)+len(seen) != 0 {
			t.Fatal(items, seen)
		}
	}
}
