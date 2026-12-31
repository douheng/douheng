// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"time"

	"github.com/distribution/reference"
	"github.com/emicklei/go-restful/v3"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	u "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type settings struct {
	Links        []linkedService   `json:"links,omitempty"`
	Runtimes     []runtimeImage    `json:"runtimes"`
	Profiles     []profile         `json:"profiles"`
	Proxy        bool              `json:"proxy"`
	Version      string            `json:"version"`
	Projects     []string          `json:"projects"`
	StudioImages map[string]string `json:"studioImages"`
	Image        string            `json:"image"`
	Domain       string            `json:"domain"`
	StorageClass string            `json:"storageClass"`
	Size         int               `json:"size"`
}

func systemNS() string {
	if ns := os.Getenv("DOUHENG_SYSTEM_NAMESPACE"); ns != "" {
		return ns
	}
	return "douheng-system"
}
func defaults() settings {
	size, _ := strconv.Atoi(os.Getenv("DOUHENG_WORKSPACE_GI"))
	if size < 1 || size > 65536 {
		size = 20
	}
	return settings{Projects: projects(), StudioImages: studioImages(), Image: os.Getenv("DOUHENG_VLLM_IMAGE"), Domain: os.Getenv("DOUHENG_STUDIO_DOMAIN"), Size: size, StorageClass: os.Getenv("DOUHENG_WORKSPACE_CLASS")}
}
func loadSettings(ctx context.Context, api client.Client) (settings, error) {
	cm := &v1.ConfigMap{}
	err := api.Get(ctx, client.ObjectKey{Namespace: systemNS(), Name: "dh-ai-settings"}, cm)
	if errors.IsNotFound(err) {
		cfg := defaults()
		if raw := os.Getenv("DOUHENG_STUDIO_CATALOG"); raw != "" {
			var seed struct {
				Runtimes []runtimeImage
				Profiles []profile
				Proxy    bool
			}
			if err := json.Unmarshal([]byte(raw), &seed); err != nil {
				return cfg, err
			}
			cfg.Runtimes, cfg.Profiles, cfg.Proxy = seed.Runtimes, seed.Profiles, seed.Proxy
			return cfg, cfg.validate()
		}
		return cfg, nil
	}
	var s settings
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal([]byte(cm.Data["settings.json"]), &s); err != nil {
		return s, err
	}
	s.Version = cm.ResourceVersion
	return s, s.validate()
}
func (s settings) validate() error {
	if err := s.validateLinks(); err != nil {
		return err
	}
	if s.Proxy && (s.Domain == "" || !strings.Contains(s.Domain, ".")) {
		return fmt.Errorf("一键访问需要独立的开发域名")
	}
	if err := s.validateCatalog(); err != nil {
		return err
	}
	if s.Size < 1 || s.Size > 65536 {
		return fmt.Errorf("工作空间容量应为 1 到 65536 GiB")
	}
	if s.Domain != "" && len(validation.IsDNS1123Subdomain(s.Domain)) != 0 {
		return fmt.Errorf("请填写有效域名，不含协议和路径")
	}
	if s.StorageClass != "" && len(validation.IsDNS1123Subdomain(s.StorageClass)) != 0 {
		return fmt.Errorf("存储类名称无效")
	}
	seen := map[string]bool{}
	for _, ns := range s.Projects {
		if len(validation.IsDNS1123Label(ns)) > 0 || seen[ns] {
			return fmt.Errorf("项目名称无效或重复")
		}
		seen[ns] = true
	}
	for k, img := range s.StudioImages {
		if (k != "jupyterlab" && k != "code-server") || img == "" {
			return fmt.Errorf("开发工具或镜像无效")
		}
	}
	for _, img := range []string{s.Image, s.StudioImages["jupyterlab"], s.StudioImages["code-server"]} {
		if img != "" {
			if _, err := reference.ParseNormalizedNamed(img); err != nil {
				return fmt.Errorf("镜像地址无效，请填写仓库路径和版本，不含协议")
			}
		}
	}
	return nil
}
func allowed(ctx context.Context, a auth.Authorizer, ns, verb, resource string) bool {
	ok, err := checkAccess(ctx, a, ns, verb, resource)
	return err == nil && ok
}

