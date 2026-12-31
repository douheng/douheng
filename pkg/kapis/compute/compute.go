// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

// Package compute provides cluster-scoped inventory and pool administration.
// Workloads still use the native, namespace-authorized Kubernetes endpoints.
package compute

import (
	"context"
	"encoding/json"
	"fmt"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	errors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	listers "k8s.io/client-go/listers/core/v1"
	"kubesphere.io/kubesphere/pkg/apiserver/runtime"
	"kubesphere.io/kubesphere/pkg/kapis/compute/cardusage"
	"kubesphere.io/kubesphere/pkg/simple/client/monitoring"
)

const (
	group     = "compute.douheng.cn"
	poolKey   = group + "/pool"
	modelKey  = group + "/model"
	ownerKey  = group + "/managed"
	namespace = "douheng-system"
	prefix    = "compute-pool-"
)

type handler struct {
	client  kubernetes.Interface
	pods    listers.PodLister
	lock    sync.Mutex
	npu     npuCache
	ops     opsState
	access  auth.Authorizer
	metrics opsMetrics
}

type pool struct {
	Placement  string   `json:"placement"`
	Projects   []string `json:"projects"`
	Workspaces []string `json:"workspaces"`
	MaxCards   int64    `json:"maxCards"`
	Name       string   `json:"name"`
	Title      string   `json:"title"`
	Version    string   `json:"version"`
	Enabled    bool     `json:"enabled"`
}

// Preserve existing installations that predate the feature switch.
func Enabled() bool { return os.Getenv("DOUHENG_COMPUTE_ENABLED") != "false" }

func Register(c *restful.Container, client kubernetes.Interface, pods listers.PodLister, clientMetrics ...monitoring.Interface) {
	RegisterOperations(c, client, pods, nil, nil, clientMetrics...)
}
func RegisterOperations(c *restful.Container, client kubernetes.Interface, pods listers.PodLister, access auth.Authorizer, stop <-chan struct{}, clientMetrics ...monitoring.Interface) {
	h := &handler{client: client, pods: pods, access: access}
	if len(clientMetrics) > 0 {
		h.metrics, _ = clientMetrics[0].(opsMetrics)
	}
	if stop != nil {
		go h.samplePods(stop)
	}
	if len(clientMetrics) > 0 && os.Getenv("DOUHENG_NPU_EXPORTER") != "false" {
		h.npu.reader, _ = clientMetrics[0].(npuReader)
	}
	ws := runtime.NewWebService(schema.GroupVersion{Group: group, Version: "v1alpha1"})
	ws.Route(ws.GET("/operations").To(h.operations))
	ws.Route(ws.GET("/operations-health").To(h.probes))
	ws.Route(ws.GET("/operations-events").To(h.events))
	ws.Route(ws.GET("/maintenance-history").To(h.history))
	ws.Route(ws.POST("/maintenance/{node}").To(h.startMaintenance))
	ws.Route(ws.GET("/maintenance/{node}").To(h.maintenance))
	ws.Route(ws.GET("/diagnoses/{project}/{pod}").To(h.diagnose))
	if !Enabled() {
		c.Add(ws)
		return
	}
	ws.Route(ws.GET("/pools").To(h.list))
	ws.Route(ws.POST("/pools").To(h.change))
	ws.Route(ws.PUT("/pools/{pool}").To(h.change))
	ws.Route(ws.DELETE("/pools/{pool}").To(h.change))
	ws.Route(ws.PUT("/pools/{pool}/nodes/{node}").To(h.change))
	ws.Route(ws.DELETE("/pools/{pool}/nodes/{node}").To(h.change))
	ws.Route(ws.GET("/faults").To(h.faults))
	ws.Route(ws.POST("/faults").To(h.faults))
	ws.Route(ws.PUT("/faults/{name}").To(h.faults))
	ws.Route(ws.GET("/priorities").To(h.priorities))
	ws.Route(ws.GET("/capacity").To(h.capacity))
	ws.Route(ws.GET("/tasks").To(h.tasks))
	ws.Route(ws.GET("/quotas").To(h.quotas))
	ws.Route(ws.PUT("/quotas/{project}").To(h.quotas))
	ws.Route(ws.DELETE("/quotas/{project}").To(h.quotas))
	ws.Route(ws.GET("/inspections").To(h.inspect))
	ws.Route(ws.GET("/assignments/{node}").To(h.assignments))
	c.Add(ws)
}

func fail(w *restful.Response, err error) {
	code := http.StatusInternalServerError
	if s, ok := err.(errors.APIStatus); ok && s.Status().Code != 0 {
		code = int(s.Status().Code)
	}
	_ = w.WriteHeaderAndEntity(code, map[string]interface{}{"code": code, "message": err.Error()})
}

