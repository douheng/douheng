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
	"sort"
	"strconv"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"kubesphere.io/kubesphere/pkg/kapis/compute/cardusage"
)

const nodeAccelerators = "node.kubesphere.io/accelerators"

type acceleratorAllocation struct {
	Resource    v1.ResourceName `json:"resource"`
	Kind        string          `json:"kind"`
	Allocated   int64           `json:"allocated"`
	Allocatable int64           `json:"allocatable"`
	Partitioned bool            `json:"partitioned,omitempty"`
}

func annotateAccelerators(node *v1.Node, requests map[v1.ResourceName]resource.Quantity) {
	delete(node.Annotations, nodeAccelerators)
	var devices []acceleratorAllocation
	for name, capacity := range node.Status.Capacity {
		if capacity.Sign() <= 0 {
			continue
		}
		if _, exists := node.Status.Allocatable[name]; !exists {
			if device, ok := acceleratorResource(node, name, requests); ok {
				devices = append(devices, device)
			}
		}
	}
	for name := range node.Status.Allocatable {
		if device, ok := acceleratorResource(node, name, requests); ok {
			devices = append(devices, device)
		}
	}
	if len(devices) == 0 {
		return
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].Resource < devices[j].Resource })
	raw, err := json.Marshal(devices)
	if err == nil {
		node.Annotations[nodeAccelerators] = string(raw)
	}
}

func acceleratorResource(node *v1.Node, name v1.ResourceName, requests map[v1.ResourceName]resource.Quantity) (acceleratorAllocation, bool) {
	key := string(name)
	device := acceleratorAllocation{Resource: name}
	switch {
	case key == "nvidia.com/gpu", key == "nvidia.com/gpu.shared", strings.HasPrefix(key, "nvidia.com/mig-"):
		device.Kind = "GPU"
		replicasKey := strings.TrimSuffix(key, ".shared") + ".replicas"
		replicas, _ := strconv.Atoi(node.Labels[replicasKey])
		device.Partitioned = key != "nvidia.com/gpu" || replicas > 1 || cardusage.HAMiSlots(node)
	case key == "huawei.com/npu", strings.HasPrefix(key, "huawei.com/Ascend"):
		device.Kind = "NPU"
		device.Partitioned = strings.Contains(strings.TrimPrefix(key, "huawei.com/"), "-") || strings.HasSuffix(key, ".shared")
	default:
		return device, false
	}

	desired, available := requests[name], node.Status.Allocatable[name]
	device.Allocated, device.Allocatable = desired.Value(), available.Value()
	return device, true
}
