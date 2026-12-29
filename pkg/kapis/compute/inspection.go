// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"strings"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

func diagnosis(status, msg string) string {
	switch {
	case status == "ImagePullBackOff" || status == "ErrImagePull":
		return "检查镜像地址、仓库凭证及节点网络"
	case status == "CrashLoopBackOff":
		return "检查启动命令、上一次日志及内存限制"
	}
	var hints []string
	gpu := strings.Contains(msg, "Insufficient nvidia.com") || strings.Contains(msg, "Insufficient huawei.com/Ascend") || strings.Contains(msg, "Insufficient huawei.com/npu")
	if gpu {
		hints = append(hints, "单节点空闲卡不足，请检查型号和节点可用卡数")
	}
	if strings.Contains(msg, "affinity") || strings.Contains(msg, "selector") {
		hints = append(hints, "请核对节点标签、节点选择器和亲和性规则")
	}
	if strings.Contains(msg, "untolerated taint") {
		hints = append(hints, "节点存在未容忍的污点，请核对容忍度和节点维护状态")
	}
	if strings.Contains(msg, "Insufficient") && (!gpu || strings.Contains(msg, "Insufficient cpu") || strings.Contains(msg, "Insufficient memory")) {
		hints = append(hints, "节点资源不足，请检查 CPU 和内存申请")
	}
	if strings.Contains(msg, "unbound") {
		hints = append(hints, "存储卷未绑定，请检查 PVC 和 StorageClass")
	}
	if strings.Contains(msg, "quota") {
		hints = append(hints, "请检查项目配额与当前用量")
	}
	return strings.Join(hints, "；")
}

func containerNames(p *v1.Pod) []string {
	names := []string{}
	for _, c := range p.Spec.Containers {
		names = append(names, c.Name)
	}
	return names
}

type finding struct {
	Level  string `json:"level"`
	Target string `json:"target"`
	Check  string `json:"check"`
	Detail string `json:"detail"`
	Advice string `json:"advice"`
}

func inspectNode(n *v1.Node) []finding {
	var out []finding
	ready := false
	for _, c := range n.Status.Conditions {
		switch c.Type {
		case v1.NodeReady:
			ready = c.Status == v1.ConditionTrue
		case v1.NodeMemoryPressure, v1.NodeDiskPressure, v1.NodePIDPressure, v1.NodeNetworkUnavailable:
			if c.Status != v1.ConditionFalse {
				advice := map[v1.NodeConditionType]string{v1.NodeMemoryPressure: "检查内存请求和 OOM 事件", v1.NodeDiskPressure: "检查镜像盘、日志及 inode", v1.NodePIDPressure: "检查进程数和 PID 限制", v1.NodeNetworkUnavailable: "检查 CNI 与节点路由"}
				out = append(out, finding{"warning", n.Name, string(c.Type), string(c.Status) + " " + c.Reason, advice[c.Type]})
			}
		}
	}
	if !ready {
		out = append(out, finding{"error", n.Name, "节点未就绪", "Ready 未上报或非 True", "检查 kubelet、容器运行时及控制平面连通性"})
	}
	if n.Spec.Unschedulable {
		out = append(out, finding{"warning", n.Name, "已暂停调度", "不接受新任务", "确认维护结束后再恢复调度"})
	}
	if n.Labels[poolKey] != "" || n.Labels["nvidia.com/gpu.present"] == "true" || n.Labels["node.kubernetes.io/npu.chip.name"] == "Ascend950DT" {
		count := 0
		for key, q := range n.Status.Allocatable {
			if whole(string(key)) && q.Sign() > 0 {
				count++
			}
		}
		if count == 0 && !shared(n) {
			out = append(out, finding{"warning", n.Name, "未注册整卡", "未发现可分配的 GPU / NPU", "检查设备插件、驱动和运行时"})
		}
	}
	return out
}

func (h *handler) inspect(r *restful.Request, w *restful.Response) {
	list, err := h.client.CoreV1().Nodes().List(r.Request.Context(), meta.ListOptions{})
	if err != nil {
		fail(w, err)
		return
	}
	pods, err := h.pods.List(labels.Everything())
	if err != nil {
		fail(w, err)
		return
	}
	checks := []finding{}
	nodes := []map[string]interface{}{}
	for i := range list.Items {
		n := &list.Items[i]
		ip := ""
		for _, a := range n.Status.Addresses {
			if a.Type == v1.NodeInternalIP {
				ip = a.Address
				break
			}
		}
		info := n.Status.NodeInfo
		issues := inspectNode(n)
		nodes = append(nodes, map[string]interface{}{"name": n.Name, "ip": ip, "os": info.OSImage, "arch": info.Architecture, "kernel": info.KernelVersion, "runtime": info.ContainerRuntimeVersion, "kubelet": info.KubeletVersion, "issues": len(issues), "pool": n.Labels[poolKey]})
		checks = append(checks, issues...)
	}
	checked := 0
	for _, p := range pods {
		if p.Namespace != "kube-system" && p.Namespace != "douheng-system" && p.Namespace != "kubesphere-monitoring-system" {
			continue
		}
		if p.DeletionTimestamp != nil || p.Status.Phase == v1.PodSucceeded {
			continue
		}
		checked++
		ready := false
		for _, c := range p.Status.Conditions {
			if c.Type == v1.PodReady && c.Status == v1.ConditionTrue {
				ready = true
			}
		}
		if ready {
			continue
		}
		reason := string(p.Status.Phase)
		for _, cs := range p.Status.ContainerStatuses {
			if cs.State.Waiting != nil {
				reason = cs.State.Waiting.Reason
				break
			}
		}
		advice := diagnosis(reason, "")
		if advice == "" {
			advice = "查看 Pod 事件、就绪探针和容器日志"
		}
		checks = append(checks, finding{"warning", p.Spec.NodeName, "系统组件未就绪", p.Namespace + "/" + p.Name + " · " + reason, advice})
	}
	_ = w.WriteEntity(map[string]interface{}{"time": time.Now().UTC(), "nodes": nodes, "items": checks, "pods": checked})
}