func decode(cm *v1.ConfigMap) pool {
	return pool{cm.Data["placement"], strings.Fields(cm.Data["projects"]), strings.Fields(cm.Data["workspaces"]), maxCards(cm), strings.TrimPrefix(cm.Name, prefix), cm.Data["title"], cm.ResourceVersion, cm.Data["enabled"] == "true"}
}

func (h *handler) list(r *restful.Request, w *restful.Response) {
	cms, err := h.client.CoreV1().ConfigMaps(namespace).List(r.Request.Context(), meta.ListOptions{LabelSelector: ownerKey + "=pool"})
	if err != nil {
		fail(w, err)
		return
	}
	project := r.QueryParameter("project")
	var ns *v1.Namespace
	if project != "" {
		if len(validation.IsDNS1123Label(project)) != 0 {
			fail(w, errors.NewBadRequest("项目名不正确"))
			return
		}
		ns, err = h.client.CoreV1().Namespaces().Get(r.Request.Context(), project, meta.GetOptions{})
		if err != nil {
			fail(w, err)
			return
		}
	}
	items := []pool{}
	for i := range cms.Items {
		if strings.HasPrefix(cms.Items[i].Name, prefix) {
			p := decode(&cms.Items[i])
			if ns == nil || (p.Enabled && p.allows(ns)) {
				items = append(items, p)
			}
		}
	}
	if ns != nil && r.QueryParameter("studio") == "true" {
		nodes, e := h.client.CoreV1().Nodes().List(r.Request.Context(), meta.ListOptions{})
		if e != nil {
			fail(w, e)
			return
		}
		pods, e := h.pods.List(labels.Everything())
		if e != nil {
			fail(w, e)
			return
		}
		_ = w.WriteEntity(map[string]interface{}{"items": items, "options": studioOptions(nodes.Items, pods, items)})
		return
	}
	_ = w.WriteEntity(map[string]interface{}{"items": items})
}

func (h *handler) change(r *restful.Request, w *restful.Response) {
	h.lock.Lock()
	defer h.lock.Unlock()
	ctx := r.Request.Context()
	action := r.Request.Method
	name, node := r.PathParameter("pool"), r.PathParameter("node")
	var body struct {
		pool
		Model string `json:"model"`
	}
	if action != "DELETE" {
		if err := r.ReadEntity(&body); err != nil {
			fail(w, errors.NewBadRequest("请求内容不正确"))
			return
		}
		if action == "POST" {
			name = body.Name
		}
	}
	if len(validation.IsDNS1123Label(name)) != 0 {
		fail(w, errors.NewBadRequest("资源池名称必须是合法的 DNS 标签"))
		return
	}
	cmClient := h.client.CoreV1().ConfigMaps(namespace)
	cm := &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: prefix + name, Labels: map[string]string{ownerKey: "pool"}}}
	var err error
	if action != "POST" {
		cm, err = cmClient.Get(ctx, prefix+name, meta.GetOptions{})
		if err != nil {
			fail(w, err)
			return
		}
		if cm.Labels[ownerKey] != "pool" {
			fail(w, errors.NewForbidden(schema.GroupResource{Group: group, Resource: "pools"}, name, fmt.Errorf("非算力资源池")))
			return
		}
	}
	switch {
	case node != "":
		err = h.membership(ctx, name, node, body.Model, action == "DELETE")
	case action == "DELETE":
		var ns *v1.NodeList
		ns, err = h.client.CoreV1().Nodes().List(ctx, meta.ListOptions{LabelSelector: poolKey + "=" + name, Limit: 1})
		if err == nil && len(ns.Items) > 0 {
			err = errors.NewBadRequest("请先移出池内所有节点")
		}
		if err == nil {
			err = cmClient.Delete(ctx, cm.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{ResourceVersion: &cm.ResourceVersion}})
		}
	default:
		if len([]rune(body.Title)) > 80 {
			fail(w, errors.NewBadRequest("显示名称最多 80 字"))
			return
		}
		if body.MaxCards < 0 {
			fail(w, errors.NewBadRequest("单个 Pod 卡数上限不能为负数"))
			return
		}
		for _, id := range append(append([]string{}, body.Projects...), body.Workspaces...) {
			if len(validation.IsDNS1123Label(id)) != 0 {
				fail(w, errors.NewBadRequest("授权项目或企业空间名称无效"))
				return
			}
		}
		if body.Placement == "" {
			body.Placement = cm.Data["placement"]
		}
		if body.Placement != "" && body.Placement != "balanced" && body.Placement != "pack" && body.Placement != "spread" {
			fail(w, errors.NewBadRequest("不支持的放置策略"))
			return
		}
		cm.Data = map[string]string{"placement": body.Placement, "projects": strings.Join(body.Projects, " "), "workspaces": strings.Join(body.Workspaces, " "), "maxCards": fmt.Sprint(body.MaxCards), "title": strings.TrimSpace(body.Title), "enabled": fmt.Sprint(body.Enabled)}
		if action == "POST" {
			cm, err = cmClient.Create(ctx, cm, meta.CreateOptions{})
		} else {
			if body.Version != cm.ResourceVersion {
				fail(w, errors.NewBadRequest("资源池已变更，请刷新"))
				return
			}
			cm, err = cmClient.Update(ctx, cm, meta.UpdateOptions{})
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	_ = w.WriteEntity(decode(cm))
}