func checkAccess(ctx context.Context, a auth.Authorizer, ns, verb, resource string) (bool, error) {
	user, ok := req.UserFrom(ctx)
	if !ok || a == nil {
		return false, nil
	}
	scope, g := req.ClusterScope, "ai.douheng.cn"
	if ns != "" {
		scope, g = req.NamespaceScope, group
	}
	version := "v1alpha1"
	if ns != "" && (resource == "pods" || resource == "resourcequotas") {
		g = ""
		version = "v1"
	}
	d, _, err := a.Authorize(auth.AttributesRecord{User: user, Verb: verb, Resource: resource, APIGroup: g, APIVersion: version, ResourceScope: scope, ResourceRequest: true, Namespace: ns})
	return d == auth.DecisionAllow, err
}
func (s settings) guard(ctx context.Context, api client.Client, next settings) error {
	for _, im := range s.Runtimes {
		if im.Tool == "vllm" && im.Image == s.Image && s.Image == next.Image {
			updated := next.runtime(im.ID)
			if updated.Image != im.Image || updated.Arch != im.Arch || updated.Device != im.Device || updated.Tool != im.Tool {
				return fmt.Errorf("请先切换正在使用的推理镜像")
			}
		}
	}
	for _, ns := range s.Projects {
		removed := !slices.Contains(next.Projects, ns)
		for _, kind := range []string{studio, model, engine} {
			if !removed {
				if kind == studio {
					disabled := s.Proxy != next.Proxy || s.Domain != next.Domain || !reflect.DeepEqual(s.Profiles, next.Profiles) || !reflect.DeepEqual(s.Runtimes, next.Runtimes)
					for key := range s.StudioImages {
						if next.StudioImages[key] == "" {
							disabled = true
						}
					}
					if !disabled {
						continue
					}
				} else {
					checkPinned := kind == engine && next.Image != "" && !reflect.DeepEqual(s.Runtimes, next.Runtimes)
					if !checkPinned && (s.Image == "" || next.Image != "") {
						continue
					}
				}
			}
			list := &u.UnstructuredList{}
			list.SetGroupVersionKind(obj(kind+"List", "", "").GroupVersionKind())
			if err := api.List(ctx, list, client.InNamespace(ns)); err != nil {
				return fmt.Errorf("无法核实项目 %s 中的资源，已取消变更", ns)
			}
			for i := range list.Items {
				if kind == engine && !removed && next.Image != "" {
					id := str(&list.Items[i], "runtime")
					if id == "" {
						continue
					}
					before, after := s.runtime(id), next.runtime(id)
					if after.Tool == "vllm" && after.Device == before.Device && after.Arch == before.Arch && after.Image == before.Image {
						continue
					}
					return fmt.Errorf("项目 %s 的服务 %s 仍在使用镜像 %s", ns, list.Items[i].GetName(), id)
				}
				if id := str(&list.Items[i], "profile"); kind == studio && id != "" && !removed {
					old, before, _ := s.resolve(id, ns)
					if updated, after, ok := next.resolve(id, ns); ok && s.Proxy == next.Proxy && s.Domain == next.Domain && before.Image == after.Image && before.Arch == after.Arch && before.Device == after.Device && before.Tool == after.Tool && old.Pool == updated.Pool && old.Model == updated.Model && reflect.DeepEqual(old.Args, updated.Args) && reflect.DeepEqual(old.Env, updated.Env) {
						continue
					}
					return fmt.Errorf("项目 %s 的实例仍在使用模板 %s", ns, id)
				}
				if removed || kind != studio || next.StudioImages[str(&list.Items[i], "tool")] == "" {
					return fmt.Errorf("项目 %s 仍有 %s %s，请先迁移或删除关联资源", ns, kind, list.Items[i].GetName())
				}
			}
		}
	}
	return nil
}
func writeSettings(ctx context.Context, api client.Client, old, next settings) error {
	if err := next.validate(); err != nil {
		return err
	}
	for _, ns := range next.Projects {
		n := &v1.Namespace{}
		if api.Get(ctx, client.ObjectKey{Name: ns}, n) != nil || n.DeletionTimestamp != nil {
			return fmt.Errorf("项目 %s 不存在或正在删除", ns)
		}
	}
	if next.StorageClass != "" && api.Get(ctx, client.ObjectKey{Name: next.StorageClass}, &storagev1.StorageClass{}) != nil {
		return fmt.Errorf("未找到指定的存储类")
	}
	for i, l := range next.Links {
		if l.UID != "" && slices.Contains(old.Links, l) {
			continue
		}
		if err := next.Links[i].verify(ctx, api); err != nil {
			return err
		}
	}
	if err := old.guard(ctx, api, next); err != nil {
		return err
	}
	data, _ := json.Marshal(next)
	cm := &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: "dh-ai-settings", Namespace: systemNS(), ResourceVersion: next.Version}, Data: map[string]string{"settings.json": string(data)}}
	if next.Version == "" {
		return api.Create(ctx, cm)
	}
	return api.Update(ctx, cm)
}
func registerSettings(ws *restful.WebService, api client.Client, a auth.Authorizer) {
	admin := func(ctx context.Context) bool { return allowed(ctx, a, "", "update", "settings") }
	ws.Route(ws.GET("/settings").To(func(r *restful.Request, w *restful.Response) {
		ctx := r.Request.Context()
		manage, err := checkAccess(ctx, a, "", "update", "settings")
		if err != nil {
			w.WriteErrorString(503, "暂时无法确认算力中心权限，请稍后重试")
			return
		}
		if r.QueryParameter("view") == "accounting" {
			if !manage {
				w.WriteErrorString(403, "需要配置管理权限")
				return
			}
			w.WriteEntity(map[string]string{"status": accountingStatus(ctx)})
			return
		}
		// Authorization must work even when the AI runtime catalog is unavailable.
		if r.QueryParameter("view") == "access" {
			w.WriteEntity(map[string]bool{"admin": manage})
			return
		}
		s, err := loadSettings(ctx, api)
		if err != nil {
			w.WriteErrorString(503, "读取 AI 配置失败，请联系管理员检查配置")
			return
		}
		if r.QueryParameter("view") == "usage" || r.QueryParameter("view") == "activity" {
			ns := r.QueryParameter("project")
			if ns == "" || !slices.Contains(s.Projects, ns) {
				w.WriteErrorString(403, "项目未开放或无权访问")
				return
			}
			if r.QueryParameter("view") == "activity" {
				writeActivity(ctx, api, a, ns, w)
				return
			}
			writeUsage(ctx, api, a, ns, w)
			return
		}
		configured := len(s.Projects) > 0
		if !manage {
			visible := []string{}
			resource := map[string]string{"studio": "developmentinstances", "models": "aimodels", "inference": "inferenceservices"}[r.QueryParameter("view")]
			for _, ns := range s.Projects {
				for _, res := range []string{"developmentinstances", "aimodels", "inferenceservices"} {
					if (resource == "" || resource == res) && allowed(ctx, a, ns, "list", res) {
						visible = append(visible, ns)
						break
					}
				}
			}
			s.Projects = visible
			s.Links = slices.DeleteFunc(s.Links, func(l linkedService) bool {
				return !slices.Contains(visible, l.Project) || !allowed(ctx, a, l.Project, "list", "inferenceservices")
			})
			s.restrictCatalog()
			if len(visible) == 0 {
				s.StudioImages = nil
				s.Image = ""
				s.Domain = ""
				s.StorageClass = ""
			}
		}
		w.WriteEntity(struct {
			settings
			Admin      bool `json:"admin"`
			Configured bool `json:"configured"`
		}{s, manage, configured})
	}))
	ws.Route(ws.PUT("/settings").To(func(r *restful.Request, w *restful.Response) {
		ctx := r.Request.Context()
		if !admin(ctx) {
			w.WriteErrorString(403, "需要管理 AI 配置的权限")
			return
		}
		var next settings
		if r.ReadEntity(&next) != nil {
			w.WriteErrorString(400, "配置格式无效")
			return
		}
		old, err := loadSettings(ctx, api)
		if err != nil {
			w.WriteErrorString(503, "无法读取已有配置")
			return
		}
		if old.Version != next.Version {
			w.WriteErrorString(409, "配置已更新，请刷新后重试")
			return
		}
		if err := writeSettings(ctx, api, old, next); err != nil {
			if errors.IsConflict(err) || errors.IsAlreadyExists(err) {
				w.WriteErrorString(409, "配置已更新，请刷新后重试")
				return
			}
			w.WriteErrorString(400, err.Error())
			return
		}
		w.WriteEntity(map[string]bool{"saved": true})
	}))
	ws.Route(ws.GET("/environment").To(func(r *restful.Request, w *restful.Response) {
		ctx := r.Request.Context()
		if !admin(ctx) {
			w.WriteErrorString(403, "需要管理 AI 配置的权限")
			return
		}
		var namespaces v1.NamespaceList
		var classes storagev1.StorageClassList
		var nodes v1.NodeList
		if api.List(ctx, &namespaces) != nil || api.List(ctx, &classes) != nil || api.List(ctx, &nodes) != nil {
			w.WriteErrorString(503, "无法列出项目、存储类或节点，请检查平台服务权限")
			return
		}
		ns, sc, arches := []string{}, []string{}, []string{}
		for _, n := range namespaces.Items {
			if n.DeletionTimestamp == nil {
				ns = append(ns, n.Name)
			}
		}
		def := ""
		for _, v := range classes.Items {
			sc = append(sc, v.Name)
			if v.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" {
				def = v.Name
			}
		}
		for _, n := range nodes.Items {
			arch := n.Labels["kubernetes.io/arch"]
			if arch != "" && !slices.Contains(arches, arch) {
				arches = append(arches, arch)
			}
		}
		slices.Sort(ns)
		slices.Sort(sc)
		slices.Sort(arches)
		dep := &apps.Deployment{}
		ready := api.Get(ctx, client.ObjectKey{Namespace: systemNS(), Name: "dh-controller-manager"}, dep) == nil && dep.Status.AvailableReplicas > 0
		checkAllowed := allowed(ctx, a, "", "create", "imagechecks")
		w.WriteEntity(map[string]interface{}{"canCheck": checkAllowed, "namespaces": ns, "classes": sc, "defaultClass": def, "architectures": arches, "controller": ready, "devices": deviceCounts(nodes.Items)})
	}))
	ws.Route(ws.POST("/imagechecks").To(func(r *restful.Request, w *restful.Response) {
		ctx := r.Request.Context()
		if !admin(ctx) || !allowed(ctx, a, "", "create", "imagechecks") {
			w.WriteErrorString(403, "没有镜像检测权限")
			return
		}
		var input struct{ Image, Arch, Tool string }
		if r.ReadEntity(&input) != nil || (input.Arch != "amd64" && input.Arch != "arm64") {
			w.WriteErrorString(400, "请选择镜像及架构")
			return
		}
		if _, err := reference.ParseNormalizedNamed(input.Image); err != nil {
			w.WriteErrorString(400, "镜像地址无效")
			return
		}
		result, err := checkImage(ctx, api, input.Image, input.Arch, input.Tool)
		if err != nil {
			w.WriteErrorString(503, "检测失败，请检查平台创建检测容器的权限及调度条件")
			return
		}
		w.WriteEntity(map[string]string{"result": result})
	}))
}

