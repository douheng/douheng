// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	resourcehelper "k8s.io/kubectl/pkg/util/resource"
)

type resources struct {
	CPU    int64            `json:"cpu"`    // millicores
	Memory int64            `json:"memory"` // bytes
	Cards  map[string]int64 `json:"cards"`
}

func quantities(list v1.ResourceList) resources {
	r := resources{list.Cpu().MilliValue(), list.Memory().Value(), map[string]int64{}}
	for k, q := range list {
		if whole(string(k)) && q.Sign() > 0 {
			r.Cards[string(k)] = q.Value()
		}
	}
	return r
}
func (r *resources) add(v resources) {
	r.CPU += v.CPU
	r.Memory += v.Memory
	if r.Cards == nil {
		r.Cards = map[string]int64{}
	}
	for k, n := range v.Cards {
		r.Cards[k] += n
	}
}

type nodeReport struct {
	Conditions []v1.NodeCondition `json:"conditions,omitempty"`
	Name       string             `json:"name"`
	IP         string             `json:"ip"`
	Ready      bool               `json:"ready"`
	Cordoned   bool               `json:"cordoned"`
	OS         string             `json:"os"`
	Arch       string             `json:"arch"`
	Kernel     string             `json:"kernel"`
	Runtime    string             `json:"runtime"`
	Version    string             `json:"version"`
	Capacity   resources          `json:"capacity"`
	Requested  resources          `json:"requested"`
	Limits     resources          `json:"limits"`
	Pods       int                `json:"pods"`
	Slots      int64              `json:"slots"`
}
type podReport struct {
	SinceSource string    `json:"sinceSource,omitempty"`
	Component   string    `json:"component,omitempty"`
	Since       int64     `json:"since"`
	Owner       string    `json:"owner"`
	Recent      int32     `json:"recent"`
	OOM         bool      `json:"oom"`
	Namespace   string    `json:"namespace"`
	Name        string    `json:"name"`
	Node        string    `json:"node"`
	Phase       string    `json:"phase"`
	State       string    `json:"state"`
	Restarts    int32     `json:"restarts"`
	Requested   resources `json:"requested"`
	Limits      resources `json:"limits"`
	Missing     []string  `json:"missing"`
}

type availability struct {
	Ready int `json:"ready"`
	Total int `json:"total"`
}

func (a *availability) observe(ok bool) {
	a.Total++
	if ok {
		a.Ready++
	}
}

// Use the same snapshot for both dashboards. Historical failures and pods
// being removed are actionable records, not current readiness samples.
type clusterHealth struct {
	Nodes       availability `json:"nodes"`
	Pods        availability `json:"pods"`
	Components  availability `json:"components"`
	Failed      int          `json:"failed"`
	Terminating int          `json:"terminating"`
}

func (h *clusterHealth) observePod(p podReport) {
	switch {
	case p.State == "Terminating":
		h.Terminating++
	case p.Phase == string(v1.PodFailed):
		h.Failed++
	case p.Phase != string(v1.PodSucceeded):
		h.Pods.observe(p.State == "Ready")
	}
}

