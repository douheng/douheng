// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	policy "k8s.io/api/policy/v1"
	errors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/util/retry"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"os"
	"reflect"
	"slices"
	"time"
)

const journal = "dh-maintenance-history"

type job struct {
	ID      string    `json:"id"`
	Node    string    `json:"node"`
	Actor   string    `json:"actor"`
	Action  string    `json:"action"`
	Status  string    `json:"status"`
	Message string    `json:"message"`
	Start   time.Time `json:"start"`
	Updated time.Time `json:"updated"`
	Done    int       `json:"done"`
	Total   int       `json:"total"`
}

func opsNamespace() string {
	if n := os.Getenv("DOUHENG_SYSTEM_NAMESPACE"); n != "" {
		return n
	}
	return namespace
}
func (h *handler) readJobs(ctx context.Context) (*v1.ConfigMap, []job, error) {
	cm, e := h.client.CoreV1().ConfigMaps(opsNamespace()).Get(ctx, journal, meta.GetOptions{})
	rows := []job{}
	if errors.IsNotFound(e) {
		return nil, rows, nil
	}
	if e != nil {
		return nil, nil, e
	}
	if cm.Data["jobs"] != "" {
		if e = json.Unmarshal([]byte(cm.Data["jobs"]), &rows); e != nil {
			return nil, nil, e
		}
	}
	for i := range rows {
		if rows[i].Status == "执行中" && time.Since(rows[i].Start) > 16*time.Minute {
			rows[i].Status = "已超时"
			rows[i].Message = "执行超时或服务重启，请重新预检节点，未自动重试"
		}
	}
	return cm, rows, nil
}
func (h *handler) history(r *restful.Request, w *restful.Response) {
	_, rows, e := h.readJobs(r.Request.Context())
	if e != nil {
		fail(w, e)
		return
	}
	_ = w.WriteEntity(map[string]interface{}{"items": rows})
}

