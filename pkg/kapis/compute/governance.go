// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/emicklei/go-restful/v3"
	ar "k8s.io/api/admissionregistration/v1"
	v1 "k8s.io/api/core/v1"
	errors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func maxCards(cm *v1.ConfigMap) int64 {
	n, _ := strconv.ParseInt(cm.Data["maxCards"], 10, 64)
	return n
}

func (p pool) allows(ns *v1.Namespace) bool {
	if len(p.Projects)+len(p.Workspaces) == 0 {
		return true
	}
	for _, name := range p.Projects {
		if name == ns.Name {
			return true
		}
	}
	for _, name := range p.Workspaces {
		if name != "" && name == ns.Labels["kubesphere.io/workspace"] {
			return true
		}
	}
	return false
}

// PoolAdmission is enabled explicitly for clusters that manage all whole cards through pools.
type PoolAdmission struct{ Reader client.Reader }

func (a *PoolAdmission) Handle(ctx context.Context, r admission.Request) admission.Response {
	var pod v1.Pod
	if err := json.Unmarshal(r.Object.Raw, &pod); err != nil {
		return admission.Errored(400, err)
	}
	pod.Status = v1.PodStatus{}
	req := requests(&pod)
	if len(req) == 0 {
		return admission.Allowed("")
	}
	name := pod.Spec.NodeSelector[poolKey]
	if len(validation.IsDNS1123Label(name)) > 0 || pod.Spec.NodeName != "" || (pod.Spec.SchedulerName != "" && pod.Spec.SchedulerName != "default-scheduler") {
		return admission.Denied("整卡 Pod 须通过资源池和默认调度器分配，不能直接指定 nodeName")
	}
	cm := &v1.ConfigMap{}
	if err := a.Reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: prefix + name}, cm); err != nil || cm.Labels[ownerKey] != "pool" {
		return admission.Denied("无法读取目标算力资源池")
	}
	ns := &v1.Namespace{}
	if err := a.Reader.Get(ctx, client.ObjectKey{Name: r.Namespace}, ns); err != nil {
		return admission.Denied("无法确认项目所属企业空间")
	}
	p := decode(cm)
	if !p.Enabled || !p.allows(ns) {
		return admission.Denied("资源池已暂停或项目未获授权")
	}
	if p.MaxCards > 0 {
		left := p.MaxCards
		for _, n := range req {
			if n > left {
				return admission.Denied("超过资源池单个 Pod 卡数上限")
			}
			left -= n
		}
	}
	return admission.Allowed("")
}

const quotaName = "douheng-compute-cards"

type cardQuota struct {
	Project string           `json:"project"`
	Version string           `json:"version"`
	Hard    map[string]int64 `json:"hard"`
	Used    map[string]int64 `json:"used"`
}

func quotaView(q *v1.ResourceQuota) cardQuota {
	item := cardQuota{q.Namespace, q.ResourceVersion, map[string]int64{}, map[string]int64{}}
	for key, n := range q.Spec.Hard {
		k := strings.TrimPrefix(string(key), "requests.")
		item.Hard[k] = n.Value()
		if used, ok := q.Status.Used[key]; ok {
			item.Used[k] = used.Value()
		}
	}
	return item
}

