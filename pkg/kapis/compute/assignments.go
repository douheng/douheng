// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"context"
	"encoding/json"
	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	errors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	"kubesphere.io/kubesphere/pkg/computeagent"
	"strings"
	"time"
)

// Keep allocation (kubelet) and actual processes (cgroup) independent.
// Never infer a process owner from matching card counts or an index.
func correlate(report *computeagent.Report, pods []*v1.Pod, node string) {
	containers := map[string]computeagent.Allocation{}
	active := map[[3]string]*v1.Pod{}
	waiting := map[[3]string]bool{}
	for _, pod := range pods {
		if pod.Spec.NodeName != node || (pod.Status.Phase != v1.PodRunning && pod.Status.Phase != v1.PodPending) || pod.CreationTimestamp.Time.After(report.At) {
			continue
		}
		// Kubelet can reserve a device before a container starts. Only trust the
		// reported device for a declared container in the current Pod lifetime.
		if pod.DeletionTimestamp == nil {
			for _, specs := range [][]v1.Container{pod.Spec.Containers, pod.Spec.InitContainers} {
				for _, spec := range specs {
					key := [3]string{pod.Namespace, pod.Name, spec.Name}
					if pod.Status.Phase == v1.PodPending {
						active[key] = pod
						waiting[key] = true
					}
				}
			}
		}
		for _, statuses := range [][]v1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses} {
			for _, c := range statuses {
				key := [3]string{pod.Namespace, pod.Name, c.Name}
				if c.State.Terminated != nil || (c.State.Running != nil && c.State.Running.StartedAt.Time.After(report.At)) {
					delete(active, key)
					delete(waiting, key)
					continue
				}
				if c.State.Running == nil {
					if c.State.Waiting != nil && pod.DeletionTimestamp == nil {
						active[key] = pod
						waiting[key] = true
					}
					continue
				}
				a := computeagent.Allocation{Namespace: pod.Namespace, Pod: pod.Name, Container: c.Name}
				active[key] = pod
				delete(waiting, key)
				if _, id, ok := strings.Cut(c.ContainerID, "://"); ok && len(id) == 64 {
					containers[id] = a
				}
			}
		}
	}
	var current []computeagent.Allocation
	for _, a := range report.Allocations {
		key := [3]string{a.Namespace, a.Pod, a.Container}
		pod := active[key]
		a.Waiting = waiting[key]
		if pod == nil {
			continue
		}
		if a.DeviceID != "" && !matchesAscend(pod, a.DeviceID) {
			report.AscendConflict = true
			continue
		}
		current = append(current, a)
	}
	report.Allocations = current
	for i := range report.Processes {
		p := &report.Processes[i]
		p.Owner = nil
		if a, ok := containers[p.ContainerID]; ok {
			a.UUID, a.DeviceID = p.UUID, p.DeviceID
			p.Owner = &a
		}
		p.ContainerID = ""
	}
}

// Annotations can veto a mismatch, but cannot identify a container.
func matchesAscend(pod *v1.Pod, id string) bool {
	for _, key := range []string{"huawei.com/kltDev", "huawei.com/AscendReal"} {
		raw, ok := pod.Annotations[key]
		if !ok {
			continue
		}
		found := false
		for _, device := range strings.Split(raw, ",") {
			if strings.TrimSpace(device) == id {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (h *handler) assignments(r *restful.Request, w *restful.Response) {
	node := r.PathParameter("node")
	if len(validation.IsDNS1123Subdomain(node)) != 0 {
		fail(w, errors.NewBadRequest("节点名称无效"))
		return
	}
	pods, err := h.pods.List(labels.Everything())
	if err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Request.Context(), 5*time.Second)
	defer cancel()
	tail, limit := int64(1), int64(256*1024)
	for _, p := range pods {
		owner := metaOwner(p)
		if p.Namespace != namespace || p.Spec.NodeName != node || p.Status.Phase != v1.PodRunning || !owner || p.DeletionTimestamp != nil {
			continue
		}
		data, err := h.client.CoreV1().Pods(namespace).GetLogs(p.Name, &v1.PodLogOptions{Container: "collector", TailLines: &tail, LimitBytes: &limit}).DoRaw(ctx)
		var report computeagent.Report
		if err != nil || json.Unmarshal(data, &report) != nil || time.Since(report.At) > time.Minute || time.Until(report.At) > 30*time.Second {
			continue
		}
		correlate(&report, pods, node)
		h.enrichNPU(ctx, node, pods, &report)
		_ = w.WriteEntity(report)
		return
	}
	report := computeagent.Report{At: time.Now()}
	h.enrichNPU(ctx, node, pods, &report)
	if len(report.NPU) > 0 {
		_ = w.WriteEntity(report)
		return
	}
	_ = w.WriteEntity(map[string]string{"message": "未收到有效采集数据，请检查节点采集器和时间同步"})
}

func metaOwner(p *v1.Pod) bool {
	for _, o := range p.OwnerReferences {
		if o.Controller != nil && *o.Controller && o.Kind == "DaemonSet" && (o.Name == "dh-compute-agent" || o.Name == "dh-compute-agent-ascend") {
			return true
		}
	}
	return false
}