func ready(n *v1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == v1.NodeReady {
			return c.Status == v1.ConditionTrue
		}
	}
	return false
}
func finished(p *v1.Pod) bool {
	return p.Status.Phase == v1.PodSucceeded || p.Status.Phase == v1.PodFailed
}
func describePod(p *v1.Pod) podReport {
	req, lim := resourcehelper.PodRequestsAndLimits(p)
	row := podStatus(p)
	row.Requested = quantities(req)
	row.Limits = quantities(lim)
	row.Missing = []string{}
	for _, c := range p.Spec.Containers {
		for _, k := range []v1.ResourceName{v1.ResourceCPU, v1.ResourceMemory} {
			if q := c.Resources.Requests[k]; q.Sign() == 0 {
				row.Missing = append(row.Missing, c.Name+"/"+string(k))
			}
		}
	}
	return row
}
func podStatus(p *v1.Pod) podReport {
	row := podReport{Phase: string(p.Status.Phase), Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, State: string(p.Status.Phase)}
	if o := meta.GetControllerOf(p); o != nil {
		row.Owner = o.Kind + "/" + o.Name
	}
	if !p.CreationTimestamp.IsZero() {
		row.Since = p.CreationTimestamp.Unix()
		row.SinceSource = "created"
	}
	if row.State == "" {
		row.State = "Unknown"
	}
	for _, c := range p.Status.Conditions {
		if c.Type == v1.PodReady && !c.LastTransitionTime.IsZero() {
			row.Since = c.LastTransitionTime.Unix()
			row.SinceSource = "readyTransition"
		}
		if c.Type == v1.PodReady && c.Status == v1.ConditionTrue && p.Status.Phase == v1.PodRunning {
			row.State = "Ready"
		}
	}
	for _, set := range [][]v1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, c := range set {
			row.Restarts += c.RestartCount
			for _, x := range []*v1.ContainerStateTerminated{c.State.Terminated, c.LastTerminationState.Terminated} {
				if x != nil && x.Reason == "OOMKilled" && !x.FinishedAt.After(time.Now()) && time.Since(x.FinishedAt.Time) < 24*time.Hour {
					row.OOM = true
				}
			}
			if x := c.State.Waiting; x != nil && x.Reason != "" {
				row.State = x.Reason
			}
			if x := c.State.Terminated; x != nil && x.ExitCode != 0 {
				row.State = x.Reason
			}
		}
	}
	if p.Status.Reason != "" && p.Status.Phase == v1.PodFailed {
		row.State = p.Status.Reason
	}
	if p.DeletionTimestamp != nil {
		row.State = "Terminating"
		row.Since = p.DeletionTimestamp.Unix()
		row.SinceSource = "deletion"
	}
	return row
}
func (h *handler) operations(r *restful.Request, w *restful.Response) {
	ctx := r.Request.Context()
	ns, err := h.client.CoreV1().Nodes().List(ctx, meta.ListOptions{})
	if err != nil {
		fail(w, err)
		return
	}
	pods, err := h.pods.List(labels.Everything())
	if err != nil {
		fail(w, err)
		return
	}
	nodes := []*nodeReport{}
	byName := map[string]*nodeReport{}
	issues := []finding{}
	rows := []podReport{}
	total := 0
	health := clusterHealth{}
	for i := range ns.Items {
		n := &ns.Items[i]
		info := n.Status.NodeInfo
		v := &nodeReport{Conditions: n.Status.Conditions, Name: n.Name, Ready: ready(n), Cordoned: n.Spec.Unschedulable, OS: info.OSImage, Kernel: info.KernelVersion, Arch: info.Architecture, Runtime: info.ContainerRuntimeVersion, Version: info.KubeletVersion, Capacity: quantities(n.Status.Allocatable), Slots: n.Status.Allocatable.Pods().Value()}
		for _, a := range n.Status.Addresses {
			if a.Type == v1.NodeInternalIP {
				v.IP = a.Address
				break
			}
		}
		health.Nodes.observe(v.Ready)
		byName[n.Name] = v
		nodes = append(nodes, v)
		issues = append(issues, inspectNode(n)...)
	}
	recent, history, window := h.ops.snapshot(pods, time.Now())
	components := map[string][2]int{}
	for _, p := range pods {
		if p.Status.Phase == v1.PodSucceeded {
			continue
		}
		row := describePod(p)
		row.Recent = recent[p.UID]
		health.observePod(row)

		total++
		if !finished(p) {
			if n := byName[p.Spec.NodeName]; n != nil {
				n.Pods++
				n.Requested.add(row.Requested)
				n.Limits.add(row.Limits)
			}
			if p.DeletionTimestamp == nil && (p.Namespace == "calico-system" || p.Namespace == "longhorn-system" || p.Namespace == "rook-ceph" || p.Namespace == "kube-system" || p.Namespace == opsNamespace() || p.Namespace == "kubesphere-monitoring-system" || p.Namespace == "monitoring") {
				key := p.Labels["k8s-app"]
				if key == "" {
					key = p.Labels["app.kubernetes.io/name"]
				}
				if key == "" {
					key = p.Labels["component"]
				}
				if key == "" {
					key = p.Labels["app"]
				}
				if key == "" {
					key = p.Name
					if o := meta.GetControllerOf(p); o != nil {
						key = o.Name
					}
				}
				key = p.Namespace + "/" + key
				pair := components[key]
				pair[1]++
				if row.State == "Ready" {
					pair[0]++
				}
				components[key] = pair
				row.Component = key
			}
		}
		if r.QueryParameter("summary") != "true" || row.State != "Ready" || row.Recent >= 5 || row.OOM {
			rows = append(rows, row)
		}
		target := p.Namespace + "/" + p.Name
		if finished(p) {
			continue
		}
		if row.State != "Ready" && (row.Since == 0 || time.Now().Unix()-row.Since >= 300 || row.State == "CrashLoopBackOff" || row.State == "OOMKilled" || row.State == "ImagePullBackOff") {
			detail := row.State
			msg := p.Status.Message
			for _, c := range p.Status.Conditions {
				if c.Type == v1.PodScheduled && c.Status == v1.ConditionFalse {
					msg = c.Message
				}
			}
			advice := diagnosis(row.State, msg)
			if advice == "" {
				advice = "查看调度事件、容器退出状态和就绪探针"
			}
			level := "warning"
			if p.Namespace == "kube-system" || row.State == "CrashLoopBackOff" || row.State == "OOMKilled" || row.State == "Evicted" {
				level = "error"
			}
			issues = append(issues, finding{level, target, "Pod 未就绪", detail, advice})
		}
		if row.OOM {
			issues = append(issues, finding{"warning", target, "近期内存溢出", "24 小时内有 OOMKilled 退出记录", explain("OOMKilled", "")})
		}
		if row.Recent >= 5 {
			issues = append(issues, finding{"warning", target, "频繁重启", fmt.Sprintf("近 10 分钟观察到 %d 次重启", row.Recent), "核对最近退出原因及重启时间"})
		}
	}
	for _, n := range nodes {
		if n.Capacity.CPU > 0 && n.Requested.CPU*10 >= n.Capacity.CPU*9 || n.Capacity.Memory > 0 && n.Requested.Memory*10 >= n.Capacity.Memory*9 {
			issues = append(issues, finding{"warning", n.Name, "调度余量不足", "CPU 或内存申请达到可分配量的 90%", "核对申请值并评估扩容或迁移"})
		}
	}
	if r.QueryParameter("full") == "true" {
		pvcs, e := h.client.CoreV1().PersistentVolumeClaims("").List(ctx, meta.ListOptions{})
		if e != nil {
			fail(w, e)
			return
		}
		for _, v := range pvcs.Items {
			if v.Status.Phase != v1.ClaimBound {
				issues = append(issues, finding{"warning", v.Namespace + "/" + v.Name, "PVC 未绑定", string(v.Status.Phase), "检查存储类、容量和延迟绑定策略"})
			}
		}
		deps, e := h.client.AppsV1().Deployments("").List(ctx, meta.ListOptions{})
		if e != nil {
			fail(w, e)
			return
		}
		for _, d := range deps.Items {
			if d.Spec.Replicas != nil && d.Status.AvailableReplicas < *d.Spec.Replicas {
				issues = append(issues, finding{"warning", d.Namespace + "/" + d.Name, "Deployment 副本不足", "可用副本低于期望值", "检查工作负载事件、滚动更新和就绪探针"})
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	for _, pair := range components {
		health.Components.observe(pair[0] == pair[1])
	}
	_ = w.WriteEntity(map[string]interface{}{"resolved": history, "observedSince": window, "health": health, "time": time.Now().UTC(), "nodes": nodes, "total": total, "pods": rows, "items": issues, "components": components})
}

func explain(reason, msg string) string {
	s := strings.ToLower(msg)
	switch {
	case reason == "OOMKilled":
		return "检查内存峰值和容器内存限制，排查内存泄漏"
	case reason == "Evicted":
		return "查看节点磁盘、inode 和内存压力以及驱逐阈值"
	case reason == "Terminating":
		return "检查 Finalizer、卷卸载和节点连通性，避免直接强删"
	case reason == "Unhealthy":
		return "核对探针路径、端口、超时和应用启动耗时"
	case strings.Contains(s, "manifest unknown") || strings.Contains(s, "not found") && strings.Contains(s, "image"):
		return "核对仓库项目、镜像名称、版本及离线制品是否已导入"
	case strings.Contains(s, "no matching manifest") || strings.Contains(s, "exec format error"):
		return "镜像架构可能不匹配，请核对节点 AMD64 / ARM64 与镜像清单"
	case strings.Contains(s, "connection refused") || strings.Contains(s, "i/o timeout") || strings.Contains(s, "no such host"):
		return "核对目标地址、节点 DNS、端口可达性和网络策略"
	case strings.Contains(s, "x509"):
		return "核对镜像仓库的证书链、域名和节点时间"
	case strings.Contains(s, "unauthorized") || strings.Contains(s, "denied"):
		return "核对镜像拉取密钥、仓库路径与访问权限"
	case reason == "FailedMount" || reason == "FailedAttachVolume":
		return "检查 PVC、CSI 事件和卷挂载权限"
	case reason == "FailedCreatePodSandBox" || strings.Contains(s, "cni"):
		return "检查节点容器运行时、CNI 插件状态和 IP 地址池"
	case reason == "ContainerCreating":
		return "结合事件检查镜像下载、卷挂载和容器网络"
	}
	if a := diagnosis(reason, msg); a != "" {
		return a
	}
	return "对照事件时间查看容器日志和节点状态"
}
func eventTime(e v1.Event) time.Time {
	if e.Series != nil && !e.Series.LastObservedTime.IsZero() {
		return e.Series.LastObservedTime.Time
	}
	if !e.LastTimestamp.IsZero() {
		return e.LastTimestamp.Time
	}
	if !e.EventTime.IsZero() {
		return e.EventTime.Time
	}
	return e.CreationTimestamp.Time
}

func (h *handler) diagnose(r *restful.Request, w *restful.Response) {
	ctx := r.Request.Context()
	p, e := h.client.CoreV1().Pods(r.PathParameter("project")).Get(ctx, r.PathParameter("pod"), meta.GetOptions{})
	if e != nil {
		fail(w, e)
		return
	}
	row := describePod(p)
	h.ops.mu.Lock()
	if a := h.ops.samples[p.UID]; len(a) > 0 && time.Now().Unix()-a[0].at <= 600 && row.Restarts >= a[0].count {
		row.Recent = row.Restarts - a[0].count
	}
	h.ops.mu.Unlock()
	issues := []finding{}
	add := func(target, reason, msg string) {
		issues = append(issues, finding{"warning", target, reason, msg, explain(reason, msg)})
	}
	if row.State != "Ready" {
		add(p.Name, row.State, p.Status.Message)
	}
	for _, c := range p.Status.Conditions {
		if c.Status == v1.ConditionFalse && c.Message != "" {
			add(string(c.Type), c.Reason, c.Message)
		}
	}
	for _, set := range [][]v1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, c := range set {
			if x := c.State.Waiting; x != nil {
				add(c.Name, x.Reason, x.Message)
			}
			for i, x := range []*v1.ContainerStateTerminated{c.State.Terminated, c.LastTerminationState.Terminated} {
				if x != nil && (x.ExitCode != 0 || x.Reason == "OOMKilled") {
					name := c.Name
					if i == 1 {
						name += " · 上次退出"
					}
					add(name, x.Reason, fmt.Sprintf("退出码 %d · %s", x.ExitCode, x.FinishedAt.UTC().Format(time.RFC3339)))
				}
			}
		}
	}
	events, e := h.client.CoreV1().Events(p.Namespace).List(ctx, meta.ListOptions{FieldSelector: fields.OneTermEqualSelector("involvedObject.uid", string(p.UID)).String()})
	if e == nil {
		sort.Slice(events.Items, func(i, j int) bool {
			return eventTime(events.Items[i]).After(eventTime(events.Items[j]))
		})
		count := 0
		for _, ev := range events.Items {
			if ev.InvolvedObject.UID == p.UID && ev.Type == v1.EventTypeWarning {
				add(eventTime(ev).UTC().Format(time.RFC3339), ev.Reason, ev.Message)
				count++
				if count == 10 {
					break
				}
			}
		}
	}
	images := map[string]string{}
	for _, c := range append(p.Spec.Containers[:len(p.Spec.Containers):len(p.Spec.Containers)], p.Spec.InitContainers...) {
		images[c.Name] = c.Image
	}
	names := containerNames(p)
	for _, ic := range p.Spec.InitContainers {
		names = append(names, ic.Name)
	}
	_ = w.WriteEntity(map[string]interface{}{"images": images, "uid": p.UID, "pod": row, "items": issues, "eventsAvailable": e == nil, "containers": names})
}
