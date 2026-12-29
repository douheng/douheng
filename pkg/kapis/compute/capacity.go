// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"sort"
	"strings"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

type capacityRow struct {
	SinglePodMax int64    `json:"singlePodMax"`
	Node         string   `json:"node"`
	Resource     string   `json:"resource"`
	PoolTitle    string   `json:"poolTitle,omitempty"`
	Pool         string   `json:"pool,omitempty"`
	Total        int64    `json:"total"`
	Allocated    int64    `json:"allocated"`
	Remaining    int64    `json:"remaining"`
	Eligible     int64    `json:"eligible"`
	Reasons      []string `json:"reasons"`
}

// Estimate for a new whole-card workload without tolerations, before project and workload constraints.
func capacityRows(nodes []v1.Node, pods []*v1.Pod, pools map[string]pool) []capacityRow {
	used := map[[2]string]int64{}
	for _, p := range pods {
		if p.Spec.NodeName == "" {
			continue
		}
		for k, v := range requests(p) {
			used[[2]string{p.Spec.NodeName, k}] += v
		}
	}
	out := []capacityRow{}
	for i := range nodes {
		n := &nodes[i]
		wholeTypes := 0
		for key, q := range n.Status.Allocatable {
			if whole(string(key)) && q.Sign() > 0 {
				wholeTypes++
			}
		}
		for key, q := range n.Status.Allocatable {
			k := string(key)
			if !whole(k) || q.Sign() <= 0 {
				continue
			}
			row := capacityRow{Node: n.Name, Resource: k, Pool: n.Labels[poolKey], Total: q.Value(), Allocated: used[[2]string{n.Name, k}], Reasons: []string{}}
			row.Remaining = row.Total - row.Allocated
			if row.Remaining < 0 {
				row.Remaining = 0
			}
			if wholeTypes > 1 {
				row.Reasons = append(row.Reasons, "混合整卡资源不支持入池")
			}
			if n.Labels[group+"/isolated"] == "true" {
				row.Reasons = append(row.Reasons, "算力节点已隔离")
			}
			if !ready(n) {
				row.Reasons = append(row.Reasons, "节点未就绪")
			}
			if n.Spec.Unschedulable || n.DeletionTimestamp != nil {
				row.Reasons = append(row.Reasons, "暂停调度或正在删除")
			}
			for _, t := range n.Spec.Taints {
				if t.Effect == v1.TaintEffectNoSchedule || t.Effect == v1.TaintEffectNoExecute {
					row.Reasons = append(row.Reasons, "需容忍污点 "+t.Key)
				}
			}
			if k == "nvidia.com/gpu" && shared(n) {
				row.Reasons = append(row.Reasons, "共享或分区设备")
			}
			if row.Pool == "" {
				row.Reasons = append(row.Reasons, "未加入资源池")
			} else {
				if n.Labels[modelKey] == "" {
					row.Reasons = append(row.Reasons, "缺少资源池型号标签")
				}
				p, exists := pools[row.Pool]
				row.PoolTitle = p.Title
				if !exists || !p.Enabled {
					row.Reasons = append(row.Reasons, "资源池不存在或已暂停")
				}
			}
			if len(row.Reasons) == 0 {
				row.Eligible = row.Remaining
				row.SinglePodMax = row.Eligible
				if limit := pools[row.Pool].MaxCards; limit > 0 && limit < row.SinglePodMax {
					row.SinglePodMax = limit
				}
			}
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Node == out[j].Node {
			return out[i].Resource < out[j].Resource
		}
		return out[i].Node < out[j].Node
	})
	return out
}

func (h *handler) capacity(r *restful.Request, w *restful.Response) {
	ctx := r.Request.Context()
	nodes, e := h.client.CoreV1().Nodes().List(ctx, meta.ListOptions{})
	if e != nil {
		fail(w, e)
		return
	}
	pods, e := h.pods.List(labels.Everything())
	if e != nil {
		fail(w, e)
		return
	}
	cms, e := h.client.CoreV1().ConfigMaps(namespace).List(ctx, meta.ListOptions{LabelSelector: ownerKey + "=pool"})
	if e != nil {
		fail(w, e)
		return
	}
	pools := map[string]pool{}
	for i := range cms.Items {
		if strings.HasPrefix(cms.Items[i].Name, prefix) {
			p := decode(&cms.Items[i])
			pools[p.Name] = p
		}
	}
	_ = w.WriteEntity(map[string]interface{}{"items": capacityRows(nodes.Items, pods, pools)})
}

