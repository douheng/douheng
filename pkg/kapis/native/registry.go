// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/emicklei/go-restful/v3"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/klog/v2"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"kubesphere.io/kubesphere/pkg/apiserver/runtime"
	ks "kubesphere.io/kubesphere/pkg/client/clientset/versioned"
	"kubesphere.io/kubesphere/pkg/constants"
)

const Group = "native.douheng.cn"
const Resource = "nativeclusters"
const prefix = "dh-native-"
const kind = Group + "/connection"
const label = Group + "/managed"
const space = constants.KubeSphereNamespace

type server struct {
	host     kubernetes.Interface
	platform ks.Interface
	access   auth.Authorizer
	dial     func([]byte) (kubernetes.Interface, string, string, error)
}
type input struct {
	Name     string `json:"name"`
	UID      string `json:"uid"`
	Config   string `json:"kubeconfig"`
	Revision string `json:"revision"`
}
type problem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func fail(code int, msg string) *problem { return &problem{code, msg} }

func Register(container *restful.Container, host kubernetes.Interface, platform ks.Interface, access auth.Authorizer) {
	s := &server{host, platform, access, connect}
	ws := runtime.NewWebService(schema.GroupVersion{Group: Group, Version: "v1alpha1"})
	base := "/" + Resource
	item := base + "/{id}"
	for action, route := range map[string]*restful.RouteBuilder{
		"list": ws.GET(base), "preview": ws.POST("/nativepreviews"), "create": ws.POST(base),
		"audit": ws.GET(item + "/audit"), "refresh": ws.POST(item + "/refresh"), "rotate": ws.PUT(item + "/credential"), "remove": ws.DELETE(item),
		"upgrade": ws.POST(item + "/upgrade"), "alerts": ws.PUT(item + "/alerts"), "trend": ws.GET(item + "/trend"), "metrics": ws.GET(item + "/metrics"), "manifest": ws.GET(item + "/manifest"), "change": ws.POST(item + "/changes"), "logs": ws.GET(item + "/logs"), "terminal": ws.GET(item + "/terminal"),
		"drain": ws.POST(item + "/drain"), "checkScale": ws.GET(item + "/scale"), "read": ws.GET(item + "/resources"), "scale": ws.PUT(item + "/scale"),
	} {
		if action != "list" && action != "preview" && action != "create" {
			route.Param(ws.PathParameter("id", "kube-system UID"))
		}
		ws.Route(route.Operation("native-" + action).To(s.handle(action)))
	}
	container.Add(ws)
}

func (s *server) allowed(ctx context.Context, verb, res, name string) bool {
	u, ok := req.UserFrom(ctx)
	if !ok || u.GetName() == "" || u.GetName() == "system:anonymous" {
		return false
	}
	d, _, e := s.access.Authorize(auth.AttributesRecord{User: u, ResourceRequest: true, ResourceScope: req.GlobalScope, APIGroup: Group, APIVersion: "v1alpha1", Resource: res, Name: name, Verb: verb})
	return e == nil && d == auth.DecisionAllow
}

func (s *server) handle(action string) restful.RouteFunction {
	return func(r *restful.Request, w *restful.Response) {
		ctx, cancel := context.WithTimeout(r.Request.Context(), 25*time.Second)
		defer cancel()
		id := r.PathParameter("id")
		username := "anonymous"
		if u, ok := req.UserFrom(ctx); ok {
			username = u.GetName()
		}
		w.Header().Set("Cache-Control", "no-store")
		defer func() {
			klog.InfoS("Native cluster audit", "actor", username, "action", action, "uid", id, "resource", r.QueryParameter("resource"), "namespace", r.QueryParameter("namespace"), "object", r.QueryParameter("name"), "status", w.StatusCode())
		}()
		verb := map[string]string{"audit": "get", "upgrade": "get", "alerts": "get", "trend": "get", "metrics": "get", "list": "list", "preview": "create", "create": "create", "remove": "delete", "rotate": "update", "refresh": "update", "manifest": "get", "change": "get", "logs": "get", "terminal": "get", "drain": "get", "checkScale": "get", "read": "get", "scale": "get"}[action]
		if !s.allowed(ctx, verb, Resource, id) {
			w.WriteHeaderAndEntity(403, fail(403, "无原生集群操作权限"))
			return
		}
		result, p := s.run(ctx, r, action, id, w)
		if action == "scale" || r.Attribute("nativeWrite") != nil {
			verb := action
			if v, ok := r.Attribute("nativeWrite").(string); ok {
				verb = v
			}
			status := 200
			if p != nil {
				status = p.Code
			}
			if valid(id) && valid(r.QueryParameter("resource")) && len(r.QueryParameter("name")) <= 253 && len(r.QueryParameter("namespace")) <= 63 {
				s.recordAudit(id, auditRow{time.Now().UTC(), username, verb, r.QueryParameter("resource"), r.QueryParameter("namespace"), r.QueryParameter("name"), status})
			}
		}
		if record, ok := result.(cluster); ok {
			id = record.UID
		}
		if p != nil {
			w.WriteHeaderAndEntity(p.Code, p)
			return
		}
		if result != nil {
			w.WriteEntity(result)
		}
	}
}