// Use the cluster's own registry, CA and runtime settings, never a browser-side registry proxy.
func checkImage(ctx context.Context, api client.Client, image, arch string, tools ...string) (string, error) {
	cmd := []string{"/bin/true"}
	if len(tools) > 0 {
		switch tools[0] {
		case "jupyterlab":
			cmd = []string{"jupyter", "lab", "--version"}
		case "code-server":
			cmd = []string{"code-server", "--version"}
		case "vllm":
			cmd = []string{"python3", "-c", "import vllm"}
		}
	}
	off, on, uid, deadline := false, true, int64(65532), int64(45)
	pod := &v1.Pod{ObjectMeta: meta.ObjectMeta{Namespace: systemNS(), GenerateName: "dh-image-check-"},
		Spec: v1.PodSpec{RestartPolicy: v1.RestartPolicyNever, AutomountServiceAccountToken: &off, ActiveDeadlineSeconds: &deadline, EnableServiceLinks: &off,
			NodeSelector: map[string]string{"kubernetes.io/arch": arch, "kubernetes.io/os": "linux"},
			Volumes:      []v1.Volume{{Name: "tmp", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{}}}}, Containers: []v1.Container{{Name: "check", Image: image, ImagePullPolicy: v1.PullAlways, Command: cmd, Env: []v1.EnvVar{{Name: "HOME", Value: "/tmp"}}, VolumeMounts: []v1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
				SecurityContext: &v1.SecurityContext{RunAsNonRoot: &on, RunAsUser: &uid, ReadOnlyRootFilesystem: &on, AllowPrivilegeEscalation: &off, Capabilities: &v1.Capabilities{Drop: []v1.Capability{"ALL"}}, SeccompProfile: &v1.SeccompProfile{Type: v1.SeccompProfileTypeRuntimeDefault}}}}}}
	if err := api.Create(ctx, pod); err != nil {
		return "", err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		api.Delete(cleanup, pod, client.GracePeriodSeconds(0), client.Preconditions{UID: &pod.UID})
	}()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return "检测超时，可能仍在拉取大镜像，请检查节点网络和调度条件", nil
		case <-time.After(time.Second):
		}
		current := &v1.Pod{}
		if err := api.Get(ctx, client.ObjectKeyFromObject(pod), current); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return "", err
		}
		for _, condition := range current.Status.Conditions {
			if condition.Type == v1.PodScheduled && condition.Status == v1.ConditionFalse && condition.Reason == v1.PodReasonUnschedulable {
				return "没有可调度的目标节点，请检查架构、污点及节点状态", nil
			}
		}
		if current.Status.Phase == v1.PodSucceeded {
			return "镜像拉取及启动检查通过", nil
		}
		for _, st := range current.Status.ContainerStatuses {
			if x := st.State.Waiting; x != nil && (x.Reason == "ErrImagePull" || x.Reason == "ImagePullBackOff" || x.Reason == "InvalidImageName") {
				return "拉取失败，请检查镜像架构、地址和仓库凭证", nil
			}
		}
		if current.Status.Phase == v1.PodFailed {
			return "启动失败，请检查架构、工具命令和依赖", nil
		}
	}
}