// The compute administrator can only modify our dedicated quota, never unrelated limits.
func (h *handler) quotas(r *restful.Request, w *restful.Response) {
	ctx := r.Request.Context()
	project := r.PathParameter("project")
	if r.Request.Method == "GET" {
		list, err := h.client.CoreV1().ResourceQuotas("").List(ctx, meta.ListOptions{LabelSelector: ownerKey + "=quota"})
		if err != nil {
			fail(w, err)
			return
		}
		items := []cardQuota{}
		for i := range list.Items {
			q := &list.Items[i]
			if q.Name == quotaName {
				items = append(items, quotaView(q))
			}
		}
		config, err := h.client.AdmissionregistrationV1().ValidatingWebhookConfigurations().Get(ctx, "pools.compute.douheng.cn", meta.GetOptions{})
		state, detail := h.checkAdmission(ctx, config, err)
		_ = w.WriteEntity(map[string]interface{}{"items": items, "webhookRegistered": err == nil, "admissionState": state, "admissionDetail": detail})
		return
	}
	if len(validation.IsDNS1123Label(project)) > 0 {
		fail(w, errors.NewBadRequest("项目名无效"))
		return
	}
	c := h.client.CoreV1().ResourceQuotas(project)
	q, err := c.Get(ctx, quotaName, meta.GetOptions{})
	create := errors.IsNotFound(err)
	if err != nil && (!create || r.Request.Method == "DELETE") {
		fail(w, err)
		return
	}
	if create {
		q = &v1.ResourceQuota{ObjectMeta: meta.ObjectMeta{Name: quotaName, Namespace: project, Labels: map[string]string{ownerKey: "quota"}}}
	} else if q.Labels[ownerKey] != "quota" {
		fail(w, errors.NewBadRequest("同名配额不归算力中心管理"))
		return
	}
	if r.Request.Method == "DELETE" {
		if q.ResourceVersion != r.QueryParameter("version") {
			fail(w, errors.NewBadRequest("配额已变更，请刷新"))
			return
		}
		if err = c.Delete(ctx, quotaName, meta.DeleteOptions{Preconditions: &meta.Preconditions{ResourceVersion: &q.ResourceVersion}}); err != nil {
			fail(w, err)
			return
		}
		_ = w.WriteEntity(quotaView(q))
		return
	}
	var body cardQuota
	if r.ReadEntity(&body) != nil || len(body.Hard) == 0 || body.Version != q.ResourceVersion {
		fail(w, errors.NewBadRequest("配额为空或已变更，请刷新"))
		return
	}
	q.Spec.Hard = v1.ResourceList{}
	for key, n := range body.Hard {
		if !whole(key) || len(validation.IsQualifiedName(key)) > 0 || n < 0 || n > 1000000 {
			fail(w, errors.NewBadRequest(fmt.Sprintf("整卡配额无效 %s", key)))
			return
		}
		q.Spec.Hard[v1.ResourceName("requests."+key)] = *resource.NewQuantity(n, resource.DecimalSI)
	}
	if create {
		q, err = c.Create(ctx, q, meta.CreateOptions{})
	} else {
		q, err = c.Update(ctx, q, meta.UpdateOptions{})
	}
	if err != nil {
		fail(w, err)
		return
	}
	_ = w.WriteEntity(quotaView(q))
}

func (h *handler) checkAdmission(ctx context.Context, c *ar.ValidatingWebhookConfiguration, err error) (string, string) {
	if errors.IsNotFound(err) {
		return "disabled", "未启用资源池准入，其他入口提交的 Pod 可能绕过池限制。迁移整卡工作负载后可设置 compute_pool_admission: true。"
	}
	if err != nil || c == nil {
		return "unknown", "无法读取准入配置，请检查权限"
	}
	for _, w := range c.Webhooks {
		s := w.ClientConfig.Service
		if w.Name != "pools.compute.douheng.cn" || s == nil || s.Path == nil || *s.Path != "/validate-compute-pool" || len(w.ClientConfig.CABundle) == 0 || w.FailurePolicy == nil || *w.FailurePolicy != ar.Fail || len(w.MatchConditions) != 1 || w.MatchConditions[0].Name != "accelerated-containers" || restricted(w.NamespaceSelector) || restricted(w.ObjectSelector) {
			continue
		}
		covers := false
		for _, rule := range w.Rules {
			if len(rule.Operations) == 1 && rule.Operations[0] == ar.Create && len(rule.Resources) == 1 && rule.Resources[0] == "pods" && len(rule.APIGroups) == 1 && rule.APIGroups[0] == "" && len(rule.APIVersions) == 1 && rule.APIVersions[0] == "v1" {
				covers = true
			}
		}
		if !covers {
			continue
		}
		endpoints, e := h.client.DiscoveryV1().EndpointSlices(s.Namespace).List(ctx, meta.ListOptions{LabelSelector: "kubernetes.io/service-name=" + s.Name})
		if e != nil {
			return "unknown", "准入已注册，无法读取服务端点，请检查权限"
		}
		for _, slice := range endpoints.Items {
			for _, ep := range slice.Endpoints {
				if len(ep.Addresses) > 0 && ep.Conditions.Ready != nil && *ep.Conditions.Ready {
					return "ready", "资源池准入已注册，服务端点就绪。仅检查配置与端点，实际拦截请用服务端试运行验证。"
				}
			}
		}
		return "unavailable", "资源池准入服务无就绪端点，整卡 Pod 创建可能被拒绝"
	}
	return "invalid", "资源池准入配置不完整，请检查证书、匹配规则、服务路径及失败策略"
}

func restricted(s *meta.LabelSelector) bool {
	return s != nil && (len(s.MatchLabels) > 0 || len(s.MatchExpressions) > 0)
}

// AllowsInference applies the same pool restrictions as whole-card admission.
func AllowsInference(cm *v1.ConfigMap, ns *v1.Namespace, cards int32) bool {
	p := decode(cm)
	return cm.Labels[ownerKey] == "pool" && p.Enabled && p.allows(ns) && cards > 0 && (p.MaxCards == 0 || int64(cards) <= p.MaxCards)
}
