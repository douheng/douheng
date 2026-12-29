// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/emicklei/go-restful/v3"
	authv1 "k8s.io/api/authorization/v1"
	autoscaling "k8s.io/api/autoscaling/v1"
	core "k8s.io/api/core/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/klog/v2"
	"sort"
	"strings"
)

// Only fixed typed operations leave the host. No request headers, caller URLs,
// selectors, raw manifests or credentials are forwarded.
func (s *server) gateway(ctx context.Context, r *restful.Request, c cluster, raw []byte, action string) (interface{}, *problem) {
	resource, ns, name := r.QueryParameter("resource"), r.QueryParameter("namespace"), r.QueryParameter("name")
	target := c.UID
	verb := "list"
	switch resource {
	case "nodes", "namespaces", "storageclasses", "persistentvolumes", "customresourcedefinitions":
		if ns != "" {
			return nil, fail(400, "集群级资源不能指定命名空间")
		}
	case "poddisruptionbudgets", "replicasets", "pods", "services", "deployments", "events", "statefulsets", "daemonsets", "jobs", "persistentvolumeclaims", "ingresses", "networkpolicies", "configmaps", "cronjobs":
		if !valid(ns) {
			return nil, fail(400, "请明确指定一个命名空间")
		}
		target += "." + ns
	default:
		return nil, fail(403, "该资源不在原生网关开放范围内")
	}
	scaleResource := resource
	if action == "scale" || action == "checkScale" {
		if (resource != "deployments" && resource != "statefulsets") || len(validation.IsDNS1123Subdomain(name)) != 0 || strings.HasPrefix(ns, "kube-") || ns == space {
			return nil, fail(403, "仅允许扩缩非系统命名空间的部署和有状态副本集")
		}
		verb = "update"
		resource += "/scale"
	} else if name != "" {
		return nil, fail(400, "列表请求不支持对象名称")
	}
	if !s.allowed(ctx, verb, resource, target) {
		return nil, fail(403, "未授予该集群或命名空间的资源权限")
	}
	k, _, _, e := s.dial(raw)
	if e != nil {
		return nil, fail(422, e.Error())
	}
	uid, e := identity(ctx, k)
	if e != nil || uid != c.UID {
		return nil, fail(409, "无法确认目标集群身份，请重新检测")
	}
	if action == "checkScale" {
		if !s.allowed(ctx, "update", Resource+"/scale", c.UID) {
			return nil, fail(403, "平台未授权扩缩容")
		}
		for _, v := range []string{"get", "update"} {
			review, err := k.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authv1.ResourceAttributes{Group: "apps", Version: "v1", Resource: scaleResource, Subresource: "scale", Namespace: ns, Name: name, Verb: v}}}, meta.CreateOptions{})
			if err != nil {
				return nil, remoteError(err)
			}
			if !review.Status.Allowed || review.Status.Denied || review.Status.EvaluationError != "" {
				return nil, fail(403, "目标凭据不能扩缩此工作负载")
			}
		}
		return map[string]bool{"allowed": true}, nil
	}
	if action == "scale" {
		var in struct {
			Replicas *int32 `json:"replicas"`
			Version  string `json:"resourceVersion"`
			UID      string `json:"uid"`
		}
		if !decode(r, &in) || in.Replicas == nil || *in.Replicas < 0 || in.UID == "" || in.Version == "" {
			return nil, fail(400, "必须指定副本数、对象 UID 和资源版本")
		}
		var deployments interface {
			GetScale(context.Context, string, meta.GetOptions) (*autoscaling.Scale, error)
			UpdateScale(context.Context, string, *autoscaling.Scale, meta.UpdateOptions) (*autoscaling.Scale, error)
		} = k.AppsV1().Deployments(ns)
		if scaleResource == "statefulsets" {
			deployments = k.AppsV1().StatefulSets(ns)
		}
		scale, err := deployments.GetScale(ctx, name, meta.GetOptions{})
		if err != nil {
			return nil, remoteError(err)
		}
		if scale.ResourceVersion != in.Version || string(scale.UID) != in.UID {
			return nil, fail(409, "工作负载已变化，请重新确认")
		}
		klog.InfoS("Native scale intent", "cluster", c.UID, "namespace", ns, "deployment", name, "from", scale.Spec.Replicas, "to", *in.Replicas)
		scale.Spec.Replicas = *in.Replicas
		result, err := deployments.UpdateScale(ctx, name, scale, meta.UpdateOptions{})
		if err != nil {
			return nil, remoteError(err)
		}
		return map[string]interface{}{"replicas": result.Spec.Replicas, "resourceVersion": result.ResourceVersion}, nil
	}
	opts := meta.ListOptions{Limit: 200, Continue: r.QueryParameter("continue")}
	rows := []map[string]interface{}{}
	next := ""
	add := func(m meta.Object, state string, count int32) map[string]interface{} {
		rows = append(rows, map[string]interface{}{"name": m.GetName(), "uid": m.GetUID(), "namespace": m.GetNamespace(), "resourceVersion": m.GetResourceVersion(), "status": state, "replicas": count, "created": m.GetCreationTimestamp()})
		return rows[len(rows)-1]
	}
	workload := func(m meta.Object, ready, desired, updated, available int32, observed int64) {
		state := "Progressing"
		if ready == desired && updated == desired && available == desired && observed >= m.GetGeneration() {
			state = "Ready"
		}
		row := add(m, state, desired)
		row["ready"], row["updated"], row["available"] = ready, updated, available
	}
	switch resource {
	case "nodes":
		list, err := k.CoreV1().Nodes().List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = list.Continue
		for _, n := range list.Items {
			state := "Unknown"
			for _, v := range n.Status.Conditions {
				if v.Type == "Ready" {
					state = string(v.Status)
				}
			}
			row := add(&n, state, 0)
			row["version"] = n.Status.NodeInfo.KubeletVersion
			row["cpu"] = n.Status.Allocatable.Cpu().String()
			row["memoryMi"] = n.Status.Allocatable.Memory().Value() / (1024 * 1024)
			row["unschedulable"] = n.Spec.Unschedulable
			row["os"] = n.Status.NodeInfo.OSImage
			row["kernel"] = n.Status.NodeInfo.KernelVersion
			row["runtime"] = n.Status.NodeInfo.ContainerRuntimeVersion
			row["podLimit"] = n.Status.Allocatable.Pods().Value()
			row["taints"] = n.Spec.Taints
			for _, cond := range n.Status.Conditions {
				if cond.Type != core.NodeReady && cond.Status == core.ConditionTrue {
					row["pressure"] = appendString(row["pressure"], string(cond.Type))
				}
			}
		}
	case "namespaces":
		list, err := k.CoreV1().Namespaces().List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = list.Continue
		for _, n := range list.Items {
			add(&n, string(n.Status.Phase), 0)
		}
	case "poddisruptionbudgets":
		budgets, err := k.PolicyV1().PodDisruptionBudgets(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = budgets.Continue
		for i := range budgets.Items {
			b := &budgets.Items[i]
			row := add(b, "", 0)
			row["selector"] = b.Spec.Selector
			row["allowed"] = b.Status.DisruptionsAllowed
			row["observed"] = b.Status.ObservedGeneration >= b.Generation
		}
	case "replicasets":
		list, err := k.AppsV1().ReplicaSets(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = list.Continue
		for i := range list.Items {
			rs := &list.Items[i]
			if owner := meta.GetControllerOf(rs); owner != nil && owner.Kind == "Deployment" {
				row := add(rs, "", 0)
				row["ownerUID"] = owner.UID
			}
		}
	case "pods":
		list, err := k.CoreV1().Pods(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = list.Continue
		for _, n := range list.Items {
			row := add(&n, string(n.Status.Phase), 0)
			row["node"] = n.Spec.NodeName
			row["labels"] = n.Labels
			if owner := meta.GetControllerOf(&n); owner != nil {
				row["ownerUID"] = owner.UID
				row["owner"] = owner.Kind + "/" + owner.Name
			}
			for _, v := range n.Spec.Volumes {
				if v.PersistentVolumeClaim != nil {
					row["claims"] = appendString(row["claims"], v.PersistentVolumeClaim.ClaimName)
				}
				if v.ConfigMap != nil {
					row["configMaps"] = appendString(row["configMaps"], v.ConfigMap.Name)
				}
			}
			row["containers"] = len(n.Spec.Containers)
			names := []string{}
			for _, ct := range n.Spec.Containers {
				names = append(names, ct.Name)
			}
			row["containerNames"] = names
			row["hasLocal"] = false
			for _, v := range n.Spec.Volumes {
				if v.HostPath != nil || v.EmptyDir != nil {
					row["hasLocal"] = true
				}
			}
			states := []map[string]interface{}{}
			for _, ct := range append(n.Status.InitContainerStatuses, n.Status.ContainerStatuses...) {
				st := map[string]interface{}{"name": ct.Name, "ready": ct.Ready, "restarts": ct.RestartCount}
				if w := ct.State.Waiting; w != nil {
					st["waiting"] = w.Reason
				}
				if t := ct.State.Terminated; t != nil {
					st["terminated"] = t.Reason
					st["code"] = t.ExitCode
				}
				if t := ct.LastTerminationState.Terminated; t != nil {
					st["previous"] = t.Reason
					st["lastCode"] = t.ExitCode
				}
				states = append(states, st)
			}
			row["states"] = states
			if n.Status.Reason != "" {
				row["reason"] = n.Status.Reason
			}
			ready, restarts := 0, int32(0)
			for _, ct := range n.Status.ContainerStatuses {
				if ct.Ready {
					ready++
				}
				restarts += ct.RestartCount
				if ct.State.Waiting != nil && ct.State.Waiting.Reason != "" {
					row["reason"] = ct.State.Waiting.Reason
				}
			}
			for _, ct := range n.Status.InitContainerStatuses {
				restarts += ct.RestartCount
			}
			row["ready"] = ready
			row["restarts"] = restarts
			for _, cond := range n.Status.Conditions {
				if cond.Type == core.PodReady {
					row["podReady"] = cond.Status == core.ConditionTrue
				}
			}
		}
	case "services":
		list, err := k.CoreV1().Services(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = list.Continue
		for _, n := range list.Items {
			row := add(&n, string(n.Spec.Type), 0)
			row["selector"] = n.Spec.Selector
			row["address"] = n.Spec.ClusterIP
			ports := []string{}
			for _, p := range n.Spec.Ports {
				ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
			}
			row["ports"] = ports
		}
	case "deployments":
		list, err := k.AppsV1().Deployments(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = list.Continue
		for _, n := range list.Items {
			var desired int32
			if n.Spec.Replicas != nil {
				desired = *n.Spec.Replicas
			}
			state := "Progressing"
			if n.Generation <= n.Status.ObservedGeneration && n.Status.ReadyReplicas == desired {
				state = "Ready"
			}
			row := add(&n, state, desired)
			row["ready"] = n.Status.ReadyReplicas
			row["available"] = n.Status.AvailableReplicas
			row["updated"] = n.Status.UpdatedReplicas
			if n.Spec.Paused {
				row["status"] = "Paused"
			} else if n.Status.UpdatedReplicas != desired || n.Status.AvailableReplicas != desired || n.Status.Replicas != desired {
				row["status"] = "Progressing"
			}
		}
	case "events":
		l, err := k.CoreV1().Events(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			row := add(&n, n.Type, 0)
			row["reason"] = n.Reason
			row["involvedUID"] = n.InvolvedObject.UID
			row["object"] = n.InvolvedObject.Kind + "/" + n.InvolvedObject.Name
			last := n.LastTimestamp.Time
			count := n.Count
			if last.IsZero() {
				last = n.EventTime.Time
			}
			if last.IsZero() {
				last = n.CreationTimestamp.Time
			}
			if n.Series != nil {
				last = n.Series.LastObservedTime.Time
				count = n.Series.Count
			}
			row["last"] = last
			row["count"] = count
		}
	case "daemonsets":
		l, err := k.AppsV1().DaemonSets(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			workload(&n, n.Status.NumberReady, n.Status.DesiredNumberScheduled, n.Status.UpdatedNumberScheduled, n.Status.NumberAvailable, n.Status.ObservedGeneration)
		}
	case "statefulsets":
		l, err := k.AppsV1().StatefulSets(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			var desired int32 = 1
			if n.Spec.Replicas != nil {
				desired = *n.Spec.Replicas
			}
			workload(&n, n.Status.ReadyReplicas, desired, n.Status.UpdatedReplicas, n.Status.AvailableReplicas, n.Status.ObservedGeneration)
		}
	case "jobs":
		l, err := k.BatchV1().Jobs(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			state := "Pending"
			if n.Status.Active > 0 {
				state = "Running"
			}
			for _, v := range n.Status.Conditions {
				if v.Status == core.ConditionTrue {
					state = string(v.Type)
				}
			}
			row := add(&n, state, 0)
			row["active"] = n.Status.Active
			row["succeeded"] = n.Status.Succeeded
			row["failed"] = n.Status.Failed
		}
	case "persistentvolumeclaims":
		l, err := k.CoreV1().PersistentVolumeClaims(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			row := add(&n, string(n.Status.Phase), 0)
			row["storageClass"] = n.Spec.StorageClassName
			row["volume"] = n.Spec.VolumeName
			row["requested"] = n.Spec.Resources.Requests.Storage().String()
		}
	case "storageclasses":
		l, err := k.StorageV1().StorageClasses().List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			row := add(&n, n.Provisioner, 0)
			row["policy"] = n.ReclaimPolicy
			row["binding"] = n.VolumeBindingMode
		}
	case "configmaps":
		l, err := k.CoreV1().ConfigMaps(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			keys := []string{}
			for key := range n.Data {
				keys = append(keys, key)
			}
			for key := range n.BinaryData {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			row := add(&n, "ConfigMap", 0)
			row["keys"] = keys
			row["immutable"] = n.Immutable != nil && *n.Immutable
		}
	case "cronjobs":
		l, err := k.BatchV1().CronJobs(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			state := "Active"
			if n.Spec.Suspend != nil && *n.Spec.Suspend {
				state = "Suspended"
			}
			row := add(&n, state, 0)
			row["schedule"] = n.Spec.Schedule
			row["active"] = len(n.Status.Active)
		}
	case "networkpolicies":
		l, err := k.NetworkingV1().NetworkPolicies(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			row := add(&n, "NetworkPolicy", 0)
			row["ingress"] = len(n.Spec.Ingress)
			row["egress"] = len(n.Spec.Egress)
			row["types"] = n.Spec.PolicyTypes
		}
	case "persistentvolumes":
		l, err := k.CoreV1().PersistentVolumes().List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			row := add(&n, string(n.Status.Phase), 0)
			row["storageClass"] = n.Spec.StorageClassName
			if n.Spec.ClaimRef != nil {
				row["claim"] = n.Spec.ClaimRef.Name
				row["claimNamespace"] = n.Spec.ClaimRef.Namespace
			}
			row["capacity"] = n.Spec.Capacity.Storage().String()
			row["policy"] = n.Spec.PersistentVolumeReclaimPolicy
		}
	case "customresourcedefinitions":
		var l ext.CustomResourceDefinitionList
		req := k.CoreV1().RESTClient().Get().AbsPath("/apis/apiextensions.k8s.io/v1/customresourcedefinitions").SetHeader("Accept", "application/json").Param("limit", "200")
		if opts.Continue != "" {
			req.Param("continue", opts.Continue)
		}
		data, err := req.DoRaw(ctx)
		if err != nil {
			return nil, remoteError(err)
		}
		if json.Unmarshal(data, &l) != nil {
			return nil, fail(502, "无法解析 CRD 列表")
		}
		next = l.Continue
		for _, n := range l.Items {
			state := "Pending"
			for _, cond := range n.Status.Conditions {
				if cond.Type == ext.Established && cond.Status == ext.ConditionTrue {
					state = "Established"
				}
			}
			row := add(&n, state, 0)
			row["kind"] = n.Spec.Names.Kind
			row["scope"] = n.Spec.Scope
			vs := []string{}
			for _, v := range n.Spec.Versions {
				if v.Served {
					vs = append(vs, v.Name)
				}
			}
			row["versions"] = vs
		}
	case "ingresses":
		l, err := k.NetworkingV1().Ingresses(ns).List(ctx, opts)
		if err != nil {
			return nil, remoteError(err)
		}
		next = l.Continue
		for _, n := range l.Items {
			row := add(&n, "Ingress", 0)
			row["class"] = n.Spec.IngressClassName
			row["rules"] = len(n.Spec.Rules)
			if b := n.Spec.DefaultBackend; b != nil && b.Service != nil {
				row["services"] = appendString(row["services"], b.Service.Name)
			}
			for _, rule := range n.Spec.Rules {
				if rule.HTTP != nil {
					for _, path := range rule.HTTP.Paths {
						if b := path.Backend.Service; b != nil {
							row["services"] = appendString(row["services"], b.Name)
						}
					}
				}
			}
		}
	}
	// Remote permission hints only narrow the UI. Operations always authorize again.
	grants := map[string]bool{}
	if _, ok := editable[resource]; ok {
		for _, v := range []string{"get", "create", "update", "delete"} {
			grants[v] = s.allowed(ctx, v, resource, target)
		}
	}
	if resource == "pods" {
		grants["logs"] = s.allowed(ctx, "get", "pods/log", target)
		grants["terminal"] = s.allowed(ctx, "create", "pods/exec", target)
	}
	if resource == "deployments" || resource == "statefulsets" {
		grants["scale"] = s.allowed(ctx, "update", resource+"/scale", target) && s.allowed(ctx, "update", Resource+"/scale", c.UID)
	}
	result := map[string]interface{}{"items": rows, "continue": next, "grants": grants}
	if rev := revisionResource(resource); rev != "" {
		grants["history"] = grants["get"] && grants["update"] && s.allowed(ctx, "list", rev, target)
	}
	if r.QueryParameter("permissions") == "true" && len(grants) > 0 {
		platform := map[string]bool{}
		for key, value := range grants {
			platform[key] = value
		}
		result["platformGrants"] = platform
		result["reviewComplete"] = narrowGrants(ctx, k, resource, ns, grants, rows)
	}
	return result, nil
}

func appendString(value interface{}, name string) []string {
	values, _ := value.([]string)
	return append(values, name)
}

func remoteError(err error) *problem {
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return fail(403, "目标集群凭据无此操作权限")
	}
	if apierrors.IsConflict(err) {
		return fail(409, "资源已变更，请刷新后再试")
	}
	if apierrors.IsNotFound(err) {
		return fail(404, "远端资源不存在")
	}
	return fail(502, "目标集群请求失败，请重新检测")
}