func whole(key string) bool { return cardusage.Whole(key) }

func (h *handler) membership(ctx context.Context, name, node, model string, remove bool) error {
	if len(validation.IsDNS1123Subdomain(node)) > 0 {
		return errors.NewBadRequest("节点名不正确")
	}
	client := h.client.CoreV1().Nodes()
	n, err := client.Get(ctx, node, meta.GetOptions{})
	if err != nil {
		return err
	}
	current := n.Labels[poolKey]
	patch := map[string]interface{}{poolKey: nil, modelKey: nil}
	if remove {
		if current != name {
			return errors.NewBadRequest("节点不属于该资源池")
		}
		pods, err := h.pods.List(labels.Everything())
		if err != nil {
			return err
		}
		for _, p := range pods {
			if p.Spec.NodeName == node && len(requests(p)) > 0 {
				return errors.NewBadRequest("节点仍有算力任务，请先释放设备")
			}
		}
	} else {
		if current != "" || n.Labels[modelKey] != "" {
			return errors.NewBadRequest("节点已有资源池或设备标签，请先核对")
		}
		if model == "" || len(validation.IsValidLabelValue(model)) > 0 {
			return errors.NewBadRequest("设备型号需为有效的 Kubernetes 标签值")
		}
		count := 0
		for k, q := range n.Status.Allocatable {
			if whole(string(k)) && q.Sign() > 0 {
				count++
			}
		}
		if count != 1 || shared(n) {
			return errors.NewBadRequest("仅支持单一整卡资源类型的节点")
		}
		patch[poolKey] = name
		patch[modelKey] = model
	}
	payload, _ := json.Marshal(map[string]interface{}{"metadata": map[string]interface{}{"resourceVersion": n.ResourceVersion, "labels": patch}})
	_, err = client.Patch(ctx, node, types.MergePatchType, payload, meta.PatchOptions{})
	return err
}

func shared(n *v1.Node) bool {
	replicas := n.Labels["nvidia.com/gpu.replicas"]
	if (replicas != "" && replicas != "1") || cardusage.HAMiSlots(n) {
		return true
	}
	for k, q := range n.Status.Allocatable {
		if q.Sign() > 0 && (strings.HasPrefix(string(k), "nvidia.com/mig-") || k == "nvidia.com/gpu.shared") {
			return true
		}
	}
	return false
}

func requests(p *v1.Pod) map[string]int64 { return cardusage.Requests(p) }

func (h *handler) tasks(r *restful.Request, w *restful.Response) {
	pods, err := h.pods.List(labels.Everything())
	if err != nil {
		fail(w, err)
		return
	}
	items := []map[string]interface{}{}
	for _, p := range pods {
		req := requests(p)
		if len(req) == 0 {
			continue
		}
		status, message, advice, waiting := taskState(p, time.Now())
		priority := int32(0)
		if p.Spec.Priority != nil {
			priority = *p.Spec.Priority
		}
		items = append(items, map[string]interface{}{"priority": priority, "priorityClass": p.Spec.PriorityClassName, "queued": cardusage.Queued(p), "name": p.Name, "namespace": p.Namespace, "node": p.Spec.NodeName, "resources": req, "pool": p.Spec.NodeSelector[poolKey], "status": status, "message": message, "created": p.CreationTimestamp, "uid": p.UID, "containers": containerNames(p), "diagnosis": advice, "pending": p.Status.Phase == v1.PodPending && p.DeletionTimestamp == nil, "waitingSeconds": waiting, "timing": taskTiming(p, time.Now())})
	}
	_ = w.WriteEntity(map[string]interface{}{"items": items})
}

func (h *handler) priorities(r *restful.Request, w *restful.Response) {
	list, err := h.client.SchedulingV1().PriorityClasses().List(r.Request.Context(), meta.ListOptions{})
	if err != nil {
		fail(w, err)
		return
	}
	names := []string{}
	for _, pc := range list.Items {
		if pc.PreemptionPolicy == nil || *pc.PreemptionPolicy != v1.PreemptNever || pc.GlobalDefault {
			continue
		}
		if (pc.Name == "douheng-compute-high" && pc.Value == 1000) || (pc.Name == "douheng-compute-low" && pc.Value == -1000) {
			names = append(names, pc.Name)
		}
	}
	_ = w.WriteEntity(map[string]interface{}{"items": names})
}