func taskState(p *v1.Pod, now time.Time) (state, msg, advice string, waiting int64) {
	if p.DeletionTimestamp != nil {
		return "Terminating", "", explain("Terminating", ""), 0
	}
	state = string(p.Status.Phase)
	if p.Status.Phase == v1.PodPending && !p.CreationTimestamp.IsZero() && now.After(p.CreationTimestamp.Time) {
		waiting = int64(now.Sub(p.CreationTimestamp.Time).Seconds())
	}
	for _, cond := range p.Status.Conditions {
		if cond.Type == v1.PodScheduled && cond.Status == v1.ConditionFalse {
			return "Pending", cond.Message, explain("FailedScheduling", cond.Message), waiting
		}
	}
	for _, set := range [][]v1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, cs := range set {
			if wait := cs.State.Waiting; wait != nil {
				reason := wait.Reason
				if reason == "" {
					reason = "ContainerCreating"
				}
				advice = explain(reason, wait.Message)
				if reason == "PodInitializing" {
					advice = "查看初始化容器日志、依赖服务和挂载事件"
				}
				return reason, strings.TrimSpace(cs.Name + " " + wait.Message), advice, waiting
			}
			if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
				return t.Reason, strings.TrimSpace(cs.Name + " " + t.Message), explain(t.Reason, t.Message), waiting
			}
		}
	}
	if state == "Pending" {
		advice = "查看调度事件和初始化容器状态"
	}
	return state, p.Status.Message, advice, waiting
}

// Use actual transitions. Missing timestamps are unknown, not zero duration.
func taskTiming(p *v1.Pod, now time.Time) map[string]interface{} {
	out := map[string]interface{}{}
	if p.DeletionTimestamp != nil {
		return out
	}
	var bound, start time.Time
	for _, c := range p.Status.Conditions {
		if c.Type == v1.PodScheduled && c.Status == v1.ConditionTrue {
			bound = c.LastTransitionTime.Time
		}
	}
	if bound.IsZero() && p.Spec.NodeName != "" && p.Status.StartTime != nil {
		bound = p.Status.StartTime.Time
	}
	elapsed := func(key string, a, z time.Time) {
		if !a.IsZero() && !a.After(z) && !z.After(now) {
			out[key] = int64(z.Sub(a) / time.Second)
		}
	}
	if p.Spec.NodeName == "" {
		elapsed("queue", p.CreationTimestamp.Time, now)
		return out
	}
	elapsed("queue", p.CreationTimestamp.Time, bound)
	if p.Status.Phase == v1.PodPending {
		elapsed("startup", bound, now)
		if seconds, ok := out["startup"].(int64); ok && seconds >= 900 {
			out["timeout"] = true
		}
		for _, ic := range p.Spec.InitContainers {
			done := false
			for _, cs := range p.Status.InitContainerStatuses {
				if cs.Name == ic.Name {
					done = (cs.State.Terminated != nil && cs.State.Terminated.ExitCode == 0) || (ic.RestartPolicy != nil && *ic.RestartPolicy == v1.ContainerRestartPolicyAlways && cs.Started != nil && *cs.Started)
				}
			}
			if !done {
				out["initContainer"] = ic.Name
				break
			}
		}
	} else if p.Status.Phase == v1.PodRunning {
		for _, cs := range p.Status.ContainerStatuses {
			if r := cs.State.Running; r != nil && (start.IsZero() || r.StartedAt.Time.Before(start)) {
				start = r.StartedAt.Time
			}
		}
		elapsed("runtime", start, now)
	}
	return out
}

// Expose single-node maxima for permitted pools without returning nodes or pods.
func studioOptions(nodes []v1.Node, pods []*v1.Pod, items []pool) []map[string]interface{} {
	pools := map[string]pool{}
	for _, p := range items {
		pools[p.Name] = p
	}
	indexed := map[string]*v1.Node{}
	for i := range nodes {
		indexed[nodes[i].Name] = &nodes[i]
	}
	result := []map[string]interface{}{}
	byID := map[string]int{}
	for _, r := range capacityRows(nodes, pods, pools) {
		p, ok := pools[r.Pool]
		if !ok {
			continue
		}
		n := indexed[r.Node]
		arch, model := n.Labels["kubernetes.io/arch"], n.Labels[modelKey]
		id := strings.Join([]string{r.Pool, arch, model, r.Resource}, ":")
		free := r.Remaining
		for _, why := range r.Reasons {
			if why != "需容忍污点 "+r.Resource {
				free = 0
			}
		}
		if p.MaxCards > 0 && free > p.MaxCards {
			free = p.MaxCards
		}
		if i, ok := byID[id]; ok {
			if result[i]["max"].(int64) < free {
				result[i]["max"] = free
			}
			continue
		}
		byID[id] = len(result)
		result = append(result, map[string]interface{}{"id": id, "pool": r.Pool, "model": model, "arch": arch, "resource": r.Resource, "max": free})
	}
	return result
}
