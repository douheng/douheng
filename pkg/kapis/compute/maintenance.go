// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	policy "k8s.io/api/policy/v1"
	errors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	resourcehelper "k8s.io/kubectl/pkg/util/resource"
)

const maintenanceKey = group + "/maintenance"

type relocation struct {
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	UID       string   `json:"uid"`
	Owner     string   `json:"owner"`
	Skip      bool     `json:"skip"`
	Block     []string `json:"block"`
	Notes     []string `json:"notes"`
	Candidate string   `json:"candidate"`
}

func availableOn(n *v1.Node, p *v1.Pod, free v1.ResourceList) bool {
	if n.Name == p.Spec.NodeName || n.Spec.Unschedulable || !ready(n) || n.DeletionTimestamp != nil || !labels.SelectorFromSet(p.Spec.NodeSelector).Matches(labels.Set(n.Labels)) {
		return false
	}
	for _, t := range n.Spec.Taints {
		if t.Effect != v1.TaintEffectNoSchedule && t.Effect != v1.TaintEffectNoExecute {
			continue
		}
		ok := false
		for _, tol := range p.Spec.Tolerations {
			if tol.ToleratesTaint(&t) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	req, _ := resourcehelper.PodRequestsAndLimits(p)
	for k, q := range req {
		if q.Cmp(free[k]) > 0 {
			return false
		}
	}
	return free.Pods().Value() > 0
}
func reserve(free v1.ResourceList, p *v1.Pod) {
	req, _ := resourcehelper.PodRequestsAndLimits(p)
	for k, q := range req {
		v := free[k]
		v.Sub(q)
		free[k] = v
	}
	slots := free.Pods().DeepCopy()
	slots.Set(slots.Value() - 1)
	free[v1.ResourcePods] = slots
}

// Preview only. Mutations use the signed-in user's native node patch and eviction permissions.
func planMaintenance(target string, nodes []v1.Node, pods []v1.Pod, budgets []policy.PodDisruptionBudget) []relocation {
	replicas := map[string]int{}
	for j := range pods {
		p := &pods[j]
		if o := meta.GetControllerOf(p); o != nil && !finished(p) && p.DeletionTimestamp == nil && podStatus(p).State == "Ready" {
			replicas[p.Namespace+"/"+string(o.UID)]++
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	free := map[string]v1.ResourceList{}
	for _, n := range nodes {
		free[n.Name] = n.Status.Allocatable.DeepCopy()
		if free[n.Name] == nil {
			free[n.Name] = v1.ResourceList{}
		}
	}
	for i := range pods {
		p := &pods[i]
		if f := free[p.Spec.NodeName]; f != nil && !finished(p) {
			reserve(f, p)
		}
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Namespace+"/"+pods[i].Name < pods[j].Namespace+"/"+pods[j].Name })
	out := []relocation{}
	used := map[string]int32{}
	for i := range pods {
		p := &pods[i]
		if p.Spec.NodeName != target || finished(p) {
			continue
		}
		row := relocation{Namespace: p.Namespace, Name: p.Name, UID: string(p.UID), Notes: []string{}, Block: []string{}}
		owner := meta.GetControllerOf(p)
		if owner != nil {
			row.Owner = owner.Kind + "/" + owner.Name
		}
		_, mirror := p.Annotations[v1.MirrorPodAnnotationKey]
		if mirror || owner != nil && owner.Kind == "DaemonSet" {
			row.Skip = true
			row.Notes = append(row.Notes, "静态 Pod 或 DaemonSet，保留")
			out = append(out, row)
			continue
		}
		if owner != nil && replicas[p.Namespace+"/"+string(owner.UID)] <= 1 {
			row.Notes = append(row.Notes, "控制器就绪副本不足 2 个，迁移可能中断业务")
		}
		if owner == nil {
			row.Block = append(row.Block, "无控制器，不可自动重建")
		} else if owner.Kind != "ReplicaSet" && owner.Kind != "ReplicationController" && owner.Kind != "StatefulSet" && owner.Kind != "Job" {
			row.Block = append(row.Block, "请人工确认控制器的重建能力")
		}
		if p.DeletionTimestamp != nil {
			row.Block = append(row.Block, "正在终止，请稍后刷新")
		}
		for _, v := range p.Spec.Volumes {
			if v.EmptyDir != nil || v.HostPath != nil || v.Ephemeral != nil {
				row.Block = append(row.Block, "本地或临时卷 "+v.Name)
			}
			if v.PersistentVolumeClaim != nil {
				row.Notes = append(row.Notes, "须核对 PVC 拓扑 "+v.PersistentVolumeClaim.ClaimName)
			}
		}
		if p.Spec.Affinity != nil || len(p.Spec.TopologySpreadConstraints) > 0 {
			row.Notes = append(row.Notes, "须核对亲和性与拓扑限制")
		}
		if len(requests(p)) > 0 {
			row.Notes = append(row.Notes, "占用加速卡，确认任务已保存进度")
		}
		matches := 0
		for _, b := range budgets {
			if b.Namespace != p.Namespace {
				continue
			}
			sel, err := meta.LabelSelectorAsSelector(b.Spec.Selector)
			if err != nil {
				row.Block = append(row.Block, "PDB 选择器无效")
				continue
			}
			if !sel.Matches(labels.Set(p.Labels)) {
				continue
			}
			matches++
			key := b.Namespace + "/" + b.Name
			used[key]++
			row.Notes = append(row.Notes, fmt.Sprintf("PDB %s 可中断 %d", b.Name, b.Status.DisruptionsAllowed))
			if b.Status.ObservedGeneration < b.Generation || used[key] > b.Status.DisruptionsAllowed || matches > 1 {
				row.Block = append(row.Block, "中断预算不足、重叠或未更新")
			}
		}
		for j := range nodes {
			n := &nodes[j]
			if availableOn(n, p, free[n.Name]) {
				row.Candidate = n.Name
				reserve(free[n.Name], p)
				break
			}
		}
		if row.Candidate == "" {
			row.Block = append(row.Block, "未找到满足资源、标签和污点条件的就绪节点")
		}
		out = append(out, row)
	}
	return out
}

func (h *handler) maintenance(r *restful.Request, w *restful.Response) {
	plan, err := h.buildPlan(r.Request.Context(), r.PathParameter("node"))
	if err != nil {
		fail(w, err)
		return
	}
	_ = w.WriteEntity(plan)
}

type maintenancePlan struct {
	Node      string       `json:"node"`
	UID       string       `json:"uid"`
	Version   string       `json:"version"`
	Cordoned  bool         `json:"cordoned"`
	Marker    string       `json:"marker"`
	Protected bool         `json:"protected"`
	Pods      []relocation `json:"pods"`
}

func (h *handler) buildPlan(ctx context.Context, name string) (maintenancePlan, error) {
	ns, e := h.client.CoreV1().Nodes().List(ctx, meta.ListOptions{})
	if e != nil {
		return maintenancePlan{}, e
	}
	var node *v1.Node
	for i := range ns.Items {
		if ns.Items[i].Name == name {
			node = &ns.Items[i]
			break
		}
	}
	if node == nil {
		return maintenancePlan{}, errors.NewNotFound(v1.Resource("nodes"), name)
	}
	node = node.DeepCopy()
	pods, e := h.client.CoreV1().Pods("").List(ctx, meta.ListOptions{})
	if e != nil {
		return maintenancePlan{}, e
	}
	budgets, e := h.client.PolicyV1().PodDisruptionBudgets("").List(ctx, meta.ListOptions{})
	if e != nil {
		return maintenancePlan{}, e
	}
	protected := false
	for _, role := range []string{"control-plane", "master", "etcd"} {
		if _, ok := node.Labels["node-role.kubernetes.io/"+role]; ok {
			protected = true
		}
	}
	for _, p := range pods.Items {
		if p.Spec.NodeName == name && p.Namespace == "kube-system" && (strings.HasPrefix(p.Name, "etcd-") || strings.HasPrefix(p.Name, "kube-apiserver-")) {
			protected = true
		}
	}
	plan := planMaintenance(name, ns.Items, pods.Items, budgets.Items)
	// Node-local PersistentVolumes cannot follow a workload to a different host.
	claims := map[string]string{}
	for _, pod := range pods.Items {
		if pod.Spec.NodeName != name || finished(&pod) {
			continue
		}
		for _, vol := range pod.Spec.Volumes {
			if vol.PersistentVolumeClaim == nil {
				continue
			}
			claim := vol.PersistentVolumeClaim.ClaimName
			key := pod.Namespace + "/" + claim
			if _, found := claims[key]; found {
				continue
			}
			claims[key] = ""
			pvc, err := h.client.CoreV1().PersistentVolumeClaims(pod.Namespace).Get(ctx, claim, meta.GetOptions{})
			if err != nil || pvc.Spec.VolumeName == "" {
				claims[key] = "无法确认 PVC 绑定 " + claim
				continue
			}
			pv, err := h.client.CoreV1().PersistentVolumes().Get(ctx, pvc.Spec.VolumeName, meta.GetOptions{})
			if err != nil || pv.Spec.Local != nil || pv.Spec.HostPath != nil {
				claims[key] = "本地卷或无法确认卷类型 " + claim
			}
		}
	}
	byUID := map[string]*relocation{}
	for i := range plan {
		byUID[plan[i].UID] = &plan[i]
	}
	for _, pod := range pods.Items {
		row := byUID[string(pod.UID)]
		if row == nil || row.Skip {
			continue
		}
		for _, vol := range pod.Spec.Volumes {
			if c := vol.PersistentVolumeClaim; c != nil {
				if reason := claims[pod.Namespace+"/"+c.ClaimName]; reason != "" {
					row.Block = append(row.Block, reason)
				}
			}
		}
	}
	return maintenancePlan{name, string(node.UID), node.ResourceVersion, node.Spec.Unschedulable, node.Annotations[maintenanceKey], protected, plan}, nil
}
