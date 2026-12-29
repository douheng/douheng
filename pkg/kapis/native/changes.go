// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/emicklei/go-restful/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
)

// Never derive a target GVR or URL from the user manifest.
type definition struct {
	group, kind string
	namespaced  bool
}

var editable = map[string]definition{
	"namespaces": {"", "Namespace", false}, "nodes": {"", "Node", false},
	"configmaps": {"", "ConfigMap", true}, "services": {"", "Service", true}, "pods": {"", "Pod", true},
	"deployments": {"apps", "Deployment", true}, "statefulsets": {"apps", "StatefulSet", true}, "daemonsets": {"apps", "DaemonSet", true},
	"jobs": {"batch", "Job", true}, "cronjobs": {"batch", "CronJob", true},
	"persistentvolumeclaims": {"", "PersistentVolumeClaim", true}, "persistentvolumes": {"", "PersistentVolume", false},
	"storageclasses": {"storage.k8s.io", "StorageClass", false}, "ingresses": {"networking.k8s.io", "Ingress", true},
	"networkpolicies":           {"networking.k8s.io", "NetworkPolicy", true},
	"customresourcedefinitions": {"apiextensions.k8s.io", "CustomResourceDefinition", false},
}

type changeInput struct {
	Verb          string          `json:"verb"`
	UID           string          `json:"uid"`
	Version       string          `json:"resourceVersion"`
	Manifest      json.RawMessage `json:"manifest"`
	Confirm       string          `json:"confirm"`
	Unschedulable *bool           `json:"unschedulable"`
}

func (s *server) change(ctx context.Context, r *restful.Request, c cluster, raw []byte, action string) (interface{}, *problem) {
	resource, ns, name := r.QueryParameter("resource"), r.QueryParameter("namespace"), r.QueryParameter("name")
	def, ok := editable[resource]
	if !ok || len(validation.IsDNS1123Subdomain(name)) > 0 || def.namespaced && !valid(ns) || !def.namespaced && ns != "" {
		return nil, fail(400, "请核对资源类型、对象名称和命名空间")
	}
	target := c.UID
	if def.namespaced {
		target += "." + ns
	}
	in := changeInput{Verb: "get"}
	if action == "change" {
		if r.QueryParameter("history") != "" {
			return nil, fail(400, "历史版本仅支持在清单接口读取")
		}
		if !decode(r, &in) || (in.Verb != "create" && in.Verb != "update" && in.Verb != "delete") {
			return nil, fail(400, "变更请求无效或超过 512 KiB")
		}
		if resource == "nodes" && (in.Verb != "update" || in.Unschedulable == nil) {
			return nil, fail(400, "节点仅允许切换调度状态")
		}
		if in.Confirm != "" {
			r.SetAttribute("nativeWrite", in.Verb)
		}
		if strings.HasPrefix(ns, "kube-") || ns == space || resource == "namespaces" && (strings.HasPrefix(name, "kube-") || name == "default" || name == space) || ns == "default" && resource == "services" && name == "kubernetes" || resource == "configmaps" && name == "kube-root-ca.crt" {
			return nil, fail(403, "系统资源受保护")
		}
		if in.Verb != "create" && (in.UID == "" || in.Version == "") {
			return nil, fail(400, "必须提供对象 UID 和版本")
		}
		if in.Confirm != "" && in.Confirm != name {
			return nil, fail(400, "请核对目标名称")
		}
	}
	if !s.allowed(ctx, in.Verb, resource, target) {
		return nil, fail(403, "平台未授权此资源操作")
	}
	k, _, _, err := s.dial(raw)
	if err != nil {
		return nil, fail(422, err.Error())
	}
	uid, err := identity(ctx, k)
	if err != nil || uid != c.UID {
		return nil, fail(409, "无法确认目标集群身份")
	}
	cfg, _, err := parse(raw)
	if err != nil {
		return nil, fail(422, err.Error())
	}
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, fail(422, "连接配置不可用")
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	dc, err := dynamic.NewForConfigAndClient(cfg, client)
	if err != nil {
		return nil, fail(422, "连接配置不可用")
	}
	gvr := schema.GroupVersionResource{Group: def.group, Version: "v1", Resource: resource}
	objects := dc.Resource(gvr).Namespace(ns)
	if action == "manifest" {
		obj, e := objects.Get(ctx, name, meta.GetOptions{})
		if e != nil {
			return nil, remoteError(e)
		}
		if r.QueryParameter("history") == "true" {
			rev := revisionResource(resource)
			if rev == "" || !s.allowed(ctx, "update", resource, target) || !s.allowed(ctx, "list", rev, target) {
				return nil, fail(403, "平台未授权读取工作负载历史")
			}
			return workloadHistory(ctx, dc, obj, rev)
		}
		delete(obj.Object, "status")
		obj.SetManagedFields(nil)
		return obj.Object, nil
	}
	// Always perform an apiserver dry run. The second request also repeats it.
	for _, dry := range [][]string{{meta.DryRunAll}, nil} {
		if dry == nil && in.Confirm == "" {
			break
		}
		klog.InfoS("Native change", "cluster", c.UID, "resource", resource, "namespace", ns, "name", name, "verb", in.Verb, "dryRun", dry != nil)
		if in.Verb == "delete" {
			id := types.UID(in.UID)
			err = objects.Delete(ctx, name, meta.DeleteOptions{DryRun: dry, Preconditions: &meta.Preconditions{UID: &id, ResourceVersion: &in.Version}})
		} else if resource == "nodes" {
			node, e := k.CoreV1().Nodes().Get(ctx, name, meta.GetOptions{})
			if e != nil {
				return nil, remoteError(e)
			}
			if string(node.UID) != in.UID || node.ResourceVersion != in.Version {
				return nil, fail(409, "节点已变化，请刷新")
			}
			node.Spec.Unschedulable = *in.Unschedulable
			_, err = k.CoreV1().Nodes().Update(ctx, node, meta.UpdateOptions{DryRun: dry})
		} else {
			obj := &unstructured.Unstructured{}
			if json.Unmarshal(in.Manifest, obj) != nil || obj.GetName() != name || obj.GetNamespace() != ns || obj.GetKind() != def.kind || obj.GetAPIVersion() != gvr.GroupVersion().String() {
				return nil, fail(400, "清单的类型、名称、版本或命名空间不匹配")
			}
			delete(obj.Object, "status")
			obj.SetManagedFields(nil)
			if in.Verb == "create" {
				if obj.GetUID() != "" || obj.GetResourceVersion() != "" {
					return nil, fail(400, "新建对象不能包含 UID 或资源版本")
				}
				_, err = objects.Create(ctx, obj, meta.CreateOptions{DryRun: dry, FieldValidation: "Strict"})
			} else {
				if string(obj.GetUID()) != in.UID || obj.GetResourceVersion() != in.Version {
					return nil, fail(409, "清单 UID 或版本已变化")
				}
				_, err = objects.Update(ctx, obj, meta.UpdateOptions{DryRun: dry, FieldValidation: "Strict"})
			}
		}
		if err != nil {
			if apierrors.IsAlreadyExists(err) {
				return nil, fail(409, "同名对象已存在")
			}
			if apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) {
				return nil, fail(422, "目标 API 校验失败，请检查字段、类型和不可变属性")
			}
			return nil, remoteError(err)
		}
	}
	return map[string]bool{"applied": in.Confirm != ""}, nil
}