// Serialize concurrent submissions across API replicas using resourceVersion.
func (h *handler) saveJob(ctx context.Context, j job, create bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cm, rows, e := h.readJobs(ctx)
		if e != nil {
			return e
		}
		j.Updated = time.Now().UTC()
		found := false
		for i, v := range rows {
			if create && v.Status == "执行中" && v.Node == j.Node {
				return errors.NewBadRequest("该节点已有维护任务")
			}
			if v.ID == j.ID {
				rows[i] = j
				found = true
			}
		}
		if create {
			rows = append([]job{j}, rows...)
		} else if !found {
			return fmt.Errorf("维护记录不存在")
		}
		if len(rows) > 100 {
			for i := len(rows) - 1; i >= 0 && len(rows) > 100; i-- {
				if rows[i].Status != "执行中" {
					rows = append(rows[:i], rows[i+1:]...)
				}
			}
		}
		if len(rows) > 100 {
			return errors.NewBadRequest("并发维护任务过多")
		}
		b, _ := json.Marshal(rows)
		cli := h.client.CoreV1().ConfigMaps(opsNamespace())
		if cm == nil {
			_, e = cli.Create(ctx, &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: journal}, Data: map[string]string{"jobs": string(b)}}, meta.CreateOptions{})
		} else {
			if cm.Data == nil {
				cm.Data = map[string]string{}
			}
			cm.Data["jobs"] = string(b)
			_, e = cli.Update(ctx, cm, meta.UpdateOptions{})
		}
		return e
	})
}
func (h *handler) checkJob(u user.Info, node string, rows []relocation) error {
	if u == nil || h.access == nil {
		return errors.NewUnauthorized("无法确认操作人")
	}
	check := func(a auth.AttributesRecord) bool {
		a.User = u
		a.ResourceRequest = true
		a.APIVersion = "v1"
		d, _, e := h.access.Authorize(a)
		return e == nil && d == auth.DecisionAllow
	}
	if !check(auth.AttributesRecord{Resource: "nodes", Verb: "patch", ResourceScope: req.ClusterScope, Name: node}) {
		return errors.NewBadRequest("缺少节点修改权限")
	}
	for _, p := range rows {
		if !check(auth.AttributesRecord{Resource: "pods", Subresource: "eviction", Verb: "create", Namespace: p.Namespace, Name: p.Name, ResourceScope: req.NamespaceScope}) {
			return errors.NewBadRequest("缺少驱逐权限 " + p.Namespace + "/" + p.Name)
		}
	}
	return nil
}
func (h *handler) startMaintenance(r *restful.Request, w *restful.Response) {
	ctx := r.Request.Context()
	u, _ := req.UserFrom(ctx)
	name := r.PathParameter("node")
	var arg struct {
		Action string          `json:"action"`
		Plan   maintenancePlan `json:"plan"`
	}
	if r.ReadEntity(&arg) != nil || (arg.Action != "drain" && arg.Action != "resume" && arg.Action != "cordon") {
		fail(w, errors.NewBadRequest("维护请求无效"))
		return
	}
	if e := h.checkJob(u, name, nil); e != nil {
		fail(w, e)
		return
	}
	p, e := h.buildPlan(ctx, name)
	if e != nil {
		fail(w, e)
		return
	}
	arg.Plan.Version = p.Version
	if !reflect.DeepEqual(p, arg.Plan) || p.Protected && arg.Action != "resume" || arg.Action == "resume" && !p.Cordoned || arg.Action == "cordon" && p.Cordoned {
		fail(w, errors.NewBadRequest("节点受保护或预检已变化，请刷新"))
		return
	}
	rows := []relocation{}
	if arg.Action == "drain" {
		for _, v := range p.Pods {
			if !v.Skip {
				if len(v.Block) > 0 {
					fail(w, errors.NewBadRequest("排空存在阻塞项"))
					return
				}
				rows = append(rows, v)
			}
		}
		if len(rows) == 0 {
			fail(w, errors.NewBadRequest("无待迁移对象"))
			return
		}
		if e = h.checkJob(u, name, rows); e != nil {
			fail(w, e)
			return
		}
	}
	j := job{ID: string(uuid.NewUUID()), Node: name, Actor: u.GetName(), Action: arg.Action, Status: "执行中", Start: time.Now().UTC(), Total: len(rows)}
	if e = h.saveJob(ctx, j, true); e != nil {
		fail(w, e)
		return
	}
	go h.runJob(j, u, p, rows)
	_ = w.WriteHeaderAndEntity(202, j)
}
func (h *handler) runJob(j job, u user.Info, p maintenancePlan, rows []relocation) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	err := h.execute(ctx, &j, u, p, rows)
	j.Status = "已完成"
	j.Message = "已复核节点状态"
	if err != nil {
		j.Status = "已停止"
		j.Message = err.Error()
		if len(j.Message) > 1024 {
			j.Message = j.Message[:1024]
		}
	}
	last, end := context.WithTimeout(context.Background(), 10*time.Second)
	defer end()
	_ = h.saveJob(last, j, false)
}
func (h *handler) execute(ctx context.Context, j *job, u user.Info, p maintenancePlan, rows []relocation) error {
	nodes := h.client.CoreV1().Nodes()
	if e := h.checkJob(u, p.Node, rows); e != nil {
		return e
	}
	cordon := j.Action != "resume"
	if p.Cordoned != cordon {
		var marker interface{}
		if cordon {
			marker = j.ID
			p.Marker = j.ID
		}
		patch, _ := json.Marshal(map[string]interface{}{"metadata": map[string]interface{}{"resourceVersion": p.Version, "uid": p.UID, "annotations": map[string]interface{}{maintenanceKey: marker}}, "spec": map[string]bool{"unschedulable": cordon}})
		if _, e := nodes.Patch(ctx, p.Node, types.MergePatchType, patch, meta.PatchOptions{}); e != nil {
			return e
		}
	}
	for _, v := range rows {
		cur, e := h.buildPlan(ctx, p.Node)
		if e != nil {
			return e
		}
		if cur.UID != p.UID || !cur.Cordoned || cur.Protected || cur.Marker != p.Marker {
			return fmt.Errorf("节点维护状态已变化")
		}
		valid := false
		for _, x := range cur.Pods {
			if x.UID == v.UID && !x.Skip && len(x.Block) == 0 && x.Owner == v.Owner {
				for _, note := range x.Notes {
					if note == "控制器就绪副本不足 2 个，迁移可能中断业务" && !slices.Contains(v.Notes, note) {
						return fmt.Errorf("%s 可用副本减少，请重新预检", v.Name)
					}
				}
				valid = true
			}
		}
		if !valid {
			return fmt.Errorf("%s 迁移条件变化，请重新预检", v.Name)
		}
		pods := h.client.CoreV1().Pods(v.Namespace)
		pod, e := pods.Get(ctx, v.Name, meta.GetOptions{})
		if e != nil {
			return e
		}
		owner := meta.GetControllerOf(pod)
		if owner == nil || owner.UID == "" || string(pod.UID) != v.UID || pod.Spec.NodeName != p.Node {
			return fmt.Errorf("Pod 或控制器已变化")
		}
		before, e := pods.List(ctx, meta.ListOptions{})
		if e != nil {
			return e
		}
		previous := map[types.UID]bool{}
		for i := range before.Items {
			previous[before.Items[i].UID] = true
		}
		j.Message = "等待迁移 " + v.Namespace + "/" + v.Name
		if e = h.saveJob(ctx, *j, false); e != nil {
			return e
		}
		if e = h.checkJob(u, p.Node, []relocation{v}); e != nil {
			return e
		}
		current, err := nodes.Get(ctx, p.Node, meta.GetOptions{})
		if err != nil {
			return err
		}
		if string(current.UID) != p.UID || !current.Spec.Unschedulable || current.Annotations[maintenanceKey] != p.Marker {
			return fmt.Errorf("节点已退出维护或被替换")
		}
		if e = pods.EvictV1(ctx, &policy.Eviction{ObjectMeta: meta.ObjectMeta{Name: v.Name, Namespace: v.Namespace}, DeleteOptions: &meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &pod.UID}}}); e != nil {
			return e
		}
		for {
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s 未能确认新副本就绪，请检查节点与工作负载", v.Name)
			case <-time.After(5 * time.Second):
			}
			list, e := pods.List(ctx, meta.ListOptions{})
			if e != nil {
				return e
			}
			gone, replaced := true, false
			for i := range list.Items {
				q := &list.Items[i]
				o := meta.GetControllerOf(q)
				if q.UID == pod.UID {
					gone = false
				}
				if !previous[q.UID] && o != nil && o.UID == owner.UID && q.Spec.NodeName != "" && q.Spec.NodeName != p.Node && podStatus(q).State == "Ready" {
					replaced = true
				}
			}
			if gone && replaced {
				break
			}
		}
		j.Done++
	}
	n, e := nodes.Get(ctx, p.Node, meta.GetOptions{})
	if e != nil {
		return e
	}
	if string(n.UID) != p.UID || n.Spec.Unschedulable != cordon {
		return fmt.Errorf("节点状态未通过复核")
	}
	if j.Action == "drain" {
		final, e := h.buildPlan(ctx, p.Node)
		if e != nil {
			return e
		}
		for _, v := range final.Pods {
			if !v.Skip {
				return fmt.Errorf("仍有工作负载在节点上，请重新预检")
			}
		}
	}
	if !cordon && !ready(n) {
		return fmt.Errorf("已恢复调度，但节点尚未就绪")
	}
	return nil
}
