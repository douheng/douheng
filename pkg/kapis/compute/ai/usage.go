// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"context"
	"slices"
	"strings"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"kubesphere.io/kubesphere/pkg/kapis/compute/cardusage"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func deviceCounts(nodes []v1.Node) map[string]int64 {
	counts := map[string]int64{}
	for _, n := range nodes {
		for k, q := range n.Status.Allocatable {
			if k == "nvidia.com/gpu" && cardusage.HAMiSlots(&n) {
				continue
			}
			if cardusage.Whole(string(k)) && q.Sign() > 0 {
				counts[string(k)] += q.Value()
			}
		}
	}
	return counts
}

type projectTask struct {
	Name      string           `json:"name"`
	Node      string           `json:"node"`
	Phase     string           `json:"phase"`
	Queued    bool             `json:"queued"`
	Resources map[string]int64 `json:"resources"`
}

func projectTasks(pods []v1.Pod) []projectTask {
	rows := []projectTask{}
	for j := range pods {
		p := &pods[j]
		counts := cardusage.Requests(p)
		if len(counts) == 0 {
			continue
		}
		phase := string(p.Status.Phase)
		if p.DeletionTimestamp != nil {
			phase = "Terminating"
		}
		rows = append(rows, projectTask{p.Name, p.Spec.NodeName, phase, cardusage.Queued(p), counts})
	}
	slices.SortFunc(rows, func(x, y projectTask) int { return strings.Compare(x.Name, y.Name) })
	return rows
}
func writeUsage(ctx context.Context, api client.Client, a auth.Authorizer, ns string, w *restful.Response) {
	result := map[string]any{}
	for _, res := range []string{"pods", "resourcequotas"} {
		ok, err := checkAccess(ctx, a, ns, "list", res)
		if err != nil {
			w.WriteErrorString(503, "暂时无法确认项目权限")
			return
		}
		if !ok {
			continue
		}
		if res == "pods" {
			var list v1.PodList
			if api.List(ctx, &list, client.InNamespace(ns)) != nil {
				w.WriteErrorString(503, "读取项目任务失败")
				return
			}
			result["tasks"] = projectTasks(list.Items)
		} else {
			var list v1.ResourceQuotaList
			if api.List(ctx, &list, client.InNamespace(ns)) != nil {
				w.WriteErrorString(503, "读取项目配额失败")
				return
			}
			quotas := map[string]v1.ResourceQuotaStatus{}
			for _, q := range list.Items {
				quotas[q.Name] = q.Status
			}
			result["quotas"] = quotas
		}
	}
	if len(result) == 0 {
		w.WriteErrorString(403, "没有查看项目任务和配额的权限")
		return
	}
	w.WriteEntity(result)
}