func decode(r *restful.Request, v interface{}) bool {
	b, e := io.ReadAll(io.LimitReader(r.Request.Body, 512*1024+1))
	return e == nil && len(b) <= 512*1024 && json.Unmarshal(b, v) == nil
}
func valid(s string) bool { return len(validation.IsDNS1123Label(s)) == 0 }
func unpack(sec *core.Secret) (cluster, bool) {
	var c cluster
	if sec.Type != kind || sec.Labels[label] != "true" || json.Unmarshal(sec.Data["status"], &c) != nil || !valid(c.UID) || prefix+c.UID != sec.Name || c.Mode != "native" {
		return cluster{}, false
	}
	c.Revision = sec.ResourceVersion
	return c, true
}

func (s *server) duplicate(ctx context.Context, c cluster, except string) error {
	legacy, err := s.platform.ClusterV1alpha1().Clusters().List(ctx, meta.ListOptions{})
	if err != nil {
		return errors.New("无法核对已有平台集群")
	}
	for _, other := range legacy.Items {
		if string(other.Status.UID) == c.UID || other.Name == c.Name {
			return errors.New("名称或 UID 与已有平台集群冲突")
		}
	}
	uid, e := identity(ctx, s.host)
	if e != nil || uid == c.UID {
		return errors.New("不能导入管理集群自身，请核对 kube-system UID")
	}
	return CheckConflict(ctx, s.host, c.Name, c.UID, except)
}

// CheckConflict keeps the existing platform import flow from claiming a native identity.
func CheckConflict(ctx context.Context, host kubernetes.Interface, name, uid, except string) error {
	existing, e := host.CoreV1().Secrets(space).List(ctx, meta.ListOptions{LabelSelector: label + "=true"})
	if e != nil {
		return errors.New("读取原生集群失败")
	}
	for i := range existing.Items {
		if old, ok := unpack(&existing.Items[i]); ok && old.UID != except && (old.Name == name || old.UID == uid) {
			return errors.New("原生集群名称或 UID 已存在")
		}
	}
	return nil
}

// memberView is request scoped. Never store grants in the connection Secret.
type memberView struct {
	cluster
	Role       string   `json:"role"`
	Connection string   `json:"connectionType"`
	Actions    []string `json:"actions"`
}

func (s *server) member(ctx context.Context, c cluster) memberView {
	m := memberView{cluster: c, Role: "member", Connection: "direct", Actions: []string{"get"}}
	for _, verb := range []string{"update", "delete"} {
		if s.allowed(ctx, verb, Resource, c.UID) {
			m.Actions = append(m.Actions, verb)
		}
	}
	if s.canUpgrade(ctx, c.UID) {
		m.Actions = append(m.Actions, "upgrade")
	}
	return m
}

