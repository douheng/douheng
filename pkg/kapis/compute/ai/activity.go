package ai

import (
	"context"
	"fmt"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"kubesphere.io/kubesphere/pkg/kapis/compute/cardusage"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Each device needs the full window of one-minute recording rules, including
// a recent sample. Do not use the aggregate card-hours to infer inactivity.
func activityQuery(ns string) string {
	selector := fmt.Sprintf(`douheng:gpu_util{namespace=%q,pod=~"dev-.+"}`, ns)
	return fmt.Sprintf("max_over_time(%[1]s[30m]) and (count_over_time(%[1]s[30m]) >= 30) and (timestamp(%[1]s) > time() - 90)", selector)
}

func studioActivity(pods []v1.Pod, samples []sample, now time.Time) map[string]string {
	result := map[string]string{}
	byPod := map[string][]sample{}
	for _, s := range samples {
		byPod[s.Metric["pod"]] = append(byPod[s.Metric["pod"]], s)
	}
	for i := range pods {
		p := &pods[i]
		uid := p.Labels[group+"/studio"]
		if uid == "" || p.DeletionTimestamp != nil || p.Status.Phase != v1.PodRunning {
			continue
		}
		_, duplicate := result[uid]
		result[uid] = "unknown"
		if duplicate || len(p.Status.ContainerStatuses) == 0 {
			continue
		}
		ready := true
		for _, c := range p.Status.ContainerStatuses {
			if !c.Ready || c.State.Running == nil || c.State.Running.StartedAt.IsZero() || now.Sub(c.State.Running.StartedAt.Time) < 30*time.Minute {
				ready = false
			}
		}
		counts := cardusage.Requests(p)
		if !ready || len(counts) != 1 {
			continue
		}
		resource, id, cards := "nvidia_com_gpu", "UUID", counts["nvidia.com/gpu"]
		if cards == 0 {
			resource, id, cards = "huawei_com_npu", "id", counts["huawei.com/npu"]
		}
		rows := byPod[p.Name]
		if cards <= 0 || int64(len(rows)) != cards {
			continue
		}
		seen := map[string]bool{}
		state := "quiet"
		for _, s := range rows {
			m := s.Metric
			v, ok := number(s)
			if !ok || v < 0 || v > 100 || m["namespace"] != p.Namespace || m["node"] != p.Spec.NodeName || m["resource"] != resource || m[id] == "" || seen[m[id]] {
				state = "unknown"
				break
			}
			seen[m[id]] = true
			if v > 0 {
				state = "active"
			}
		}
		result[uid] = state
	}
	return result
}

func writeActivity(ctx context.Context, api client.Client, a auth.Authorizer, ns string, w *restful.Response) {
	for _, resource := range []string{"developmentinstances", "pods"} {
		if !allowed(ctx, a, ns, "list", resource) {
			w.WriteErrorString(403, "需要项目开发实例与 Pod 列表权限")
			return
		}
	}
	var pods v1.PodList
	if api.List(ctx, &pods, client.InNamespace(ns), client.HasLabels{group + "/studio"}) != nil {
		w.WriteErrorString(503, "无法读取开发实例 Pod")
		return
	}
	now := time.Now()
	samples, err := query(ctx, activityQuery(ns), "")
	if err != nil {
		w.WriteErrorString(503, "无法读取开发实例监控，请核对 Prometheus 与计量规则")
		return
	}
	w.WriteEntity(map[string]any{"activity": studioActivity(pods.Items, samples, now), "at": now})
}
