// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package cardusage

import (
	v1 "k8s.io/api/core/v1"
	resourcehelper "k8s.io/kubectl/pkg/util/resource"
	"strings"
)

func Whole(key string) bool {
	return key == "nvidia.com/gpu" || key == "huawei.com/npu" ||
		(strings.HasPrefix(key, "huawei.com/Ascend") && !strings.ContainsAny(strings.TrimPrefix(key, "huawei.com/Ascend"), "-."))
}

func Requests(p *v1.Pod) map[string]int64 {
	if p.Status.Phase == v1.PodSucceeded || p.Status.Phase == v1.PodFailed {
		return nil
	}
	req, _ := resourcehelper.PodRequestsAndLimits(p)
	result := map[string]int64{}
	for k, q := range req {
		if Whole(string(k)) && q.Sign() > 0 {
			result[string(k)] = q.Value()
		}
	}
	return result
}

func Queued(p *v1.Pod) bool {
	return p.Status.Phase == v1.PodPending && p.Spec.NodeName == "" && p.DeletionTimestamp == nil
}
