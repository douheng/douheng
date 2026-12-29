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

package prometheus

import (
	"fmt"
	"strings"
)

const (
	nvidiaDevice = "node,UUID,gpu,GPU_I_ID"
	ascendDevice = "node,id"
)

func acceleratorMemorySum(devices string) string {
	return "sum by (node) (" + devices + ")"
}

func memoryGauge(metric, device string, minimum int, factor int64) string {
	// Exporters can report negative or very large sentinel values when a field is unsupported.
	series := metric + `{node!="",$1}`
	return fmt.Sprintf("max by (%s) ((%s >= %d) and (%s < 1e15)) * %d", device, series, minimum, series, factor)
}

func matchedMemory(used, total, device string, capacity bool) string {
	if capacity {
		used, total = total, used
	}
	return fmt.Sprintf("((%s) and on (%s) (%s))", used, device, total)
}

func nvidiaMemory(capacity bool) string {
	return "sum by (node,gpu) (" + nvidiaCardMemory(capacity) + ")"
}

func nvidiaCardMemory(capacity bool) string {
	used := memoryGauge("DCGM_FI_DEV_FB_USED_BYTES", nvidiaDevice, 0, 1)
	total := memoryGauge("DCGM_FI_DEV_FB_CAPACITY_BYTES", nvidiaDevice, 1, 1)
	modern := matchedMemory(used, total, nvidiaDevice, capacity)

	used = memoryGauge("DCGM_FI_DEV_FB_USED", nvidiaDevice, 0, 1048576)
	free := memoryGauge("DCGM_FI_DEV_FB_FREE", nvidiaDevice, 0, 1048576)
	legacy := matchedMemory(used, fmt.Sprintf("((%s) + on (%s) (%s)) > 0", used, nvidiaDevice, free), nvidiaDevice, capacity)
	paired := fmt.Sprintf("%s or on (%s) %s", modern, nvidiaDevice, legacy)
	// Some exporters expose both the physical GPU and its MIG instances.
	// Prefer the physical GPU when present and aggregate instances otherwise.
	physical := strings.ReplaceAll(paired, `{node!="",`, `{node!="",GPU_I_ID="",`)
	partitions := strings.ReplaceAll(paired, `{node!="",`, `{node!="",GPU_I_ID!="",`)
	return fmt.Sprintf("(%s) or on (node,gpu) (%s)", physical, partitions)
}

func ascendMemory(capacity bool) string {
	// Prefer HBM per device. DDR is a fallback for devices that only expose it.
	hbm := matchedMemory(
		memoryGauge("npu_chip_info_hbm_used_memory", ascendDevice, 0, 1000000),
		memoryGauge("npu_chip_info_hbm_total_memory", ascendDevice, 1, 1000000), ascendDevice, capacity)
	ddr := matchedMemory(
		memoryGauge("npu_chip_info_used_memory", ascendDevice, 0, 1000000),
		memoryGauge("npu_chip_info_total_memory", ascendDevice, 1, 1000000), ascendDevice, capacity)
	return fmt.Sprintf("%s or on (%s) %s", hbm, ascendDevice, ddr)
}