func (s *server) run(ctx context.Context, r *restful.Request, action, id string, w *restful.Response) (interface{}, *problem) {
	secrets := s.host.CoreV1().Secrets(space)
	if action == "list" {
		all, e := secrets.List(ctx, meta.ListOptions{LabelSelector: label + "=true"})
		if e != nil {
			return nil, fail(503, "读取原生集群失败")
		}
		rows := []memberView{}
		for i := range all.Items {
			if c, ok := unpack(&all.Items[i]); ok && s.allowed(ctx, "get", Resource, c.UID) {
				rows = append(rows, s.member(ctx, c))
			}
		}
		return map[string]interface{}{"items": rows}, nil
	}
	var sec *core.Secret
	var c cluster
	var in input
	if action == "create" || action == "preview" || action == "rotate" {
		if !decode(r, &in) || in.Config == "" {
			return nil, fail(400, "请提供有效的 kubeconfig，单次请求上限 512 KiB")
		}
	}
	if action == "preview" || action == "create" {
		if !valid(in.Name) {
			return nil, fail(400, "集群名称应为 1 至 63 位小写字母、数字或连字符")
		}
		if action == "create" && !valid(in.UID) {
			return nil, fail(400, "请先预检并确认集群 UID")
		}
		c = cluster{Mode: "native", Name: in.Name, UID: in.UID}
		sec = &core.Secret{ObjectMeta: meta.ObjectMeta{Namespace: space, Labels: map[string]string{label: "true"}}, Type: kind, Data: map[string][]byte{}}
	} else {
		if !valid(id) {
			return nil, fail(400, "无效集群标识")
		}
		var err error
		sec, err = secrets.Get(ctx, prefix+id, meta.GetOptions{})
		if err != nil {
			return nil, storeError(err)
		}
		var ok bool
		c, ok = unpack(sec)
		if !ok {
			return nil, fail(404, "未找到原生集群")
		}
		if action == "remove" {
			if r.QueryParameter("revision") == "" || r.QueryParameter("revision") != sec.ResourceVersion {
				return nil, fail(409, "集群已变更，请刷新后确认")
			}
			e := secrets.Delete(ctx, sec.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &sec.UID, ResourceVersion: &sec.ResourceVersion}})
			if e != nil {
				return nil, storeError(e)
			}
			return map[string]bool{"removed": true}, nil
		}
		if action == "rotate" && (in.Revision == "" || in.Revision != sec.ResourceVersion) {
			return nil, fail(409, "集群已变更，请刷新后确认")
		}
	}
	if action == "audit" {
		if !s.allowed(ctx, "list", Resource+"/audit", id) {
			return nil, fail(403, "平台未授权读取原生成员审计")
		}
		rows, err := s.readAudit(ctx, id)
		if err != nil {
			return nil, fail(503, "无法读取变更记录")
		}
		return map[string]interface{}{"items": rows}, nil
	}
	if action == "upgrade" {
		return s.upgrade(ctx, r, c, sec)
	}
	if action == "alerts" || action == "trend" {
		if !s.allowed(ctx, "list", "nodes", id) || !s.allowed(ctx, "list", "nodemetrics", id) {
			return nil, fail(403, "需要节点和指标读取权限")
		}
		manage := s.allowed(ctx, "update", Resource+"/alerts", id)
		if action == "alerts" {
			if !manage {
				return nil, fail(403, "未授权管理原生成员告警")
			}
			return s.updateAlerts(ctx, r, sec)
		}
		_, t, err := loadTrend(ctx, s.host, sec)
		t.Manage = manage
		t.CanNotify = manage && s.allowed(ctx, "update", Resource+"/notifications", id)
		if err != nil {
			return nil, fail(503, "历史监控读取失败")
		}
		return t, nil
	}
	if action == "drain" {
		return s.drain(ctx, r, c, sec.Data["config"])
	}
	if action == "metrics" {
		return s.metrics(ctx, c, sec.Data["config"])
	}
	if action == "manifest" || action == "change" {
		return s.change(ctx, r, c, sec.Data["config"], action)
	}
	if action == "logs" || action == "terminal" {
		return s.podSession(ctx, r, w, c, sec.Data["config"], action)
	}
	if action == "checkScale" || action == "read" || action == "scale" {
		return s.gateway(ctx, r, c, sec.Data["config"], action)
	}
	raw := []byte(in.Config)
	if action == "refresh" {
		raw = sec.Data["config"]
	}
	k, endpoint, expires, e := s.dial(raw)
	if e == nil {
		e = probe(ctx, k, &c)
	}
	if e != nil {
		if action != "refresh" {
			return nil, fail(422, e.Error())
		}
		c.Ready = false
		c.Checked = time.Now().UTC()
		c.Issue = e.Error()
		c.Capabilities = nil
		c.Nodes = 0
		c.Examples = nil
	} else {
		if !valid(c.UID) {
			return nil, fail(422, "目标集群 UID 无效")
		}
		c.Endpoint = endpoint
		c.Expires = expires
		if action != "refresh" {
			if err := s.duplicate(ctx, c, id); err != nil {
				return nil, fail(409, err.Error())
			}
		}
	}
	if action == "preview" {
		return c, nil
	}
	sec.Name = prefix + c.UID
	sec.Data["config"] = raw
	c.Revision = ""
	sec.Data["status"], _ = json.Marshal(c)
	if action == "create" {
		sec, e = secrets.Create(ctx, sec, meta.CreateOptions{})
	} else {
		sec, e = secrets.Update(ctx, sec, meta.UpdateOptions{})
	}
	if e != nil {
		return nil, storeError(e)
	}
	c.Revision = sec.ResourceVersion
	return c, nil
}

func storeError(e error) *problem {
	if apierrors.IsConflict(e) || apierrors.IsAlreadyExists(e) {
		return fail(http.StatusConflict, "集群已注册或内容已变更，请刷新")
	}
	if apierrors.IsNotFound(e) {
		return fail(404, "集群不存在或已解除纳管")
	}
	return fail(503, "管理端凭据存储不可用")
}
