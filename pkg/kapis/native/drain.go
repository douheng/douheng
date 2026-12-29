// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"github.com/emicklei/go-restful/v3"
	core "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"reflect"
	"sort"
	"strings"
)

type drainRequest struct {
	UID       string
	Confirm   string
	Remaining []string
}

func candidate(current *core.Node, nodes []core.Node, p *core.Pod) bool {
	for i := range nodes {
		n := &nodes[i]
		if n.UID == current.UID || n.Spec.Unschedulable || n.DeletionTimestamp != nil {
			continue
		}
		ready := false
		for _, cond := range n.Status.Conditions {
			if cond.Type == core.NodeReady && cond.Status == core.ConditionTrue {
				ready = true
			}
		}
		if !ready {
			continue
		}
		fit := true
		for key, v := range p.Spec.NodeSelector {
			if actual, ok := n.Labels[key]; !ok || actual != v {
				fit = false
			}
		}
		for _, t := range n.Spec.Taints {
			if t.Effect == core.TaintEffectPreferNoSchedule {
				continue
			}
			tolerated := false
			for _, tol := range p.Spec.Tolerations {
				if tol.ToleratesTaint(&t) {
					tolerated = true
					break
				}
			}
			if !tolerated {
				fit = false
			}
		}
		if fit {
			return true
		}
	}
	return false
}

func drainBlock(n *core.Node, nodes []core.Node) string {
	for _, key := range []string{"node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master", "node-role.kubernetes.io/etcd"} {
		if _, ok := n.Labels[key]; ok {
			return "控制平面或 etcd 节点禁止自动排空"
		}
	}
	for _, other := range nodes {
		if other.UID == n.UID || other.Spec.Unschedulable || other.DeletionTimestamp != nil {
			continue
		}
		for _, c := range other.Status.Conditions {
			if c.Type == core.NodeReady && c.Status == core.ConditionTrue {
				return ""
			}
		}
	}
	return "没有其他可调度的就绪节点"
}
func (s *server) drain(ctx context.Context, r *restful.Request, c cluster, raw []byte) (interface{}, *problem) {
	name := r.QueryParameter("name")
	var in drainRequest
	if r.QueryParameter("resource") != "nodes" || len(validation.IsDNS1123Subdomain(name)) != 0 || !decode(r, &in) || in.UID == "" || in.Confirm != "" && in.Confirm != name {
		return nil, fail(400, "请核对排空请求")
	}
	if !s.allowed(ctx, "update", "nodes", c.UID) || !s.allowed(ctx, "list", "nodes", c.UID) {
		return nil, fail(403, "平台未授权节点维护")
	}
	k, _, _, e := s.dial(raw)
	if e != nil {
		return nil, fail(422, "远端不可用")
	}
	uid, e := identity(ctx, k)
	if e != nil || uid != c.UID {
		return nil, fail(409, "目标集群身份变化")
	}
	if in.Confirm != "" {
		r.SetAttribute("nativeWrite", "drain")
	}
	return runDrain(ctx, k, name, in, func(ns string) bool {
		scope := c.UID + "." + ns
		return s.allowed(ctx, "list", "pods", scope) && s.allowed(ctx, "create", "pods/eviction", scope)
	})
}
func runDrain(ctx context.Context, k kubernetes.Interface, name string, in drainRequest, allowed func(string) bool) (interface{}, *problem) {
	nodes := k.CoreV1().Nodes()
	node, e := nodes.Get(ctx, name, meta.GetOptions{})
	if e != nil {
		return nil, remoteError(e)
	}
	if string(node.UID) != in.UID || node.DeletionTimestamp != nil {
		return nil, fail(409, "节点已变化")
	}
	all, e := nodes.List(ctx, meta.ListOptions{})
	if e != nil {
		return nil, remoteError(e)
	}
	if msg := drainBlock(node, all.Items); msg != "" {
		return nil, fail(409, msg)
	}
	pods, e := k.CoreV1().Pods("").List(ctx, meta.ListOptions{FieldSelector: "spec.nodeName=" + name})
	if e != nil {
		return nil, remoteError(e)
	}
	ids := []string{}
	targets := map[string]*core.Pod{}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName != name || p.Status.Phase == core.PodSucceeded || p.Status.Phase == core.PodFailed {
			continue
		}
		owner := meta.GetControllerOf(p)
		if owner != nil && (owner.Kind == "DaemonSet" || owner.Kind == "Node") {
			continue
		}
		if strings.HasPrefix(p.Namespace, "kube-") || p.Namespace == space || owner == nil || owner.Kind != "ReplicaSet" && owner.Kind != "StatefulSet" && owner.Kind != "Job" {
			return nil, fail(409, "存在系统或无可恢复控制器的容器组，请人工检查")
		}
		if !allowed(p.Namespace) {
			return nil, fail(403, "平台未授权全部受影响项目的容器组驱逐")
		}
		for _, v := range p.Spec.Volumes {
			if v.EmptyDir != nil || v.HostPath != nil || v.PersistentVolumeClaim != nil || v.Ephemeral != nil {
				return nil, fail(409, "存在本地卷或持久卷，需人工核实迁移条件")
			}
		}
		if !candidate(node, all.Items, p) {
			return nil, fail(409, "无符合节点选择器和污点条件的就绪节点")
		}
		id := string(p.UID)
		targets[id] = p
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if in.Confirm == "" {
		return map[string]interface{}{"remaining": ids, "cordoned": node.Spec.Unschedulable}, nil
	}
	if !reflect.DeepEqual(ids, in.Remaining) {
		return nil, fail(409, "容器组集合已变化，需重新预检")
	}
	if !node.Spec.Unschedulable {
		node.Spec.Unschedulable = true
		if _, e = nodes.Update(ctx, node, meta.UpdateOptions{}); e != nil {
			return nil, remoteError(e)
		}
		return map[string]interface{}{"cordoned": true, "remaining": ids}, nil
	}
	if len(ids) == 0 {
		return map[string]bool{"done": true}, nil
	}
	p := targets[ids[0]]
	if p.DeletionTimestamp == nil {
		e = k.PolicyV1().Evictions(p.Namespace).Evict(ctx, &policyv1.Eviction{ObjectMeta: meta.ObjectMeta{Name: p.Name, Namespace: p.Namespace}, DeleteOptions: &meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &p.UID, ResourceVersion: &p.ResourceVersion}}})
		if e != nil {
			return nil, remoteError(e)
		}
	}
	return map[string]interface{}{"evicted": ids[0], "remaining": ids[1:]}, nil
}
